package tickets

import (
	"encoding/json/v2"
	"io"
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
