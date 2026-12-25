// Package outbound is the only way from Aegis to a target. It pins the address
// and the issuer, ignores proxies and redirects, limits size and time, and
// sends each request at most once.
package outbound

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

const (
	// ResponseLimit is the largest accepted target response.
	ResponseLimit = 64 << 10
	// Timeout covers the whole exchange with the target.
	Timeout = 5 * time.Second
)

// Address is one operator-approved destination.
type Address struct {
	// Origin is an exact HTTPS origin without a path.
	Origin string
	// RootCAs are the only trusted issuers for this target.
	RootCAs *x509.CertPool
	// Networks are the only addresses that may be dialed.
	Networks []netip.Prefix
}

// Client sends requests to one address.
type Client struct {
	origin *url.URL
	http   *http.Client
}

// errDestination means that the target resolved outside its approved networks.
var errDestination = errors.New("destination is not approved")

// New validates an address. It opens no connection.
func New(a Address) (*Client, error) {
	u, err := url.Parse(a.Origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the target origin must be exactly https://host[:port]")
	}
	if len(a.Networks) == 0 || a.RootCAs == nil {
		return nil, errors.New("the target needs approved networks and trusted roots")
	}
	networks := slices.Clone(a.Networks)
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	// The standard transport silently resends a request when a reused connection
	// breaks. One new HTTP/1.1 connection per call keeps a call to one request.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	transport := &http.Transport{
		DisableKeepAlives: true,
		Protocols:         protocols,
		// No proxy: an environment variable must not redirect a credential.
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			found, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			// Every answer must be approved. The checked address is dialed
			// directly, so a second lookup cannot change it.
			for _, ip := range found {
				if !approved(networks, ip) {
					return nil, errDestination
				}
			}
			var last error = errDestination
			for _, ip := range found {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if err == nil {
					return conn, nil
				}
				last = err
			}
			return nil, last
		},
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: a.RootCAs, ServerName: u.Hostname()},
		TLSHandshakeTimeout:    3 * time.Second,
		MaxResponseHeaderBytes: 16 << 10,
		DisableCompression:     true,
	}
	return &Client{origin: u, http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func approved(networks []netip.Prefix, ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return false // Link-local also covers cloud metadata services.
	}
	return slices.ContainsFunc(networks, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// once notes when the transport starts to read a body, which it does after it
// has sent the headers. It has no way to rewind, so the transport can never
// send it twice.
type once struct {
	io.Reader
	started *atomic.Bool
}

func (o once) Read(p []byte) (int, error) {
	o.started.Store(true)
	return o.Reader.Read(p)
}

// Close implements io.Closer.
func (once) Close() error { return nil }

// Send sends one request at most once. If no usable answer arrived, it returns
// what that proves. A read failed. A write failed only if the body was not
// started and no answer either. Without an answer the transport returns its
// error after it has stopped writing, so this is certain. An answer can come
// while the transport is still about to write.
func (c *Client) Send(ctx context.Context, effect model.Effect, credential string, r spec.Request) (reply spec.Reply, failure *ports.Outcome) {
	fail := func(o ports.Outcome) (spec.Reply, *ports.Outcome) { return spec.Reply{}, &o }
	if credential == "" || !valid(effect, r) {
		return fail(spec.Failed(model.ReasonInternal))
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	var started atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() { started.Store(true) }})
	reply, err := c.exchange(ctx, credential, r, &started)
	switch {
	case err == nil:
		return reply, nil
	case effect == model.Read && ctx.Err() != nil:
		return fail(spec.Failed(model.ReasonTargetTimeout))
	case effect == model.Read || !started.Load():
		return fail(spec.Failed(model.ReasonTargetUnavailable)) // A read, or no whole request left this process.
	default:
		return fail(spec.Unknown())
	}
}

// writes are the methods that may change something.
var writes = []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// own are the headers of the connection, which no connector may change.
var own = []string{"Connection", "Expect", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// valid refuses a request whose fate could not be told, and a path that a
// server could resolve to another object than the approved one.
func valid(effect model.Effect, r spec.Request) bool {
	read := effect == model.Read && r.Method == http.MethodGet && r.Body == nil
	if !read && (effect != model.Write || !slices.Contains(writes, r.Method) || r.Body == nil) {
		return false
	}
	for name := range r.Header {
		if slices.Contains(own, http.CanonicalHeaderKey(name)) {
			return false
		}
	}
	if strings.ContainsFunc(r.Path, func(c rune) bool { return c < ' ' || c == 0x7f || strings.ContainsRune(`;\?#%`, c) }) {
		return false
	}
	path, ok := strings.CutPrefix(r.Path, "/")
	return ok && !slices.ContainsFunc(strings.Split(path, "/"), func(s string) bool { return s == "" || s == "." || s == ".." })
}

func (c *Client) exchange(ctx context.Context, credential string, r spec.Request, started *atomic.Bool) (spec.Reply, error) {
	u := *c.origin
	u.Path = r.Path
	req := (&http.Request{Method: r.Method, URL: &u, Host: u.Host, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}}).WithContext(ctx)
	for name, value := range r.Header {
		req.Header.Set(name, value)
	}
	if r.Body != nil {
		// Named here, because the transport reads ahead to choose it for a DELETE.
		req.Body, req.ContentLength, req.TransferEncoding = once{bytes.NewReader(r.Body), started}, -1, []string{"chunked"}
	}
	// These come last, so a connector cannot replace them.
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aegis")
	res, err := c.http.Do(req)
	if err != nil {
		return spec.Reply{}, err
	}
	defer func() { _ = res.Body.Close() }()
	reply := spec.Reply{Status: res.StatusCode}
	if res.StatusCode != http.StatusOK {
		return reply, nil
	}
	if kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		return reply, nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, ResponseLimit+1))
	if err != nil {
		return spec.Reply{}, err
	}
	if len(data) <= ResponseLimit { // An oversized reply is withheld.
		reply.Body = data
	}
	return reply, nil
}
