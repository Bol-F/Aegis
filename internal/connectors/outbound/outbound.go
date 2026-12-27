// Package outbound is the only way from Aegis to a target or a channel for
// notifications. It pins the address
// and the issuer, ignores proxies and redirects, limits size and time, and
// sends each request at most once.
package outbound

import (
	"bytes"
	"cmp"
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
	// ResponseLimit is the largest accepted target response of a connector that
	// asks for no other limit.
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
	// Public takes the place of Networks for a service on the internet whose
	// addresses change. Then every public address may be dialed and no other.
	Public bool
	// ReplyLimit replaces ResponseLimit unless it is zero.
	ReplyLimit int
}

// Client sends requests to one address.
type Client struct {
	origin *url.URL
	http   *http.Client
	limit  int
}

// errDestination means that the target resolved outside its approved networks.
var errDestination = errors.New("destination is not approved")

// New validates an address. It opens no connection.
func New(a Address) (*Client, error) {
	u, err := url.Parse(a.Origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the target origin must be exactly https://host[:port]")
	}
	if (len(a.Networks) == 0) != a.Public || a.RootCAs == nil {
		return nil, errors.New("the target needs trusted roots, and either approved networks or public")
	}
	if a.ReplyLimit < 0 || a.ReplyLimit > spec.MaxReply {
		return nil, errors.New("the limit of an answer is too high")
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
				if !approved(networks, a.Public, ip) {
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
	return &Client{origin: u, limit: cmp.Or(a.ReplyLimit, ResponseLimit), http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func approved(networks []netip.Prefix, public bool, ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return false // Link-local also covers cloud metadata services.
	}
	contains := func(p netip.Prefix) bool { return p.Contains(ip) }
	if public {
		return (ip.Is4() || internet.Contains(ip)) && !slices.ContainsFunc(special, contains)
	}
	return slices.ContainsFunc(networks, contains)
}

// internet is the part of IPv6 that is assigned to hosts on the internet.
var internet = netip.MustParsePrefix("2000::/3")

// special lists what is not the internet: the entries of the IANA registries of
// special-purpose addresses, and every range that carries another address inside,
// because a gateway could take it to a private one. Read on 2026-12-27.
var special = func() (out []netip.Prefix) {
	for _, p := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24", "192.168.0.0/16", "192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3",
		"2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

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
	reply := spec.Reply{Status: res.StatusCode, Throttled: throttled(res)}
	if res.StatusCode != http.StatusOK {
		return reply, nil
	}
	if kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		return reply, nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(c.limit)+1))
	if err != nil {
		return spec.Reply{}, err
	}
	if len(data) <= c.limit { // An oversized reply is withheld.
		reply.Body = data
	}
	return reply, nil
}

// Fixed words for what kept an answer from Post. An error of the standard library
// holds the address, and the path can be a secret.
var (
	errTime        = errors.New("no answer in time")
	errCertificate = errors.New("the certificate is not trusted")
	errConnection  = errors.New("no connection, or it broke")
)

// Post sends one JSON document that belongs to no call, such as a notification,
// and returns the status and the body of the answer. It adds no credential.
func (c *Client) Post(ctx context.Context, path string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	status, data, err := c.post(ctx, path, body)
	if err == nil {
		return status, data, nil
	}
	if ctx.Err() != nil {
		return 0, nil, errTime
	}
	if errors.Is(err, errDestination) {
		return 0, nil, errDestination
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return 0, nil, errCertificate
	}
	return 0, nil, errConnection
}

func (c *Client) post(ctx context.Context, path string, body []byte) (int, []byte, error) {
	u := *c.origin
	u.Path = path
	req := (&http.Request{Method: http.MethodPost, URL: &u, Host: u.Host, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json"}, "User-Agent": {"aegis"}},
		Body:   io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}).WithContext(ctx)
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(c.limit)))
	return res.StatusCode, data, err
}

// throttled reports whether the target takes no more requests now. Some say so
// with a 403, and then only a header tells it from a refusal.
func throttled(res *http.Response) bool {
	return res.StatusCode == http.StatusTooManyRequests ||
		res.StatusCode == http.StatusForbidden && (res.Header.Get("Retry-After") != "" || res.Header.Get("X-RateLimit-Remaining") == "0")
}
