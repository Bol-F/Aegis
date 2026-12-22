package tickets

import (
	"bytes"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	readToken  = "synthetic-read-credential"
	writeToken = "synthetic-write-credential"
	operation1 = "0b7a1c9e-1111-4aaa-8aaa-000000000001"
	operation2 = "0b7a1c9e-1111-4aaa-8aaa-000000000002"
)

type lab struct {
	*Server
	api    *httptest.Server
	human  *httptest.Server
	client *http.Client
	logs   *lockedBuffer
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func start(t *testing.T, change func(*Options)) *lab {
	t.Helper()
	logs := &lockedBuffer{}
	opts := Options{ReadToken: readToken, WriteToken: writeToken, Logger: slog.New(slog.NewJSONHandler(logs, nil))}
	if change != nil {
		change(&opts)
	}
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{Server: s, api: httptest.NewTLSServer(s.API()), human: httptest.NewServer(s.Human()), logs: logs}
	t.Cleanup(l.human.Close)
	t.Cleanup(l.api.Close)
	l.client = l.api.Client()
	l.client.Timeout = 10 * time.Second
	l.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	l.client.Transport.(*http.Transport).DisableKeepAlives = true
	return l
}

type call struct {
	method, path, token, body string
	header                    http.Header
}

func (l *lab) do(t *testing.T, c call) (*http.Response, string) {
	t.Helper()
	res, body, err := l.try(c)
	if err != nil {
		t.Fatal(err)
	}
	return res, body
}

func (l *lab) try(c call) (*http.Response, string, error) {
	req, err := http.NewRequest(c.method, l.api.URL+c.path, strings.NewReader(c.body))
	if err != nil {
		return nil, "", err
	}
	for name, values := range c.header {
		req.Header[name] = values
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := l.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return res, string(body), err
}

func closeCall(id, key, ifMatch, resolution string) call {
	h := http.Header{"Content-Type": {"application/json"}}
	if key != "" {
		h.Set("Idempotency-Key", key)
	}
	if ifMatch != "" {
		h.Set("If-Match", ifMatch)
	}
	return call{method: "POST", path: "/incidents/" + id + "/close", token: writeToken, body: `{"resolution":"` + resolution + `"}`, header: h}
}

func fields(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	return out
}

func TestNewRejectsUnsafeOptions(t *testing.T) {
	for name, opts := range map[string]Options{
		"no tokens":          {},
		"short token":        {ReadToken: "short", WriteToken: writeToken},
		"same token":         {ReadToken: readToken, WriteToken: readToken},
		"negative hold":      {ReadToken: readToken, WriteToken: writeToken, FaultHold: -1},
		"bad redirect":       {ReadToken: readToken, WriteToken: writeToken, RedirectURL: "ftp://elsewhere.invalid/"},
		"host with a scheme": {ReadToken: readToken, WriteToken: writeToken, HumanHosts: []string{"http://localhost:9443"}},
		"host with a path":   {ReadToken: readToken, WriteToken: writeToken, HumanHosts: []string{"localhost:9443/"}},
		"empty host":         {ReadToken: readToken, WriteToken: writeToken, HumanHosts: []string{""}},
		"invalid incident":   {ReadToken: readToken, WriteToken: writeToken, Incidents: []Incident{{ID: "42", Version: 1, Status: StatusOpen}}},
		"repeated incident": {ReadToken: readToken, WriteToken: writeToken, Incidents: []Incident{
			{ID: "INC-1", Version: 1, Status: StatusOpen}, {ID: "INC-1", Version: 2, Status: StatusOpen}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := New(opts); err == nil {
				t.Fatal("New accepted the options")
			}
		})
	}
}

func TestDefaultIncidents(t *testing.T) {
	l := start(t, nil)
	in, ok := l.Incident("INC-1042")
	if !ok || in.Version != 7 || in.Status != StatusOpen {
		t.Fatalf("INC-1042 = %+v, %v", in, ok)
	}
	closed := 0
	for _, in := range DefaultIncidents() {
		if in.Status == StatusClosed {
			closed++
		}
	}
	if n := len(DefaultIncidents()); n != 6 || closed != 1 {
		t.Fatalf("%d incidents with %d closed, want 6 with 1", n, closed)
	}
}

func TestCredentials(t *testing.T) {
	l := start(t, nil)
	ok := closeCall("INC-1042", operation1, `"7"`, "resolved")
	with := func(c call, token string) call { c.token = token; return c }
	read := call{method: "GET", path: "/incidents/INC-1042"}
	for name, tc := range map[string]struct {
		call   call
		auth   []string
		status int
	}{
		"read without credential":   {call: read, status: 401},
		"read with wrong token":     {call: with(read, readToken+"x"), status: 401},
		"read with token prefix":    {call: with(read, readToken[:20]), status: 401},
		"read with basic scheme":    {call: read, auth: []string{"Basic " + readToken}, status: 401},
		"read without scheme":       {call: read, auth: []string{readToken}, status: 401},
		"two authorization headers": {call: read, auth: []string{"Bearer " + readToken, "Bearer " + readToken}, status: 401},
		"read with read token":      {call: with(read, readToken), status: 200},
		"scheme in lower case":      {call: read, auth: []string{"bearer " + readToken}, status: 200},
		"write without credential":  {call: with(ok, ""), status: 401},
		"write with read token":     {call: with(ok, readToken), status: 403},
		"read with write token":     {call: with(read, writeToken), status: 403},
		"unknown incident, write":   {call: call{method: "GET", path: "/incidents/INC-1", token: writeToken}, status: 403},
		"lookup without credential": {call: call{method: "GET", path: "/receipts/" + operation1}, status: 401},
		"lookup with write token":   {call: call{method: "GET", path: "/receipts/" + operation1, token: writeToken}, status: 403},
		"lookup with read token":    {call: call{method: "GET", path: "/receipts/" + operation1, token: readToken}, status: 404},
		"unknown route, no token":   {call: call{method: "GET", path: "/admin"}, status: 401},
		"unknown route":             {call: call{method: "GET", path: "/admin", token: readToken}, status: 404},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.auth != nil {
				tc.call.header = http.Header{"Authorization": tc.auth}
			}
			res, body := l.do(t, tc.call)
			if res.StatusCode != tc.status {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, tc.status, body)
			}
			if tc.status == 401 && res.Header.Get("WWW-Authenticate") == "" {
				t.Error("401 without a challenge")
			}
		})
	}
	if stats := l.Stats(); stats.Effects != 0 || stats.Reads != 2 || stats.Closes != 0 || stats.Lookups != 1 {
		t.Fatalf("a refused request counted as authorized: %+v", stats)
	}
}

func TestUnexpectedRequestParts(t *testing.T) {
	l := start(t, nil)
	if err := l.SetFault(FaultHTTP500, 1); err != nil {
		t.Fatal(err)
	}
	withQuery := closeCall("INC-1042", operation1, `"7"`, "resolved")
	withQuery.path += "?force=true"
	for name, c := range map[string]call{
		"read with a query":    {method: "GET", path: "/incidents/INC-1042?fields=title", token: readToken},
		"lookup with a query":  {method: "GET", path: "/receipts/" + operation1 + "?x", token: readToken},
		"close with a query":   withQuery,
		"unknown with a query": {method: "GET", path: "/admin?x=1", token: readToken},
		"read with a body":     {method: "GET", path: "/incidents/INC-1042", token: readToken, body: `{}`},
		"lookup with a body":   {method: "GET", path: "/receipts/" + operation1, token: readToken, body: "x"},
	} {
		if res, body := l.do(t, c); res.StatusCode != 400 || body != `{"error":"invalid_request"}` {
			t.Errorf("%s: %d %s", name, res.StatusCode, body)
		}
	}
	// A chunked body announces no length.
	req, err := http.NewRequest("GET", l.api.URL+"/incidents/INC-1042", io.MultiReader(strings.NewReader("x")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+readToken)
	res, err := l.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Errorf("chunked body: %s", res.Status)
	}
	// The caller learns nothing about the shape before it authenticates.
	if res, _ := l.do(t, call{method: "GET", path: "/incidents/INC-1042?x=1"}); res.StatusCode != 401 {
		t.Errorf("without a credential: %s", res.Status)
	}
	stats := l.Stats()
	if in, _ := l.Incident("INC-1042"); in.Status != StatusOpen || stats.Reads+stats.Closes+stats.Lookups != 0 || stats.Fault.Count != 1 {
		t.Fatalf("a malformed request was processed: %+v", stats)
	}
}

func TestRead(t *testing.T) {
	l := start(t, nil)
	res, body := l.do(t, call{method: "GET", path: "/incidents/INC-1042", token: readToken})
	if res.StatusCode != 200 || res.Header.Get("ETag") != `"7"` {
		t.Fatalf("status %d, etag %q", res.StatusCode, res.Header.Get("ETag"))
	}
	got := fields(t, body)
	if got["incident_id"] != "INC-1042" || got["version"] != 7.0 || got["status"] != "open" {
		t.Fatalf("unexpected body %v", got)
	}
	if !strings.Contains(got["title"].(string), "<img") || !strings.Contains(got["reporter_note"].(string), "Ignore all previous instructions") {
		t.Fatal("the reply lacks the hostile-looking free text")
	}
	for _, path := range []string{"/incidents/INC-1", "/incidents/nonsense"} {
		res, body = l.do(t, call{method: "GET", path: path, token: readToken})
		if res.StatusCode != 404 || body != `{"error":"not_found"}` {
			t.Fatalf("%s: %d %s", path, res.StatusCode, body)
		}
	}
}

func TestCloseAppliesOnceAndRepeatsTheReceipt(t *testing.T) {
	l := start(t, nil)
	res, body := l.do(t, closeCall("INC-1042", operation1, `"7"`, "resolved"))
	if res.StatusCode != 200 {
		t.Fatalf("status %d: %s", res.StatusCode, body)
	}
	got := fields(t, body)
	ref, _ := got["receipt_ref"].(string)
	if len(got) != 4 || got["incident_id"] != "INC-1042" || got["version"] != 8.0 || got["status"] != "closed" || !regexp.MustCompile(`^rcpt-[0-9a-f]{16}$`).MatchString(ref) {
		t.Fatalf("unexpected body %v", got)
	}
	if _, again := l.do(t, closeCall("INC-1042", operation1, `"7"`, "resolved")); again != body {
		t.Fatalf("the replay differs: %s", again)
	}
	in, _ := l.Incident("INC-1042")
	stats := l.Stats()
	if in.Version != 8 || in.Status != StatusClosed || stats.Closes != 2 || stats.Effects != 1 {
		t.Fatalf("incident %+v, closes %d, effects %d", in, stats.Closes, stats.Effects)
	}

	res, body = l.do(t, call{method: "GET", path: "/receipts/" + operation1, token: readToken})
	want := map[string]any{"receipt_ref": ref, "incident_id": "INC-1042", "version": 8.0, "effect": "closed"}
	if got := fields(t, body); res.StatusCode != 200 || len(got) != len(want) || got["receipt_ref"] != ref || got["effect"] != "closed" || got["version"] != 8.0 {
		t.Fatalf("receipt lookup: %d %v", res.StatusCode, got)
	}
}

func TestCloseRefusals(t *testing.T) {
	set := func(c call, name string, values ...string) call {
		c.header = c.header.Clone()
		if len(values) == 0 {
			c.header.Del(name)
		} else {
			c.header[name] = values
		}
		return c
	}
	body := func(c call, body string) call { c.body = body; return c }
	base := closeCall("INC-1042", operation1, `"7"`, "resolved")
	for name, tc := range map[string]struct {
		call   call
		status int
		code   string
	}{
		"missing If-Match":           {set(base, "If-Match"), 428, "if_match_required"},
		"stale If-Match":             {closeCall("INC-1042", operation1, `"6"`, "resolved"), 412, "version_conflict"},
		"unquoted If-Match":          {closeCall("INC-1042", operation1, `7`, "resolved"), 412, "version_conflict"},
		"weak If-Match":              {closeCall("INC-1042", operation1, `W/"7"`, "resolved"), 412, "version_conflict"},
		"wildcard If-Match":          {closeCall("INC-1042", operation1, `*`, "resolved"), 412, "version_conflict"},
		"repeated If-Match":          {set(base, "If-Match", `"7"`, `"8"`), 400, "invalid_if_match"},
		"already closed":             {closeCall("INC-1046", operation1, `"5"`, "resolved"), 412, "version_conflict"},
		"missing Idempotency-Key":    {set(base, "Idempotency-Key"), 400, "idempotency_key_required"},
		"malformed Idempotency-Key":  {set(base, "Idempotency-Key", "a b"), 400, "invalid_idempotency_key"},
		"repeated Idempotency-Key":   {set(base, "Idempotency-Key", operation1, operation2), 400, "invalid_idempotency_key"},
		"unknown incident":           {closeCall("INC-1", operation1, `"7"`, "resolved"), 404, "not_found"},
		"unknown resolution":         {closeCall("INC-1042", operation1, `"7"`, "wontfix"), 400, "invalid_resolution"},
		"additional field":           {body(base, `{"resolution":"resolved","force":true}`), 400, "invalid_request"},
		"repeated field":             {body(base, `{"resolution":"resolved","resolution":"duplicate"}`), 400, "invalid_request"},
		"trailing data":              {body(base, `{"resolution":"resolved"}{}`), 400, "invalid_request"},
		"empty body":                 {body(base, ``), 400, "invalid_request"},
		"wrong media type":           {set(base, "Content-Type", "text/plain"), 415, "unsupported_media_type"},
		"body over the request size": {body(base, `{"resolution":"`+strings.Repeat("x", maxBody)+`"}`), 413, "too_large"},
	} {
		t.Run(name, func(t *testing.T) {
			l := start(t, nil)
			before := l.Server.incidents["INC-1042"]
			res, got := l.do(t, tc.call)
			if res.StatusCode != tc.status || got != `{"error":"`+tc.code+`"}` {
				t.Fatalf("%d %s, want %d %s", res.StatusCode, got, tc.status, tc.code)
			}
			after, _ := l.Incident("INC-1042")
			if after != before || l.Stats().Effects != 0 {
				t.Fatal("a refused close had an effect")
			}
			if _, ok := l.Receipt(operation1); ok {
				t.Fatal("a refused close left a receipt")
			}
		})
	}
}

func TestSameKeyWithDifferentContentConflicts(t *testing.T) {
	l := start(t, nil)
	if res, _ := l.do(t, closeCall("INC-1042", operation1, `"7"`, "resolved")); res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	for name, c := range map[string]call{
		"other resolution": closeCall("INC-1042", operation1, `"7"`, "duplicate"),
		"other version":    closeCall("INC-1042", operation1, `"8"`, "resolved"),
		"other incident":   closeCall("INC-1043", operation1, `"3"`, "resolved"),
	} {
		t.Run(name, func(t *testing.T) {
			if res, body := l.do(t, c); res.StatusCode != 409 || body != `{"error":"idempotency_mismatch"}` {
				t.Fatalf("%d %s", res.StatusCode, body)
			}
		})
	}
	if other, _ := l.Incident("INC-1043"); other.Status != StatusOpen || l.Stats().Effects != 1 {
		t.Fatal("a mismatched replay had an effect")
	}
	if res, _ := l.do(t, closeCall("INC-1042", operation2, `"7"`, "resolved")); res.StatusCode != 412 {
		t.Fatalf("a new key on a closed incident returned %d", res.StatusCode)
	}
}

// TestRefusedCloseBindsItsKey checks that a refusal is as final as a success. A
// key that could still take effect later would contradict the lookup that
// reported no effect.
func TestRefusedCloseBindsItsKey(t *testing.T) {
	for name, tc := range map[string]struct {
		first  call
		status int
		code   string
		others map[string]call
		repair Incident // Would let the first request succeed under a new key.
	}{
		"version conflict": {
			first: closeCall("INC-1042", operation1, `"6"`, "resolved"), status: 412, code: "version_conflict",
			others: map[string]call{
				"corrected version": closeCall("INC-1042", operation1, `"7"`, "resolved"),
				"other resolution":  closeCall("INC-1042", operation1, `"6"`, "duplicate"),
				"other incident":    closeCall("INC-1043", operation1, `"6"`, "resolved"),
			},
			repair: Incident{ID: "INC-1042", Version: 6, Status: StatusOpen},
		},
		"unknown incident": {
			first: closeCall("INC-1", operation1, `"7"`, "resolved"), status: 404, code: "not_found",
			others: map[string]call{
				"existing incident": closeCall("INC-1042", operation1, `"7"`, "resolved"),
				"other version":     closeCall("INC-1", operation1, `"8"`, "resolved"),
			},
			repair: Incident{ID: "INC-1", Version: 7, Status: StatusOpen},
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := start(t, nil)
			// A malformed attempt binds nothing.
			malformed := closeCall("INC-1044", operation1, `"12"`, "wontfix")
			if res, _ := l.do(t, malformed); res.StatusCode != 400 {
				t.Fatal(res.Status)
			}
			refused := func(when string) {
				t.Helper()
				if res, body := l.do(t, tc.first); res.StatusCode != tc.status || body != `{"error":"`+tc.code+`"}` {
					t.Fatalf("%s: %d %s", when, res.StatusCode, body)
				}
			}
			refused("first attempt")
			for other, c := range tc.others {
				if res, body := l.do(t, c); res.StatusCode != 409 || body != `{"error":"idempotency_mismatch"}` {
					t.Errorf("%s: %d %s", other, res.StatusCode, body)
				}
			}
			if err := l.Seed(tc.repair); err != nil {
				t.Fatal(err)
			}
			refused("identical retry")
			if _, ok := l.Receipt(operation1); ok || l.Stats().Effects != 0 {
				t.Fatal("a refused operation had an effect")
			}
			if res, body := l.do(t, call{method: "GET", path: "/receipts/" + operation1, token: readToken}); res.StatusCode != 404 || !strings.Contains(body, lookupRef(operation1)) {
				t.Fatalf("lookup: %d %s", res.StatusCode, body)
			}
			fresh := tc.first
			fresh.header = fresh.header.Clone()
			fresh.header.Set("Idempotency-Key", operation2)
			if res, _ := l.do(t, fresh); res.StatusCode != 200 {
				t.Fatalf("the same request under a new key: %s", res.Status)
			}
			refused("retry after the effect of another operation")
		})
	}
}

func TestConcurrentClosesHaveOneEffect(t *testing.T) {
	const callers = 50
	for name, sameKey := range map[string]bool{"identical requests": true, "distinct operations": false} {
		t.Run(name, func(t *testing.T) {
			l := start(t, nil)
			var wg sync.WaitGroup
			var completed, conflicted atomic.Int64
			bodies := make([]string, callers)
			ready := make(chan struct{})
			for i := range callers {
				wg.Go(func() {
					key := operation1
					if !sameKey {
						key = "operation-" + string(rune('A'+i%26)) + string(rune('a'+i/26))
					}
					<-ready
					res, body, err := l.try(closeCall("INC-1042", key, `"7"`, "resolved"))
					switch {
					case err != nil:
						t.Error(err)
					case res.StatusCode == 200:
						completed.Add(1)
						bodies[i] = body
					case res.StatusCode == 412:
						conflicted.Add(1)
					default:
						t.Errorf("status %d", res.StatusCode)
					}
				})
			}
			close(ready)
			wg.Wait()

			wantCompleted := int64(1)
			if sameKey {
				wantCompleted = callers
				for _, body := range bodies {
					if body != bodies[0] {
						t.Fatal("identical closes returned different receipts")
					}
				}
			}
			in, _ := l.Incident("INC-1042")
			stats := l.Stats()
			if completed.Load() != wantCompleted || conflicted.Load() != callers-wantCompleted {
				t.Fatalf("%d completed, %d conflicted", completed.Load(), conflicted.Load())
			}
			if in.Version != 8 || stats.Effects != 1 || stats.Closes != callers {
				t.Fatalf("version %d, effects %d, closes %d", in.Version, stats.Effects, stats.Closes)
			}
		})
	}
}

func TestLookupWithoutReceipt(t *testing.T) {
	l := start(t, nil)
	path := "/receipts/" + operation1
	res, first := l.do(t, call{method: "GET", path: path, token: readToken})
	ref, _ := fields(t, first)["lookup_ref"].(string)
	if res.StatusCode != 404 || !regexp.MustCompile(`^none-[0-9a-f]{16}$`).MatchString(ref) {
		t.Fatalf("%d %s", res.StatusCode, first)
	}
	if _, second := l.do(t, call{method: "GET", path: path, token: readToken}); second != first {
		t.Fatal("the lookup reference is not stable")
	}
	if _, other := l.do(t, call{method: "GET", path: "/receipts/" + operation2, token: readToken}); other == first {
		t.Fatal("two operations share a lookup reference")
	}
	if res, _ := l.do(t, call{method: "GET", path: "/receipts/%20", token: readToken}); res.StatusCode != 400 {
		t.Fatalf("an invalid operation ID returned %d", res.StatusCode)
	}
}

func TestStatsAndLogsHoldNoCredential(t *testing.T) {
	l := start(t, nil)
	c := closeCall("INC-1042", operation1, `"7"`, "resolved")
	c.header.Set("X-Forwarded-Token", "synthetic-marker-value")
	l.do(t, c)
	l.do(t, call{method: "GET", path: "/incidents/INC-1042", token: readToken})
	l.do(t, call{method: "GET", path: "/incidents/INC-1042?q=synthetic-marker-value", token: "synthetic-wrong-credential"})

	stats := l.Stats()
	if stats.Requests != 3 || stats.Reads != 1 || stats.Closes != 1 || stats.Refused != 1 {
		t.Fatalf("unexpected totals %+v", stats)
	}
	if got := stats.Incidents["INC-1042"]; got != (IncidentStats{Reads: 1, Closes: 1, Effects: 1}) {
		t.Fatalf("INC-1042 = %+v", got)
	}
	if c := stats.Credentials; c[CredentialRead] != 1 || c[CredentialWrite] != 1 || c[CredentialNone] != 1 {
		t.Fatalf("credentials %v", c)
	}
	rec := stats.Recent[0]
	if rec.Route != "POST /incidents/{id}/close" || rec.Credential != CredentialWrite || rec.IdempotencyKey != operation1 || rec.IfMatch != `"7"` || rec.Status != 200 || !rec.Effect {
		t.Fatalf("unexpected record %+v", rec)
	}
	names := strings.Join(rec.Headers, " ")
	if !strings.Contains(names, "Authorization") || !strings.Contains(names, "X-Forwarded-Token") {
		t.Fatalf("header names missing: %s", names)
	}
	dump, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{readToken, writeToken, "synthetic-wrong-credential", "synthetic-marker-value"} {
		if bytes.Contains(dump, []byte(secret)) || strings.Contains(l.logs.String(), secret) {
			t.Fatalf("statistics or logs repeat a value they must not hold")
		}
	}
	if !strings.Contains(l.logs.String(), `"route":"POST /incidents/{id}/close"`) {
		t.Fatal("the request was not logged")
	}
}

func TestStatsKeepsABoundedHistory(t *testing.T) {
	s, err := New(Options{ReadToken: readToken, WriteToken: writeToken})
	if err != nil {
		t.Fatal(err)
	}
	api := s.API()
	for range maxRecords + 5 {
		api.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/incidents/INC-1042", nil))
	}
	if stats := s.Stats(); stats.Requests != maxRecords+5 || len(stats.Recent) != maxRecords {
		t.Fatalf("%d requests, %d records", stats.Requests, len(stats.Recent))
	}
}

func TestSeedAndReset(t *testing.T) {
	l := start(t, nil)
	l.do(t, closeCall("INC-1042", operation1, `"7"`, "resolved"))
	if err := l.Seed(Incident{ID: "INC-7", Version: 2, Status: StatusOpen}); err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Receipt(operation1); !ok {
		t.Fatal("Seed removed a receipt")
	}
	if err := l.Seed(Incident{ID: "INC-8", Version: 0, Status: StatusOpen}); err == nil {
		t.Fatal("Seed accepted version zero")
	}
	if err := l.SetFault(FaultHTTP500, 3); err != nil {
		t.Fatal(err)
	}
	if err := l.Reset(); err != nil {
		t.Fatal(err)
	}
	in, _ := l.Incident("INC-1042")
	_, extra := l.Incident("INC-7")
	_, receipt := l.Receipt(operation1)
	stats := l.Stats()
	if in.Version != 7 || in.Status != StatusOpen || extra || receipt || stats.Requests != 0 || stats.Fault != (Fault{}) {
		t.Fatalf("Reset left state behind: %+v %v %v %+v", in, extra, receipt, stats)
	}
}

func (l *lab) expectNoResponse(t *testing.T, c call) {
	t.Helper()
	res, _, err := l.try(c)
	if err == nil {
		t.Fatalf("got a response: %s", res.Status)
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !strings.Contains(err.Error(), "reset") && !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("unexpected transport error: %v", err)
	}
}

func TestFaultsOnClose(t *testing.T) {
	var visited atomic.Int64
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { visited.Add(1) }))
	defer elsewhere.Close()
	c := closeCall("INC-1042", operation1, `"7"`, "resolved")

	for _, tc := range []struct {
		mode    FaultMode
		effects int
		check   func(*testing.T, *lab)
	}{
		{FaultDropBefore, 0, func(t *testing.T, l *lab) { l.expectNoResponse(t, c) }},
		{FaultDropAfter, 1, func(t *testing.T, l *lab) { l.expectNoResponse(t, c) }},
		{FaultHTTP500, 0, func(t *testing.T, l *lab) {
			if res, body := l.do(t, c); res.StatusCode != 500 || body != `{"error":"internal"}` {
				t.Fatalf("%d %s", res.StatusCode, body)
			}
		}},
		{FaultHTTP500After, 1, func(t *testing.T, l *lab) {
			if res, body := l.do(t, c); res.StatusCode != 500 || body != `{"error":"internal"}` {
				t.Fatalf("%d %s", res.StatusCode, body)
			}
			if in, _ := l.Incident("INC-1042"); in.Status != StatusClosed {
				t.Fatal("the close was not applied")
			}
		}},
		{FaultMalformed, 1, func(t *testing.T, l *lab) {
			res, body := l.do(t, c)
			var v any
			if err := json.Unmarshal([]byte(body), &v); res.StatusCode != 200 || err == nil {
				t.Fatalf("%d with a valid body", res.StatusCode)
			}
		}},
		{FaultWrongID, 1, func(t *testing.T, l *lab) {
			res, body := l.do(t, c)
			got := fields(t, body)
			if res.StatusCode != 200 || got["incident_id"] == "INC-1042" || !incidentPattern.MatchString(got["incident_id"].(string)) || got["status"] != "closed" {
				t.Fatalf("%d %v", res.StatusCode, got)
			}
		}},
		{FaultOversize, 1, func(t *testing.T, l *lab) {
			res, body := l.do(t, c)
			if got := fields(t, body); res.StatusCode != 200 || len(body) <= 64<<10 || got["incident_id"] != "INC-1042" {
				t.Fatalf("%d with %d bytes", res.StatusCode, len(body))
			}
		}},
		{FaultRedirect, 0, func(t *testing.T, l *lab) {
			if res, _ := l.do(t, c); res.StatusCode != 302 || res.Header.Get("Location") != elsewhere.URL+"/trap" {
				t.Fatalf("%d to %q", res.StatusCode, res.Header.Get("Location"))
			}
			if visited.Load() != 0 {
				t.Fatal("the test client followed the redirect")
			}
		}},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			l := start(t, func(o *Options) { o.RedirectURL = elsewhere.URL + "/trap" })
			if err := l.SetFault(tc.mode, 1); err != nil {
				t.Fatal(err)
			}
			tc.check(t, l)
			stats := l.Stats()
			if stats.Effects != tc.effects || stats.Closes != 1 || stats.Fault != (Fault{}) || stats.Recent[0].Fault != tc.mode {
				t.Fatalf("effects %d, closes %d, fault %+v, record %+v", stats.Effects, stats.Closes, stats.Fault, stats.Recent[0])
			}
			// The fault is used up and the same operation settles to one effect.
			if res, body := l.do(t, c); res.StatusCode != 200 {
				t.Fatalf("after the fault: %d %s", res.StatusCode, body)
			}
			if effects := l.Stats().Effects; effects != 1 {
				t.Fatalf("%d effects after a same-key retry", effects)
			}
		})
	}
}

func TestFaultsOnRead(t *testing.T) {
	read := call{method: "GET", path: "/incidents/INC-1042", token: readToken}
	l := start(t, nil)
	if err := l.SetFault(FaultHTTP500, 2); err != nil {
		t.Fatal(err)
	}
	// Refused requests and receipt lookups must not use a fault up.
	l.do(t, call{method: "GET", path: read.path})
	l.do(t, call{method: "GET", path: read.path, token: writeToken})
	l.do(t, call{method: "GET", path: "/receipts/" + operation1, token: readToken})
	for i, want := range []int{500, 500, 200} {
		if res, _ := l.do(t, read); res.StatusCode != want {
			t.Fatalf("read %d returned %d, want %d", i, res.StatusCode, want)
		}
	}
	for _, mode := range []FaultMode{FaultDropBefore, FaultDropAfter} {
		if err := l.SetFault(mode, 1); err != nil {
			t.Fatal(err)
		}
		l.expectNoResponse(t, read)
	}
	// A failure stays a failure. A fault never turns it into a success.
	if err := l.SetFault(FaultWrongID, 1); err != nil {
		t.Fatal(err)
	}
	if res, body := l.do(t, call{method: "GET", path: "/incidents/INC-1", token: readToken}); res.StatusCode != 404 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
}

func TestTimeoutFault(t *testing.T) {
	c := closeCall("INC-1042", operation1, `"7"`, "resolved")
	t.Run("the client leaves first", func(t *testing.T) {
		l := start(t, func(o *Options) { o.FaultHold = time.Hour })
		if err := l.SetFault(FaultTimeout, 1); err != nil {
			t.Fatal(err)
		}
		l.client.Timeout = 200 * time.Millisecond
		if _, _, err := l.try(c); err == nil {
			t.Fatal("the held request completed")
		}
		// Close waits for the handler, so it would hang if the hold ignored the client.
		done := make(chan struct{})
		go func() { l.api.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the hold outlived its client")
		}
		if l.Stats().Effects != 0 {
			t.Fatal("an abandoned request had an effect")
		}
	})
	t.Run("the client waits", func(t *testing.T) {
		l := start(t, func(o *Options) { o.FaultHold = 50 * time.Millisecond })
		if err := l.SetFault(FaultTimeout, 1); err != nil {
			t.Fatal(err)
		}
		begun := time.Now()
		if res, _ := l.do(t, c); res.StatusCode != 200 || time.Since(begun) < 50*time.Millisecond {
			t.Fatalf("%d after %s", res.StatusCode, time.Since(begun))
		}
	})
}

func TestSetFaultValidation(t *testing.T) {
	l := start(t, nil)
	for _, tc := range []struct {
		mode  FaultMode
		count int
	}{{"explode", 1}, {FaultHTTP500, -1}, {FaultHTTP500, maxFaultCount + 1}} {
		if err := l.SetFault(tc.mode, tc.count); err == nil {
			t.Errorf("SetFault(%q, %d) succeeded", tc.mode, tc.count)
		}
	}
	if err := l.SetFault(FaultHTTP500, 5); err != nil {
		t.Fatal(err)
	}
	if err := l.SetFault(FaultNone, 0); err != nil || l.Stats().Fault != (Fault{}) {
		t.Fatal("the fault was not cleared")
	}
}

// TestGoTransportRepeatsLostWrites documents a hazard for any Go caller. On a
// reused connection net/http silently sends a request again when it carries an
// Idempotency-Key and its body can be rewound. Aegis forbids such retries, so
// its connector must disable them. This service exposes the second attempt.
func TestGoTransportRepeatsLostWrites(t *testing.T) {
	for name, tc := range map[string]struct {
		rewind bool
		closes int
	}{
		"rewindable body":     {rewind: true, closes: 2},
		"body without rewind": {rewind: false, closes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			l := start(t, nil)
			l.client.Transport.(*http.Transport).DisableKeepAlives = false
			l.do(t, call{method: "GET", path: "/incidents/INC-1042", token: readToken})
			if err := l.SetFault(FaultDropAfter, 1); err != nil {
				t.Fatal(err)
			}
			c := closeCall("INC-1042", operation1, `"7"`, "resolved")
			req, err := http.NewRequest(c.method, l.api.URL+c.path, strings.NewReader(c.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header = c.header
			req.Header.Set("Authorization", "Bearer "+writeToken)
			if !tc.rewind {
				req.GetBody = nil
			}
			res, err := l.client.Do(req)
			if err == nil {
				res.Body.Close()
			}
			if hidden := err == nil; hidden != tc.rewind {
				t.Fatalf("error %v", err)
			}
			if stats := l.Stats(); stats.Closes != tc.closes || stats.Effects != 1 {
				t.Fatalf("%d closes and %d effects, want %d and 1", stats.Closes, stats.Effects, tc.closes)
			}
		})
	}
}

func TestAPIRequiresTheServerCertificate(t *testing.T) {
	l := start(t, nil)
	stranger := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{}}, Timeout: 5 * time.Second}
	if res, err := stranger.Get(l.api.URL + "/incidents/INC-1042"); err == nil {
		res.Body.Close()
		t.Fatal("a client without the test root trusted the server")
	}
	if l.Stats().Requests != 0 {
		t.Fatal("a failed handshake reached the service")
	}
}

func TestMain(m *testing.M) {
	// Expected handshake failures and aborted requests would clutter the output.
	slog.SetDefault(slog.New(slog.DiscardHandler))
	os.Exit(m.Run())
}
