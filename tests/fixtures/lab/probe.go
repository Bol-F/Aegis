package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"time"
)

const probeTimeout = 2 * time.Second

type probeResult struct {
	Address  string `json:"address"`
	Result   string `json:"result"` // reachable or blocked
	Cause    string `json:"cause"`  // connected, refused, timeout, unresolved or unreachable
	Expected string `json:"expected"`
	OK       bool   `json:"ok"`
}

// runProbe opens a TCP connection to each address and sends nothing. The cause
// tells a real network block from a service that is merely down.
func runProbe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("probe", flag.ContinueOnError)
	var targets values
	set.Var(&targets, "url", "HTTP or HTTPS URL to connect to, repeatable")
	expectBlocked := set.Bool("expect-blocked", false, "succeed only when no address can be reached")
	if err := parse(set, args, stderr, "url"); err != nil {
		return err
	}
	expected := "reachable"
	if *expectBlocked {
		expected = "blocked"
	}
	addresses := make([]string, 0, len(targets))
	for _, target := range targets {
		address, err := dialAddress(target)
		if err != nil {
			return err
		}
		addresses = append(addresses, address)
	}
	unexpected := 0
	for _, address := range addresses {
		cause := connect(ctx, address)
		if ctx.Err() != nil {
			return errors.New("interrupted")
		}
		r := probeResult{Address: address, Result: "blocked", Cause: cause, Expected: expected}
		if cause == "connected" {
			r.Result = "reachable"
		}
		if r.OK = r.Result == expected; !r.OK {
			unexpected++
		}
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s\n", line)
	}
	if unexpected > 0 {
		return fmt.Errorf("%d of %d addresses were not %s", unexpected, len(targets), expected)
	}
	return nil
}

func dialAddress(target string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("%w: --url needs an absolute HTTP or HTTPS URL", errUsage)
	}
	port := u.Port()
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return "", fmt.Errorf("%w: --url needs an absolute HTTP or HTTPS URL", errUsage)
	case port == "" && u.Scheme == "http":
		port = "80"
	case port == "":
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

func connect(ctx context.Context, address string) string {
	conn, err := (&net.Dialer{Timeout: probeTimeout}).DialContext(ctx, "tcp", address)
	if err == nil {
		conn.Close()
		return "connected"
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return "unresolved"
	}
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timeout"
	}
	if refused(err) {
		return "refused"
	}
	return "unreachable"
}

func refused(err error) bool {
	const windowsRefused = syscall.Errno(10061) // WSAECONNREFUSED has no portable name.
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, windowsRefused)
}

// runHealth succeeds when a GET returns a 2xx status. It ignores proxies and
// does not follow redirects.
func runHealth(ctx context.Context, args []string, stderr io.Writer) error {
	set := flag.NewFlagSet("health", flag.ContinueOnError)
	target := set.String("url", "", "URL to request, for example http://127.0.0.1:9090/healthz")
	if err := parse(set, args, stderr, "url"); err != nil {
		return err
	}
	if _, err := dialAddress(*target); err != nil {
		return err
	}
	client := &http.Client{
		Timeout:       probeTimeout,
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, *target, nil)
	if err != nil {
		return fmt.Errorf("%w: invalid URL", errUsage)
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("unhealthy: %w", err)
	}
	res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("unhealthy: status %d", res.StatusCode)
	}
	return nil
}
