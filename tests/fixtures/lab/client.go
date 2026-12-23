package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

// routes maps the addresses that a browser on the host uses to the addresses
// of the containers behind them. Host names and tokens stay the same.
type routes map[string]string

func (r routes) String() string { return "" }

func (r routes) Set(s string) error {
	from, to, ok := strings.Cut(s, "=")
	if !ok || from == "" || to == "" {
		return errors.New("use public-host:port=container:port")
	}
	r[from] = to
	return nil
}

func (r routes) client() *http.Client {
	jar, _ := cookiejar.New(nil) // New returns an error for a bad option only.
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{Timeout: 15 * time.Second, Jar: jar, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if to, ok := r[address]; ok {
				address = to
			}
			return dialer.DialContext(ctx, network, address)
		},
	}}
}

// answer is one JSON response.
type answer struct {
	status int
	fields map[string]any
}

func (a answer) text(name string) string {
	s, _ := a.fields[name].(string)
	return s
}

// send makes one JSON request. An unreadable body leaves the fields empty.
func send(ctx context.Context, client *http.Client, method, target string, body any, headers map[string]string) (answer, error) {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return answer{}, err
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return answer{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return answer{}, err
	}
	out := answer{status: res.StatusCode}
	_ = json.Unmarshal(data, &out.fields)
	return out, nil
}

// console is a signed-in session with the management interface.
type console struct {
	client *http.Client
	base   string
	csrf   string
}

// signIn follows the same redirects as a browser and chooses one account on the
// lab provider's page.
func signIn(ctx context.Context, client *http.Client, base, subject string) (*console, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/auth/login", nil)
	if err != nil {
		return nil, err
	}
	page, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("open the sign-in page: %w", err)
	}
	page.Body.Close()
	at := *page.Request.URL
	if page.StatusCode != http.StatusOK || !at.Query().Has("state") {
		return nil, fmt.Errorf("the sign-in page answered %d", page.StatusCode)
	}
	form := at.Query()
	form.Set("subject", subject)
	at.RawQuery = ""
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, at.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	done, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sign in: %w", err)
	}
	done.Body.Close()
	if code := done.Request.URL.Query().Get("signin_error"); code != "" {
		return nil, fmt.Errorf("the sign-in as %s failed: %s", subject, code)
	}
	c := &console{client: client, base: base}
	me, err := c.do(ctx, http.MethodGet, "/api/v1/me", nil, "")
	if err != nil {
		return nil, err
	}
	if c.csrf = me.text("csrf_token"); c.csrf == "" {
		return nil, fmt.Errorf("%s has no session after the sign-in (%d)", subject, me.status)
	}
	return c, nil
}

// do sends a management request. etag guards a change against a newer state.
func (c *console) do(ctx context.Context, method, path string, body any, etag string) (answer, error) {
	headers := map[string]string{}
	if method != http.MethodGet {
		headers["Origin"], headers["X-CSRF-Token"] = c.base, c.csrf
	}
	if etag != "" {
		headers["If-Match"] = `"` + etag + `"`
	}
	return send(ctx, c.client, method, c.base+path, body, headers)
}

// must is do for requests that have one successful status.
func (c *console) must(ctx context.Context, want int, method, path string, body any, etag string) (answer, error) {
	a, err := c.do(ctx, method, path, body, etag)
	if err == nil && a.status != want {
		err = fmt.Errorf("%s %s answered %d %s", method, path, a.status, a.text("reason"))
	}
	return a, err
}

// find returns the list item whose field has the given value.
func (c *console) find(ctx context.Context, path, field, value string) (map[string]any, error) {
	a, err := c.must(ctx, http.StatusOK, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	items, _ := a.fields["items"].([]any)
	for _, item := range items {
		if m, ok := item.(map[string]any); ok && m[field] == value {
			return m, nil
		}
	}
	return nil, nil
}

func origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" {
		return "", fmt.Errorf("%w: %q is not an origin such as http://127.0.0.1:8081", errUsage, raw)
	}
	return u.Scheme + "://" + u.Host, nil
}
