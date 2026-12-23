package main

import (
	"bytes"
	"context"
	"crypto/tls"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/manage"
)

const (
	checkpointTimeout = 60 * time.Second
	// evidenceLimit bounds one answer of the evidence listener.
	evidenceLimit = 64 << 20
	reportRetry   = 5 * time.Second
)

// verifier is the independent job. It holds only public audit keys, its own
// client certificate and the position that it confirmed last.
type verifier struct {
	base     string
	client   *http.Client
	trusted  evidence.Trusted
	headPath string
	// first allows a run without a saved position. The first run cannot detect
	// what happened before it.
	first bool
}

func runCheckpoint(ctx context.Context, args []string) error {
	var base, ca, cert, key, head string
	var keys stringList
	var first bool
	var every, fullEvery time.Duration
	if err := flags("checkpoint", args, func(fs *flag.FlagSet) {
		fs.StringVar(&base, "url", "", "evidence listener, for example https://aegis:8443")
		fs.StringVar(&ca, "ca", "", "certificate authority of the listener")
		fs.StringVar(&cert, "cert", "", "client certificate")
		fs.StringVar(&key, "cert-key", "", "client certificate key")
		fs.StringVar(&head, "head", "", "file with the last confirmed position, kept outside the installation")
		fs.BoolVar(&first, "first", false, "allow a start without a saved position")
		fs.DurationVar(&every, "every", 0, "repeat after this pause instead of running once")
		fs.DurationVar(&fullEvery, "full-every", 24*time.Hour, "how often a repeating job checks the whole ledger again")
		fs.Var(&keys, "key", "audit public key file, repeatable")
	}); err != nil {
		return err
	}
	v, err := newVerifier(base, ca, cert, key, head, first, keys)
	if err != nil {
		return &exitError{evidence.Incomplete.ExitCode(), err}
	}
	plan := schedule{every: every, fullEvery: fullEvery}
	for {
		full := plan.full(time.Now())
		report, err := v.run(ctx, full)
		pause := plan.ran(time.Now(), full, report.Status, err)
		line, _ := json.Marshal(struct {
			At   string `json:"at"`
			Full bool   `json:"full"`
			evidence.Report
			Error string `json:"error,omitzero"`
		}{time.Now().UTC().Format(time.RFC3339), full, report, message(err)})
		fmt.Println(string(line))
		if every <= 0 {
			switch {
			case report.Status != evidence.Verified:
				return &exitError{report.Status.ExitCode(), errors.Join(errors.New(string(report.Status)), err)}
			case err != nil:
				// The ledger is fine, but nobody was told.
				return &exitError{evidence.Incomplete.ExitCode(), err}
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
	}
}

// schedule decides when a repeating job checks the whole ledger again.
type schedule struct {
	every, fullEvery time.Duration
	// passed is the last time that the whole ledger was confirmed.
	passed time.Time
}

// full is true at the start, from time to time, and after a mismatch until the
// whole ledger passes. Otherwise the newer events alone would soon make a
// changed ledger look confirmed again.
func (s *schedule) full(now time.Time) bool {
	return s.passed.IsZero() || now.Sub(s.passed) >= s.fullEvery
}

// ran takes in a result and returns the pause before the next run.
func (s *schedule) ran(now time.Time, full bool, status evidence.Status, err error) time.Duration {
	switch {
	case status == evidence.Mismatch:
		s.passed = time.Time{}
		if err != nil {
			// Dispatch stays open until this report arrives.
			return min(s.every, reportRetry)
		}
	case full && err == nil && status == evidence.Verified:
		s.passed = now
	}
	return s.every
}

func message(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func newVerifier(base, ca, cert, key, head string, first bool, keys []string) (*verifier, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || head == "" {
		return nil, errors.New("checkpoint needs --url with an HTTPS origin and --head")
	}
	trusted, err := loadPublicKeys(keys)
	if err != nil {
		return nil, err
	}
	if len(trusted) == 0 {
		return nil, errors.New("checkpoint needs at least one --key")
	}
	roots, err := pool(ca)
	if err != nil {
		return nil, err
	}
	if roots == nil {
		return nil, errors.New("checkpoint needs --ca")
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, errors.New("the client certificate is not usable")
	}
	return &verifier{base: base, trusted: trusted, headPath: head, first: first, client: &http.Client{
		Timeout:       checkpointTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{pair}}},
	}}, nil
}

// run verifies the ledger against the saved position, saves the new position
// and reports it. A full run also checks the events before the saved position
// again. The saved position never moves on a mismatch.
func (v *verifier) run(ctx context.Context, full bool) (evidence.Report, error) {
	incomplete := evidence.Report{Status: evidence.Incomplete}
	head, err := loadHead(v.headPath)
	if _, statErr := os.Stat(v.headPath); errors.Is(statErr, os.ErrNotExist) {
		if !v.first {
			return incomplete, errors.New("no position is saved, start once with --first")
		}
		head, err = nil, nil
	}
	if err != nil {
		return incomplete, err
	}
	walk := evidence.Walk(v.trusted, head)
	if head != nil && !full {
		walk = evidence.Resume(v.trusted, head)
	}
	target := int64(-1)
	for {
		page, end, err := v.fetch(ctx, walk.At())
		if err != nil {
			return incomplete, err
		}
		if target < 0 {
			// Events that arrive during the run belong to the next one.
			target = end
		}
		before := walk.At()
		report := walk.Next(bytes.NewReader(page))
		if report.Status == evidence.Mismatch {
			at := head
			if at == nil {
				at = &evidence.SavedHead{Seq: "0", Tag: fmt.Sprintf("%0*x", 2*evidence.TagSize, 0)}
			}
			return report, v.report(ctx, "mismatch", *at)
		}
		if report.Last == nil {
			return report, errors.New(report.Detail)
		}
		at, err := strconv.ParseInt(report.Last.Seq, 10, 64)
		if err != nil {
			return incomplete, err
		}
		empty := before != nil && before.Seq == report.Last.Seq
		switch {
		case at < target && empty:
			return incomplete, errors.New("the evidence listener withholds a part of the ledger")
		case at < target:
		case head == nil:
			// Without a saved position the first pass only establishes one. The
			// next, possibly empty range is then checked against it.
			head = report.Last
			walk = evidence.Resume(v.trusted, head)
		case report.Status == evidence.Verified:
			if err := saveHead(v.headPath, *report.Last); err != nil {
				return report, err
			}
			return report, v.report(ctx, "verified", *report.Last)
		}
		// A ledger that ends before the saved position gives an empty range
		// next, which is a mismatch.
	}
}

// fetch returns the range after a position and the end of the ledger as the
// server states it. The end only decides when a run stops.
func (v *verifier) fetch(ctx context.Context, from *evidence.SavedHead) (page []byte, end int64, err error) {
	after := "0"
	if from != nil {
		after = from.Seq
	}
	if _, err := strconv.ParseInt(after, 10, 64); err != nil {
		return nil, 0, errors.New("the saved position is not valid")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.base+"/api/v1/evidence?after_seq="+after, nil)
	if err != nil {
		return nil, 0, err
	}
	res, err := v.client.Do(req)
	if err != nil {
		return nil, 0, errors.New("the evidence listener is not reachable")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("the evidence listener answered %d", res.StatusCode)
	}
	if end, err = strconv.ParseInt(res.Header.Get(manage.LedgerEndHeader), 10, 64); err != nil {
		return nil, 0, errors.New("the evidence listener did not state the end of the ledger")
	}
	page, err = io.ReadAll(io.LimitReader(res.Body, evidenceLimit+1))
	if err != nil || len(page) > evidenceLimit {
		return nil, 0, errors.New("the evidence could not be read completely")
	}
	return page, end, nil
}

func (v *verifier) report(ctx context.Context, status string, head evidence.SavedHead) error {
	body, err := json.Marshal(manage.CheckpointReport{Status: status, Seq: head.Seq, Tag: head.Tag})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.base+"/api/v1/checkpoints", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := v.client.Do(req)
	if err != nil {
		return errors.New("the report was not delivered")
	}
	defer func() { _ = res.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the report was answered with %d %s", res.StatusCode, answer)
	}
	return nil
}
