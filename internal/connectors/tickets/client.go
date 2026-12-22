package tickets

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Kind names this connector and its contract major.
const Kind = "tickets@1"

const (
	// ResponseLimit is the largest accepted target response.
	ResponseLimit = 64 << 10
	// Timeout covers the whole exchange with the target.
	Timeout = 5 * time.Second
)

// Target is one operator-approved destination.
type Target struct {
	// Origin is an exact HTTPS origin without a path.
	Origin string
	// RootCAs are the only trusted issuers for this target.
	RootCAs *x509.CertPool
	// Networks are the only addresses that may be dialed.
	Networks []netip.Prefix
	// ReadCredential and WriteCredential are bearer values. An empty value
	// disables the matching operation.
	ReadCredential  string
	WriteCredential string
}

// Client performs the two approved operations against one target.
type Client struct {
	origin *url.URL
	read   string
	write  string
	http   *http.Client
}

var _ ports.Connector = (*Client)(nil)

// errDestination means that the target resolved outside its approved networks.
var errDestination = errors.New("destination is not approved")

// New validates a target. It opens no connection.
func New(t Target) (*Client, error) {
	u, err := url.Parse(t.Origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the target origin must be exactly https://host[:port]")
	}
	if len(t.Networks) == 0 || t.RootCAs == nil {
		return nil, errors.New("the target needs approved networks and trusted roots")
	}
	networks := slices.Clone(t.Networks)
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
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: t.RootCAs, ServerName: u.Hostname()},
		TLSHandshakeTimeout:    3 * time.Second,
		MaxResponseHeaderBytes: 16 << 10,
		DisableCompression:     true,
	}
	return &Client{origin: u, read: t.ReadCredential, write: t.WriteCredential, http: &http.Client{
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

// Supports reports whether a credential exists for the operation.
func (c *Client) Supports(tool string) bool {
	switch tool {
	case GetTool:
		return c.read != ""
	case CloseTool:
		return c.write != ""
	default:
		return false
	}
}

// Invoke sends one operation at most once.
func (c *Client) Invoke(ctx context.Context, in ports.Invocation) ports.Outcome {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	switch args := in.Action.Args.(type) {
	case Get:
		if in.Action.Tool == GetTool && c.read != "" {
			return c.get(ctx, args)
		}
	case Close:
		if in.Action.Tool == CloseTool && c.write != "" {
			return c.close(ctx, in, args)
		}
	}
	return failed(model.ReasonDispatchDisabled)
}

func failed(reason model.Reason) ports.Outcome {
	return ports.Outcome{Status: ports.OutcomeFailed, Reason: reason}
}

func unknown() ports.Outcome {
	return ports.Outcome{Status: ports.OutcomeUnknown, Reason: model.ReasonOutcomeUnknown}
}

// get reads one incident. A read has no effect, so every problem is a definite
// failure.
func (c *Client) get(ctx context.Context, args Get) ports.Outcome {
	res, body, err := c.send(ctx, http.MethodGet, "/incidents/"+args.IncidentID, c.read, nil, nil)
	if err != nil {
		if ctx.Err() != nil {
			return failed(model.ReasonTargetTimeout)
		}
		return failed(model.ReasonTargetUnavailable)
	}
	switch {
	case res == http.StatusOK:
		if out, ok := parse(body, args.IncidentID); ok {
			return ports.Outcome{Status: ports.OutcomeSucceeded, Reason: model.ReasonCompleted, Result: out.fields()}
		}
		return failed(model.ReasonTargetInvalid)
	case res == http.StatusNotFound:
		return failed(model.ReasonTargetNotFound)
	case res >= 500:
		return failed(model.ReasonTargetUnavailable)
	default:
		return failed(model.ReasonTargetRejected)
	}
}

// close changes one incident. Only a clear refusal counts as no effect.
func (c *Client) close(ctx context.Context, in ports.Invocation, args Close) ports.Outcome {
	body, err := json.Marshal(map[string]string{"resolution": args.Resolution})
	if err != nil {
		return failed(model.ReasonInternal)
	}
	var sent bool
	header := http.Header{
		"If-Match":        {fmt.Sprintf(`"%d"`, args.ExpectedVersion)},
		"Idempotency-Key": {in.OperationID.String()},
		"Content-Type":    {"application/json"},
	}
	status, reply, err := c.send(ctx, http.MethodPost, "/incidents/"+args.IncidentID+"/close", c.write, header, &once{Reader: bytes.NewReader(body), used: &sent})
	if err != nil {
		if !sent {
			return failed(model.ReasonTargetUnavailable) // Nothing left this process.
		}
		return unknown()
	}
	switch status {
	case http.StatusOK:
		if out, ok := parse(reply, args.IncidentID); ok && out.Status == "closed" && out.ReceiptRef != "" && out.Version > args.ExpectedVersion {
			return ports.Outcome{Status: ports.OutcomeSucceeded, Reason: model.ReasonCompleted, Result: out.fields(), ReceiptRef: out.ReceiptRef}
		}
		return unknown()
	case http.StatusPreconditionFailed:
		return failed(model.ReasonTargetConflict)
	case http.StatusNotFound:
		return failed(model.ReasonTargetNotFound)
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity, http.StatusPreconditionRequired:
		return failed(model.ReasonTargetRejected)
	default:
		// This includes redirects, 409, 429 and every server error. The
		// contract does not promise that they had no effect.
		return unknown()
	}
}

// once notes when the transport starts to read a body. It has no way to
// rewind, so the transport can never send it twice.
type once struct {
	io.Reader
	used *bool
}

func (o *once) Read(p []byte) (int, error) {
	*o.used = true
	return o.Reader.Read(p)
}

// Close implements io.Closer.
func (o *once) Close() error { return nil }

func (c *Client) send(ctx context.Context, method, path, credential string, header http.Header, body io.ReadCloser) (int, []byte, error) {
	u := *c.origin
	u.Path = path // The path is built from a validated incident ID.
	req := (&http.Request{Method: method, URL: &u, Host: u.Host, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}}).WithContext(ctx)
	for name, values := range header {
		req.Header[name] = values
	}
	if body != nil {
		req.Body, req.ContentLength = body, -1
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aegis")
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, nil, nil
	}
	if kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		return res.StatusCode, nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, ResponseLimit+1))
	if err != nil {
		return 0, nil, err
	}
	if len(data) > ResponseLimit {
		return res.StatusCode, nil, nil // An oversized reply is withheld.
	}
	return res.StatusCode, data, nil
}

type incident struct {
	IncidentID string
	Version    int
	Status     string
	ReceiptRef string
}

func (i incident) fields() map[string]any {
	return map[string]any{"incident_id": i.IncidentID, "version": i.Version, "status": i.Status}
}

var receiptPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$`)

// parse accepts only a valid object about the requested incident. Extra
// members are ignored and never returned.
func parse(data []byte, want string) (incident, bool) {
	var in struct {
		IncidentID *string        `json:"incident_id"`
		Version    *int64         `json:"version"`
		Status     *string        `json:"status"`
		ReceiptRef string         `json:"receipt_ref"`
		Rest       jsontext.Value `json:",embed"`
	}
	if data == nil || json.Unmarshal(data, &in) != nil || in.IncidentID == nil || in.Version == nil || in.Status == nil {
		return incident{}, false
	}
	if *in.IncidentID != want || *in.Version < 1 || *in.Version > maxVersion || !slices.Contains([]string{"open", "in_progress", "closed"}, *in.Status) ||
		(in.ReceiptRef != "" && !receiptPattern.MatchString(in.ReceiptRef)) {
		return incident{}, false
	}
	return incident{IncidentID: *in.IncidentID, Version: int(*in.Version), Status: *in.Status, ReceiptRef: in.ReceiptRef}, true
}
