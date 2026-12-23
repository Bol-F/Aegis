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
	"slices"
	"strings"
	"syscall"
	"time"
)

const probeTimeout = 2 * time.Second

// probeCauses lists every outcome of a connection attempt.
var probeCauses = []string{"connected", "refused", "timeout", "unresolved", "unreachable"}

type probeResult struct {
	Address  string `json:"address"`
	Cause    string `json:"cause"`    // One of probeCauses.
	Expected string `json:"expected"` // The accepted causes, separated by commas.
	OK       bool   `json:"ok"`
}

// causes collects --expect, which may be repeated or hold a list.
type causes []string

func (c *causes) String() string { return strings.Join(*c, ",") }

func (c *causes) Set(s string) error {
	for cause := range strings.SplitSeq(s, ",") {
		if !slices.Contains(probeCauses, cause) {
			return fmt.Errorf("unknown cause %q, use %s", cause, strings.Join(probeCauses, ", "))
		}
		if !slices.Contains(*c, cause) {
			*c = append(*c, cause)
		}
	}
	return nil
}

// runProbe opens a TCP connection to each address and sends nothing. A failed
// connection alone does not prove isolation: a stopped target often refuses and
// a misspelled one does not resolve. The caller therefore names each cause that
// it accepts.
func runProbe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	set := flag.NewFlagSet("probe", flag.ContinueOnError)
	var targets values
	set.Var(&targets, "url", "HTTP or HTTPS URL to connect to, repeatable")
	var expect causes
	set.Var(&expect, "expect", "accepted `cause`: "+strings.Join(probeCauses, ", ")+"; repeatable or separated by commas (default connected)")
	if err := parse(set, args, stderr, "url"); err != nil {
		return err
	}
	if len(expect) == 0 {
		expect = causes{"connected"}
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
		r := probeResult{Address: address, Cause: cause, Expected: expect.String(), OK: slices.Contains(expect, cause)}
		if !r.OK {
			unexpected++
		}
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s\n", line)
	}
	if unexpected > 0 {
		return fmt.Errorf("%d of %d addresses did not end as expected (%s)", unexpected, len(targets), expect.String())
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
