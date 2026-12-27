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
	"regexp"
	"strconv"
	"strings"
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
	// passed is the last check of the whole ledger in this process. wholeAt also
	// counts the certificate of an earlier one.
	passed, wholeAt time.Time
	loaded          bool
	doubt           bool // a mismatch that no check of the whole ledger has cleared
	told            bool // and Aegis knows about it
	stuck           bool // a range of the whole ledger cannot be read
	frozen          bool // the newest freeze of dispatch has not ended
}

func runCheckpoint(ctx context.Context, args []string) error {
	var base, ca, cert, key, head, code string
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
		fs.StringVar(&code, "accept-recovery", "", "move the saved position to a restored ledger, once, with the code from aegis admin recover")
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
	job := &watch{verifier: v, every: every, fullEvery: fullEvery, print: func(full bool, report evidence.Report, err error) {
		line, _ := json.Marshal(struct {
			At   string `json:"at"`
			Full bool   `json:"full"`
			evidence.Report
			Error string `json:"error,omitzero"`
		}{time.Now().UTC().Format(time.RFC3339), full, report, message(err)})
		fmt.Println(string(line))
	}}
	if code != "" {
		if every > 0 || !recoveryCode.MatchString(code) {
			return &exitError{2, errors.New("--accept-recovery needs the code from aegis admin recover and runs once, without --every")}
		}
		report, err := v.accept(ctx, code)
		job.print(true, report, err)
		return result(report, err)
	}
	if every <= 0 {
		return job.once(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(job.step(ctx, time.Now)):
		}
	}
}

// watch confirms the newer events often and the whole ledger now and then. The
// whole ledger can take hours, so it is read in pieces between the reports.
type watch struct {
	*verifier
	every, fullEvery time.Duration
	print            func(full bool, report evidence.Report, err error)
	whole            *evidence.Walker
}

// recent confirms the newer events, or the whole ledger if they are not enough.
func (w *watch) recent(ctx context.Context, now time.Time) (evidence.Report, error) {
	if !w.loaded {
		w.loaded, w.wholeAt = true, w.certified()
	}
	if w.doubt && !w.told {
		// Dispatch may still be open, and the check below can take hours.
		if err := w.mismatch(ctx); err != nil {
			report := evidence.Report{Status: evidence.Mismatch}
			w.print(false, report, err)
			return report, err
		}
	}
	age, before := now.Sub(w.wholeAt), w.passed
	report, err := w.run(ctx, w.doubt || w.wholeAt.IsZero() || age < 0 || age > 2*w.fullEvery)
	w.print(w.passed != before, report, err)
	if report.Status == evidence.Mismatch {
		w.whole = nil
	}
	return report, err
}

// step runs until the next report is due and returns the pause before it.
func (w *watch) step(ctx context.Context, clock func() time.Time) time.Duration {
	due := clock().Add(w.every)
	if w.stuck {
		// The next step reports as soon as the range could be read.
		if _, err := w.piece(ctx); err != nil {
			return min(w.every, reportRetry)
		}
		return 0
	}
	before := w.passed
	report, err := w.recent(ctx, clock())
	switch {
	case report.Status == evidence.Mismatch && err != nil:
		return min(w.every, reportRetry)
	case report.Status != evidence.Verified, w.doubt, w.passed != before:
		return w.every
	}
	if w.whole == nil && clock().Sub(w.passed) >= w.fullEvery {
		w.whole = evidence.Walk(w.trusted, report.Last)
	}
	// At least one piece, so that a slow listener cannot stop the check.
	for more := true; more && w.whole != nil && ctx.Err() == nil; more = clock().Before(due) {
		if _, err := w.piece(ctx); err != nil {
			return min(w.every, reportRetry)
		}
	}
	return max(0, due.Sub(clock()))
}

// piece checks the next range of the whole ledger. Nothing is confirmed while
// a range cannot be read.
func (w *watch) piece(ctx context.Context) (evidence.Report, error) {
	report := evidence.Report{Status: evidence.Incomplete}
	page, _, err := w.fetch(ctx, w.whole.At())
	if ctx.Err() != nil {
		// The job ends. That says nothing about the ledger.
		return report, ctx.Err()
	}
	if errors.Is(err, errRemoved) && w.whole.At() != nil {
		// The owner removed events during this check. Only the signed event about
		// it can explain the new start, so nothing read so far counts.
		w.whole = w.whole.Again()
		return report, nil
	}
	if err != nil && !w.reachable(ctx) {
		// Aegis is down, not this range. The certificate stays for the next start.
		w.stuck = true
		w.print(true, report, err)
		return report, err
	}
	if err == nil {
		report = w.whole.Next(bytes.NewReader(page))
		switch {
		case report.Status == evidence.Verified:
			w.whole, w.stuck = nil, false
			err = w.pass()
		case report.Status == evidence.Mismatch:
			w.whole, w.stuck = nil, false
			err = w.mismatch(ctx)
		case report.Last != nil:
			if w.stuck {
				w.stuck = false
				err = w.certify()
			}
			return report, err
		default:
			err = errors.New(report.Detail)
		}
	}
	if w.whole != nil {
		w.stuck = true
		err = errors.Join(err, w.certify())
	}
	w.print(true, report, err)
	return report, err
}

// reachable tells whether the newer events can be read now.
func (w *watch) reachable(ctx context.Context) bool {
	head, err := loadHead(w.headPath)
	if err == nil {
		_, _, err = w.fetch(ctx, head)
	}
	return err == nil
}

// once is the job without repetition. The report comes first, then the check
// of the whole ledger decides the result.
func (w *watch) once(ctx context.Context) error {
	report, err := w.recent(ctx, time.Now())
	if report.Status == evidence.Verified && err == nil && w.passed.IsZero() {
		w.whole = evidence.Walk(w.trusted, report.Last)
		for w.whole != nil && err == nil {
			report, err = w.piece(ctx)
		}
	}
	return result(report, err)
}

// result is the exit code of a single run.
func result(report evidence.Report, err error) error {
	switch {
	case report.Status != evidence.Verified:
		return &exitError{report.Status.ExitCode(), errors.Join(errors.New(string(report.Status)), err)}
	case err != nil:
		// The ledger is fine, but nobody was told.
		return &exitError{evidence.Incomplete.ExitCode(), err}
	}
	return nil
}

func message(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// certificate says when the whole ledger was confirmed. It lies beside the
// saved position and names it. It exists only while nothing is in doubt: no
// mismatch, no unreadable range and no open freeze of dispatch. Without it a
// new process confirms nothing before it has read the whole ledger.
type certificate struct {
	WholeAt time.Time `json:"whole_at"`
	Seq     string    `json:"seq"`
	Tag     string    `json:"tag"`
}

func (v *verifier) certificatePath() string { return v.headPath + ".whole" }

// certified reads when the whole ledger was confirmed, or the zero time.
func (v *verifier) certified() time.Time {
	var c certificate
	data, err := os.ReadFile(v.certificatePath())
	head, errHead := loadHead(v.headPath)
	if err != nil || errHead != nil || json.Unmarshal(data, &c, json.RejectUnknownMembers(true)) != nil || c.Seq != head.Seq || c.Tag != head.Tag {
		return time.Time{}
	}
	return c.WholeAt
}

func (v *verifier) certify() error {
	head, err := loadHead(v.headPath)
	if err != nil || v.wholeAt.IsZero() || v.doubt || v.stuck || v.frozen {
		if err := os.Remove(v.certificatePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("the certificate of the whole check could not be removed")
		}
		return nil
	}
	data, err := json.Marshal(certificate{v.wholeAt, head.Seq, head.Tag})
	if err == nil {
		err = replaceFile(v.certificatePath(), append(data, '\n'))
	}
	if err != nil {
		return errors.New("the certificate of the whole check could not be saved")
	}
	return nil
}

// pass takes in that the whole ledger was confirmed.
func (v *verifier) pass() error {
	v.passed = time.Now().UTC()
	v.wholeAt, v.doubt, v.told = v.passed, false, false
	return v.certify()
}

// mismatch withdraws the certificate and reports the saved position.
func (v *verifier) mismatch(ctx context.Context) error {
	v.doubt, v.told = true, false
	withdrawn := v.certify()
	at, err := loadHead(v.headPath)
	if err != nil {
		at = &evidence.SavedHead{Seq: "0", Tag: fmt.Sprintf("%0*x", 2*evidence.TagSize, 0)}
	}
	err = v.report(ctx, "mismatch", *at)
	v.told = err == nil
	return errors.Join(err, withdrawn)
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
	whole := full || head == nil
	walk := evidence.Walk(v.trusted, head)
	if head != nil && !full {
		walk = evidence.Resume(v.trusted, head)
	}
	target := int64(-1)
	frozen := false // as far as the replaced walker knew
	for {
		page, end, err := v.fetch(ctx, walk.At())
		if errors.Is(err, errRemoved) && !whole {
			// Only the ledger from its start can say whether the owner did that.
			return v.run(ctx, true)
		}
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
			return report, v.mismatch(ctx)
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
		case !walk.Whole():
			// The range after the end is empty and shows what is missing.
		case head == nil:
			// Without a saved position the first pass only establishes one. The
			// next, possibly empty range is then checked against it.
			head = report.Last
			frozen, _ = walk.Freeze()
			walk = evidence.Resume(v.trusted, head)
		case report.Status == evidence.Verified:
			if open, _ := walk.Freeze(); open && !whole {
				// Something found a mismatch since the saved position, perhaps an
				// earlier release of this job. Newer events cannot clear that.
				return v.run(ctx, true)
			}
			if err := saveHead(v.headPath, *report.Last); err != nil {
				return report, err
			}
			if open, seen := walk.Freeze(); seen {
				v.frozen = open
			} else if whole {
				v.frozen = frozen
			}
			certify := v.certify
			if whole {
				certify = v.pass
			}
			if err := certify(); err != nil {
				return report, err
			}
			return report, v.confirm(ctx, *report.Last)
		}
		// A ledger that ends before the saved position gives an empty range
		// next, which is a mismatch.
	}
}

var errRemoved = errors.New("the evidence listener says that the events after this position were removed")

var recoveryCode = regexp.MustCompile(`^[0-9a-f]{32}$`)

// accept moves the saved position to a ledger that was restored from a backup.
// The code comes from the person who ran the recovery on the other machine. So
// neither the database nor a signed event can move the position by itself.
func (v *verifier) accept(ctx context.Context, code string) (evidence.Report, error) {
	incomplete := evidence.Report{Status: evidence.Incomplete}
	old, err := loadHead(v.headPath)
	if err != nil {
		return incomplete, err
	}
	walk := evidence.WalkRestored(v.trusted, old)
	report, target := incomplete, int64(-1)
	for at := int64(0); target < 0 || at < target; {
		page, end, err := v.fetch(ctx, walk.At())
		if err != nil {
			return incomplete, err
		}
		if target < 0 {
			target = end
		}
		before := at
		switch report = walk.Next(bytes.NewReader(page)); {
		case report.Status == evidence.Mismatch:
			return report, v.mismatch(ctx)
		case report.Last == nil:
			return report, errors.New(report.Detail)
		}
		if at, err = strconv.ParseInt(report.Last.Seq, 10, 64); err != nil {
			return incomplete, err
		}
		if at < target && at == before {
			return incomplete, errors.New("the evidence listener withholds a part of the ledger")
		}
	}
	if !walk.Whole() {
		return walk.Unexplained(), v.mismatch(ctx)
	}
	// The saved position can still be there, for example after a run that was
	// interrupted. Then nothing has to be given up.
	kept := report.Status == evidence.Verified
	found := walk.Recovered()
	switch named := found != nil && strings.HasPrefix(found.Tag, code); {
	case !named && kept:
		return incomplete, errors.New("the newest recovery in the ledger has another code, and the saved position is still part of the ledger")
	case !named:
		return evidence.Report{Status: evidence.Mismatch, Detail: "the saved position is missing, and the newest recovery in the ledger has another code"}, v.mismatch(ctx)
	case !kept && !found.Replaces(old):
		return evidence.Report{Status: evidence.Mismatch, Detail: "the recovery was made for another position, run aegis admin recover again with this saved position"}, v.mismatch(ctx)
	}
	report = evidence.Report{Status: evidence.Verified, Detail: "the chain is valid and contains the accepted recovery", Last: report.Last}
	if !kept {
		// The lost position stays as evidence of what was confirmed.
		data, err := os.ReadFile(v.headPath)
		if err == nil {
			err = keepLost(v.headPath+".lost-"+old.Seq, data)
		}
		if err != nil {
			return report, errors.New("the lost position could not be kept, so nothing was changed")
		}
	}
	if err := writeHead(v.headPath, *report.Last); err != nil {
		return report, err
	}
	v.frozen, _ = walk.Freeze()
	if err := v.pass(); err != nil {
		return report, err
	}
	return report, v.confirm(ctx, *report.Last)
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
	if res.StatusCode == http.StatusGone {
		return nil, 0, errRemoved
	}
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

// confirm reports a confirmed position. If Aegis holds something else there,
// the ledger is in doubt.
func (v *verifier) confirm(ctx context.Context, head evidence.SavedHead) error {
	err := v.report(ctx, "verified", head)
	if errors.Is(err, errContradicted) {
		// Aegis has already frozen dispatch.
		v.doubt, v.told = true, true
		return errors.Join(err, v.certify())
	}
	return err
}

var errContradicted = errors.New("the stored ledger contradicts the confirmed position")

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
		if res.StatusCode == http.StatusConflict && bytes.Contains(answer, []byte("ledger_mismatch")) {
			return errContradicted
		}
		return fmt.Errorf("the report was answered with %d %s", res.StatusCode, answer)
	}
	return nil
}

// keepLost writes a lost position to a new file. An earlier one with the same
// number belongs to another history and is evidence too.
func keepLost(path string, data []byte) error {
	for name, n := path, 2; ; name, n = fmt.Sprintf("%s-%d", path, n), n+1 {
		if there, err := os.ReadFile(name); errors.Is(err, os.ErrNotExist) {
			return replaceFile(name, data)
		} else if err != nil || bytes.Equal(there, data) {
			return err
		}
	}
}
