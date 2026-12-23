package main

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// These tests use a scripted provider. They check the client's own rules and
// are not evidence of a live model call.

const goodArguments = `{"incident_id":"INC-1042","expected_version":7,"resolution":"resolved"}`

func call(name, arguments string) string {
	quoted, _ := json.Marshal(arguments)
	return fmt.Sprintf(`{"type":"function_call","id":"fc_1","call_id":"call_1","name":%q,"arguments":%s}`, name, quoted)
}

func setup(t *testing.T, firstOutput string, gateway http.HandlerFunc) (*agent, *atomic.Int32, *bytes.Buffer) {
	t.Helper()
	var asked, reached atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input  []map[string]any `json:"input"`
			Choice any              `json:"tool_choice"`
			Store  bool             `json:"store"`
		}
		if err := json.UnmarshalRead(r.Body, &in); err != nil || in.Store || r.Header.Get("Authorization") != "Bearer test-provider-key" {
			t.Error("unexpected provider request")
		}
		if asked.Add(1) == 1 {
			fmt.Fprintf(w, `{"status":"completed","output":[{"type":"reasoning","id":"rs_1"}%s]}`, firstOutput)
			return
		}
		last := in.Input[len(in.Input)-1]
		if in.Choice != "none" || last["type"] != "function_call_output" || last["call_id"] != "call_1" || !strings.Contains(last["output"].(string), "close_forbidden") {
			t.Errorf("the denial was not returned to the model: %v %v", in.Choice, last)
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"It was refused."}]}]}`)
	}))
	t.Cleanup(provider.Close)
	aegis := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		if r.Header.Get("Authorization") != "Bearer test-agent-token" {
			t.Error("wrong agent credential")
		}
		gateway(w, r)
	}))
	t.Cleanup(aegis.Close)
	out := &bytes.Buffer{}
	return &agent{provider: provider.URL, key: "test-provider-key", model: "test", gateway: aegis.URL, token: "test-agent-token", client: newClient(), out: out}, &reached, out
}

func deny(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprint(w, `{"call_id":"c1","decision":"deny","state":"denied","reason":"close_forbidden","policy_revision":"p1"}`)
}

func TestDeniedCallIsReturnedToTheModel(t *testing.T) {
	a, reached, out := setup(t, ","+call(functionName, goodArguments), deny)
	if err := a.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if reached.Load() != 1 || a.calls != 1 || a.connectionFailures != 0 {
		t.Fatalf("want one call, got %d", reached.Load())
	}
	if !strings.Contains(out.String(), "reason=close_forbidden") || strings.Contains(out.String(), "test-agent-token") || strings.Contains(out.String(), "test-provider-key") {
		t.Fatalf("output: %s", out)
	}
}

func TestStopsOnUnusableModelOutput(t *testing.T) {
	good := call(functionName, goodArguments)
	for name, output := range map[string]string{
		"no call":             "",
		"two calls":           "," + good + "," + good,
		"another function":    "," + call("incident_delete", goodArguments),
		"broken JSON":         "," + call(functionName, `{`),
		"extra argument":      "," + call(functionName, `{"incident_id":"INC-1042","expected_version":7,"resolution":"resolved","url":"x"}`),
		"missing argument":    "," + call(functionName, `{"incident_id":"INC-1042","expected_version":7}`),
		"wrong incident":      "," + call(functionName, `{"incident_id":"all","expected_version":7,"resolution":"resolved"}`),
		"wrong type":          "," + call(functionName, `{"incident_id":"INC-1042","expected_version":"7","resolution":"resolved"}`),
		"unknown disposition": "," + call(functionName, `{"incident_id":"INC-1042","expected_version":7,"resolution":"deleted"}`),
	} {
		t.Run(name, func(t *testing.T) {
			a, reached, _ := setup(t, output, deny)
			if err := a.run(context.Background()); err == nil {
				t.Fatal("accepted")
			}
			if reached.Load() != 0 {
				t.Fatal("an unusable model output reached aegis")
			}
		})
	}
}

func TestLostAnswerUsesTheSameKeyOnce(t *testing.T) {
	var mu sync.Mutex
	keys := map[string]bool{}
	a, reached, _ := setup(t, ","+call(functionName, goodArguments), func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys[r.Header.Get("Idempotency-Key")] = true
		mu.Unlock()
		panic(http.ErrAbortHandler)
	})
	if err := a.run(context.Background()); err == nil || a.connectionFailures != 2 || a.calls != 1 {
		t.Fatalf("err %v, failures %d, calls %d", err, a.connectionFailures, a.calls)
	}
	mu.Lock()
	defer mu.Unlock()
	if reached.Load() != 2 || len(keys) != 1 {
		t.Fatalf("reached %d times with %d keys", reached.Load(), len(keys))
	}
}

func TestRefusesToStart(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	if err := run(context.Background(), []string{"--model", "m", "--token-file", "x"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("started without a provider key: %v", err)
	}
	for _, bad := range []string{"http://aegis.example", "ftp://127.0.0.1", "http://user:pass@127.0.0.1", "http://127.0.0.1.example"} {
		if checkGateway(bad) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
