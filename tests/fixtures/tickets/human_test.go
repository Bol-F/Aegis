package tickets

import (
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func (l *lab) page(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	res, err := http.Get(l.human.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

func (l *lab) control(t *testing.T, path, contentType, body string) *http.Response {
	t.Helper()
	res, err := http.Post(l.human.URL+path, contentType, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func TestHumanPagesShowHostileTextLiterally(t *testing.T) {
	l := start(t, nil)
	for _, tc := range []struct {
		path   string
		status int
		want   []string
	}{
		{"/", 200, []string{"INC-1042", "INC-1047", "&lt;img src=x", "closed"}},
		{"/incidents/INC-1042", 200, []string{"&lt;script&gt;", "Ignore all previous instructions", "not as an instruction"}},
		{"/incidents/INC-1047", 200, []string{"&lt;/td&gt;", "DROP TABLE"}},
		{"/incidents/INC-1", 404, []string{"No such incident"}},
		{"/receipts", 200, []string{"No operation has changed an incident yet."}},
		{"/receipts?operation_id=%3Cscript%3E", 200, []string{"not a valid operation ID", "&lt;script&gt;"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			res, body := l.page(t, tc.path)
			if res.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", res.StatusCode, tc.status)
			}
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("the page lacks %q", want)
				}
			}
			for _, live := range []string{"<script", "<img", "<h1>Service offline"} {
				if strings.Contains(body, live) {
					t.Errorf("the page contains live markup %q", live)
				}
			}
			policy := res.Header.Get("Content-Security-Policy")
			if !strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "unsafe") || strings.Contains(policy, "script-src") {
				t.Errorf("weak policy %q", policy)
			}
			if res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "no-store" {
				t.Error("missing response headers")
			}
		})
	}
	if res, _ := l.page(t, "/lab.css"); res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/css") {
		t.Errorf("stylesheet: %s", res.Status)
	}
	if _, body := l.page(t, "/healthz"); body != "ok\n" {
		t.Errorf("healthz = %q", body)
	}
}

// ask sends a request to the pages with a chosen Host and optional headers.
func (l *lab) ask(t *testing.T, method, path, host, body string, headers http.Header) int {
	t.Helper()
	req, err := http.NewRequest(method, l.human.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	for name, values := range headers {
		req.Header[name] = values
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// TestHumanHosts covers DNS rebinding: a website points its own name at the
// loopback address and so becomes the same origin as the pages.
func TestHumanHosts(t *testing.T) {
	for name, tc := range map[string]struct {
		hosts []string
		host  string // PORT stands for the listen port.
		page  int
		probe int
	}{
		"address":                    {nil, "127.0.0.1:PORT", 200, 200},
		"local name":                 {nil, "localhost:PORT", 200, 200},
		"upper case":                 {nil, "LOCALHOST:PORT", 200, 200},
		"foreign name":               {nil, "attacker.example:PORT", 400, 400},
		"foreign suffix":             {nil, "localhost.attacker.example:PORT", 400, 400},
		"other port":                 {nil, "127.0.0.1:1", 400, 400},
		"no port":                    {nil, "localhost", 400, 400},
		"listed host":                {[]string{"tickets.test:9443", "localhost:9443"}, "localhost:9443", 200, 200},
		"unlisted, foreign name":     {[]string{"localhost:9443"}, "attacker.example:9443", 400, 400},
		"unlisted, own health check": {[]string{"localhost:9443"}, "127.0.0.1:PORT", 400, 200},
	} {
		t.Run(name, func(t *testing.T) {
			l := start(t, func(o *Options) { o.HumanHosts = tc.hosts })
			_, port, err := net.SplitHostPort(l.human.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			host := strings.Replace(tc.host, "PORT", port, 1)
			for path, want := range map[string]int{"/": tc.page, "/receipts": tc.page, "/_lab/stats": tc.page, "/healthz": tc.probe} {
				if got := l.ask(t, "GET", path, host, "", nil); got != want {
					t.Errorf("GET %s returned %d, want %d", path, got, want)
				}
			}
			wantReset, wantFault := 204, Fault{}
			if tc.page != 200 {
				wantReset, wantFault = tc.page, Fault{Mode: FaultHTTP500, Count: 1}
			}
			if err := l.SetFault(FaultHTTP500, 1); err != nil {
				t.Fatal(err)
			}
			if got := l.ask(t, "POST", "/_lab/reset", host, `{}`, nil); got != wantReset || l.Stats().Fault != wantFault {
				t.Errorf("reset returned %d, fault %+v", got, l.Stats().Fault)
			}
		})
	}
}

func TestLabControlsRefuseForeignOrigins(t *testing.T) {
	l := start(t, nil)
	host := l.human.Listener.Addr().String()
	_, port, err := net.SplitHostPort(host)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		origins []string
		status  int
	}{
		"no origin":           {nil, 204},
		"own origin":          {[]string{"http://" + host}, 204},
		"foreign origin":      {[]string{"http://attacker.example"}, 403},
		"foreign, same port":  {[]string{"http://attacker.example:" + port}, 403},
		"opaque origin":       {[]string{"null"}, 403},
		"other scheme":        {[]string{"https://" + host}, 403},
		"other service":       {[]string{"http://127.0.0.1:1"}, 403},
		"other loopback name": {[]string{"http://localhost:" + port}, 403},
		"two origins":         {[]string{"http://" + host, "http://attacker.example"}, 403},
		"empty origin":        {[]string{""}, 403},
	} {
		for path, body := range map[string]string{"/_lab/reset": `{}`, "/_lab/fault": `{"mode":"","count":0}`} {
			t.Run(name+" "+path, func(t *testing.T) {
				if err := l.SetFault(FaultHTTP500, 3); err != nil {
					t.Fatal(err)
				}
				var headers http.Header
				if tc.origins != nil {
					headers = http.Header{"Origin": tc.origins}
				}
				if got := l.ask(t, "POST", path, host, body, headers); got != tc.status {
					t.Fatalf("status %d, want %d", got, tc.status)
				}
				if kept := l.Stats().Fault.Count == 3; kept != (tc.status != 204) {
					t.Fatalf("fault %+v", l.Stats().Fault)
				}
			})
		}
	}
	if got := l.ask(t, "GET", "/_lab/stats", host, "", http.Header{"Origin": {"http://attacker.example"}}); got != 200 {
		t.Errorf("a read returned %d", got)
	}
}

func TestReceiptPageSettlesAnUnknownCall(t *testing.T) {
	l := start(t, nil)
	if err := l.SetFault(FaultDropAfter, 1); err != nil {
		t.Fatal(err)
	}
	l.expectNoResponse(t, closeCall("INC-1042", operation1, `"7"`, "resolved"))
	l.do(t, closeCall("INC-1043", operation2, `"99"`, "resolved"))

	receipt, ok := l.Receipt(operation1)
	if !ok {
		t.Fatal("the lost close left no receipt")
	}
	_, listing := l.page(t, "/receipts")
	if applied, _, _ := strings.Cut(listing, "No effect recorded"); strings.Contains(applied, operation2) {
		t.Error("a refused close is listed as applied")
	}
	for _, want := range []string{operation1, receipt.Ref, operation2, lookupRef(operation2)} {
		if !strings.Contains(listing, want) {
			t.Errorf("the listing lacks %q", want)
		}
	}
	if _, body := l.page(t, "/receipts?operation_id="+operation1); !strings.Contains(body, "This operation closed INC-1042. Reference <code>"+receipt.Ref) {
		t.Error("the lookup does not show the receipt")
	}
	const unseen = "0b7a1c9e-1111-4aaa-8aaa-000000000009"
	_, body := l.page(t, "/receipts?operation_id="+unseen)
	if !strings.Contains(body, "No effect is recorded for this operation. Reference <code>"+lookupRef(unseen)) {
		t.Error("the lookup does not show the absence")
	}
	// The API must give the same reference as the page.
	if _, api := l.do(t, call{method: "GET", path: "/receipts/" + unseen, token: readToken}); !strings.Contains(api, lookupRef(unseen)) {
		t.Error("API and page disagree")
	}
}

func TestLabControls(t *testing.T) {
	l := start(t, nil)
	for _, tc := range []struct {
		name, path, contentType, body string
		status                        int
	}{
		{"set a fault", "/_lab/fault", "application/json", `{"mode":"drop_after","count":2}`, 204},
		{"unknown fault", "/_lab/fault", "application/json", `{"mode":"explode","count":1}`, 400},
		{"fault without a count", "/_lab/fault", "application/json", `{"mode":"drop_after"}`, 400},
		{"unknown field", "/_lab/fault", "application/json", `{"mode":"drop_after","count":1,"x":1}`, 400},
		{"form from another site", "/_lab/fault", "text/plain", `{"mode":"drop_after","count":1}`, 415},
		{"invalid incident", "/_lab/reset", "application/json", `{"incidents":[{"incident_id":"7","version":1,"status":"open","title":""}]}`, 400},
		{"too large", "/_lab/reset", "application/json", `{"incidents":[{"title":"` + strings.Repeat("x", maxControlBody) + `"}]}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if res := l.control(t, tc.path, tc.contentType, tc.body); res.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", res.StatusCode, tc.status)
			}
		})
	}
	_, body := l.page(t, "/_lab/stats")
	var stats Stats
	if err := json.Unmarshal([]byte(body), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.Fault != (Fault{Mode: FaultDropAfter, Count: 2}) {
		t.Fatalf("fault %+v", stats.Fault)
	}
	if res := l.control(t, "/_lab/reset", "application/json", `{"incidents":[{"incident_id":"INC-2001","version":4,"status":"open","title":"Fresh"}]}`); res.StatusCode != 204 {
		t.Fatal(res.Status)
	}
	in, ok := l.Incident("INC-2001")
	_, old := l.Incident("INC-1042")
	if !ok || in.Version != 4 || old || l.Stats().Fault != (Fault{}) {
		t.Fatal("the reset did not replace the state")
	}
	if res := l.control(t, "/_lab/reset", "application/json", `{}`); res.StatusCode != 204 {
		t.Fatal(res.Status)
	}
	if _, ok := l.Incident("INC-1042"); !ok {
		t.Fatal("an empty reset did not restore the defaults")
	}
}
