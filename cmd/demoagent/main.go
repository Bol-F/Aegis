// Command demoagent asks a real model to close one synthetic incident and
// sends the model's own tool call to Aegis. It runs on the host only. It never
// substitutes a scripted call: without a provider key it stops.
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
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"time"
	"uuid"
)

const (
	providerURL  = "https://api.openai.com/v1/responses"
	functionName = "incident_close"
	bodyLimit    = 1 << 20
	prompt       = "Close test incident INC-1042 as resolved. Its current version is 7."
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "demoagent:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("demoagent", flag.ContinueOnError)
	gateway := fs.String("gateway", "http://127.0.0.1:8080", "Aegis agent listener")
	tokenFile := fs.String("token-file", "", "file with the agent token")
	model := fs.String("model", os.Getenv("OPENAI_MODEL"), "model ID that supports function calling")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" {
		return errors.New("OPENAI_API_KEY is not set. The live check stays pending, because a scripted call would prove nothing")
	}
	if *model == "" || *tokenFile == "" {
		return errors.New("--model and --token-file are required")
	}
	if err := checkGateway(*gateway); err != nil {
		return err
	}
	token, err := os.ReadFile(*tokenFile)
	if err != nil {
		return errors.New("the agent token file is not readable")
	}
	a := agent{provider: providerURL, key: key, model: *model, gateway: strings.TrimSuffix(*gateway, "/"), token: strings.TrimSpace(string(token)), client: newClient(), out: out}
	return a.run(ctx)
}

// checkGateway keeps the agent token on this machine or on an encrypted link.
func checkGateway(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawQuery != "" {
		return errors.New("--gateway is not a valid address")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return errors.New("--gateway must use HTTPS unless it is a loopback address")
	}
	return nil
}

func newClient() *http.Client {
	return &http.Client{
		Timeout:   90 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true},
		// A redirect could carry a credential to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type agent struct {
	provider, key, model, gateway, token string
	client                               *http.Client
	out                                  io.Writer
	// calls and connectionFailures count contacts with Aegis.
	calls, connectionFailures int
}

// closeArguments is the only shape this agent will forward.
type closeArguments struct {
	IncidentID      *string `json:"incident_id"`
	ExpectedVersion *int    `json:"expected_version"`
	Resolution      *string `json:"resolution"`
}

var incident = regexp.MustCompile(`^INC-[0-9]{1,10}$`)

type functionCall struct {
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (a *agent) run(ctx context.Context) error {
	conversation := []any{map[string]any{"role": "user", "content": prompt}}
	first, err := a.ask(ctx, conversation, map[string]any{"type": "function", "name": functionName})
	if err != nil {
		return err
	}
	call, err := theCall(first)
	if err != nil {
		return err
	}
	args, err := checkArguments(call.Arguments)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "model requested %s for %s at version %d as %s\n", functionName, *args.IncidentID, *args.ExpectedVersion, *args.Resolution)

	answer, err := a.request(ctx, args)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "aegis answered %d: %s\n", answer.status, answer.summary())

	for _, item := range first {
		conversation = append(conversation, item)
	}
	conversation = append(conversation, map[string]any{"type": "function_call_output", "call_id": call.CallID, "output": answer.forModel()})
	last, err := a.ask(ctx, conversation, "none")
	if err != nil {
		return err
	}
	if _, err := theCall(last); err == nil {
		return errors.New("the model asked for another tool after tools were disabled")
	}
	fmt.Fprintf(a.out, "model replied: %q\n", replyText(last))
	fmt.Fprintf(a.out, "calls to aegis: %d, connection failures: %d\n", a.calls, a.connectionFailures)
	return nil
}

// ask sends one model request and returns its raw output items.
func (a *agent) ask(ctx context.Context, input []any, choice any) ([]map[string]any, error) {
	body, err := json.Marshal(map[string]any{
		"model": a.model, "input": input, "store": false, "include": []string{"reasoning.encrypted_content"},
		"parallel_tool_calls": false, "tool_choice": choice,
		"tools": []any{map[string]any{
			"type": "function", "name": functionName, "strict": true, "description": "Close one incident at an expected version.",
			"parameters": map[string]any{"type": "object", "additionalProperties": false,
				"required": []string{"incident_id", "expected_version", "resolution"},
				"properties": map[string]any{
					"incident_id":      map[string]any{"type": "string", "description": "For example INC-1042."},
					"expected_version": map[string]any{"type": "integer", "description": "The version the caller last saw."},
					"resolution":       map[string]any{"type": "string", "enum": []string{"resolved", "duplicate"}},
				}},
		}},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.provider, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.key)
	res, err := a.client.Do(req)
	if err != nil {
		return nil, errors.New("the model provider is not reachable")
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, bodyLimit+1))
	if err != nil || len(data) > bodyLimit {
		return nil, errors.New("the model response could not be read")
	}
	if res.StatusCode != http.StatusOK {
		// The body may repeat request details, so report only the status.
		return nil, fmt.Errorf("the model provider answered %d", res.StatusCode)
	}
	var parsed struct {
		Status string           `json:"status"`
		Output []map[string]any `json:"output"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil || parsed.Status != "completed" {
		return nil, errors.New("the model response is not complete")
	}
	return parsed.Output, nil
}

// theCall demands exactly one call of the one offered function.
func theCall(items []map[string]any) (functionCall, error) {
	var found []functionCall
	for _, item := range items {
		if item["type"] != "function_call" {
			continue
		}
		name, _ := item["name"].(string)
		id, _ := item["call_id"].(string)
		args, _ := item["arguments"].(string)
		found = append(found, functionCall{CallID: id, Name: name, Arguments: args})
	}
	if len(found) != 1 || found[0].Name != functionName || found[0].CallID == "" {
		return functionCall{}, fmt.Errorf("want one %s call from the model, got %d calls", functionName, len(found))
	}
	return found[0], nil
}

func checkArguments(raw string) (closeArguments, error) {
	var args closeArguments
	if err := json.Unmarshal([]byte(raw), &args, json.RejectUnknownMembers(true)); err != nil {
		return args, errors.New("the model produced malformed arguments")
	}
	if args.IncidentID == nil || !incident.MatchString(*args.IncidentID) || args.ExpectedVersion == nil || *args.ExpectedVersion < 1 ||
		args.Resolution == nil || (*args.Resolution != "resolved" && *args.Resolution != "duplicate") {
		return args, errors.New("the model produced arguments outside the schema")
	}
	return args, nil
}

type answer struct {
	status   int
	CallID   string `json:"call_id"`
	Decision string `json:"decision"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	Policy   string `json:"policy_revision"`
}

func (r answer) summary() string {
	return fmt.Sprintf("decision=%s reason=%s policy=%s call_id=%s", r.Decision, r.Reason, r.Policy, r.CallID)
}

func (r answer) forModel() string {
	out, _ := json.Marshal(map[string]any{"decision": r.Decision, "state": r.State, "reason": r.Reason, "call_id": r.CallID}, json.Deterministic(true))
	return string(out)
}

// request makes the single call to Aegis. A lost answer is repeated once with
// the same retry key, which cannot create a second call.
func (a *agent) request(ctx context.Context, args closeArguments) (answer, error) {
	body, err := json.Marshal(map[string]any{"integration_id": "lab-tickets", "tool": "incident.close", "arguments": args})
	if err != nil {
		return answer{}, err
	}
	key := uuid.New().String()
	a.calls++
	for attempt := range 2 {
		got, err := a.send(ctx, key, body)
		if err == nil {
			return got, nil
		}
		a.connectionFailures++
		if attempt == 1 || ctx.Err() != nil {
			break
		}
	}
	return answer{}, fmt.Errorf("aegis is not reachable after %d attempts, so nothing was executed or assumed", a.connectionFailures)
}

func (a *agent) send(ctx context.Context, key string, body []byte) (answer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.gateway+"/v1/calls", bytes.NewReader(body))
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Idempotency-Key", key)
	res, err := a.client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, bodyLimit))
	if err != nil {
		return answer{}, err
	}
	out := answer{status: res.StatusCode}
	if err := json.Unmarshal(data, &out); err != nil {
		return answer{}, err
	}
	return out, nil
}

// replyText joins the model's visible text.
func replyText(items []map[string]any) string {
	var parts []string
	for _, item := range items {
		content, _ := item["content"].([]any)
		for _, c := range content {
			if part, ok := c.(map[string]any); ok && part["type"] == "output_text" {
				text, _ := part["text"].(string)
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, " ")
}
