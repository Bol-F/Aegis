package main

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth/extauth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/Bol-F/Aegis/tests/fixtures/issuer"
	"github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

const (
	mcpURL     = "http://" + agentHost + "/mcp"
	mcpVersion = "2026-07-28"
	pageOrigin = "https://console.example"
)

// protocol is a lab whose agent also has an OAuth client.
type protocol struct {
	*connected
	otto *browser
}

func newProtocol(t *testing.T, change ...func(*Config)) *protocol {
	t.Helper()
	c := newConnected(t, append([]func(*Config){func(c *Config) {
		c.MCP = &MCPConfig{Resource: mcpURL, Integration: "lab-tickets", Issuer: c.OIDC.Issuer, Algorithms: []string{"ES256"}, Origins: []string{pageOrigin}}
		if err := c.validate(); err != nil {
			t.Fatal(err)
		}
	}}, change...)...)
	p := &protocol{connected: c, otto: c.as("lab-operator")}
	p.bind("triage-bot", "active")
	p.settle()
	if r := p.grant(p.otto, denyClose, allowRead); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	return p
}

func (p *protocol) bind(agent, status string) []string {
	p.t.Helper()
	return p.apply(fmt.Sprintf(`{"people":[],"integrations":[],"workloads":[{"issuer":%q,"client_id":%q,"agent":%q,"status":%q}]}`, p.config.MCP.Issuer, issuer.ReaderClientID, agent, status))
}

// settle lets the seconds pass in which a new token is still refused after a
// change.
func (p *protocol) settle() {
	p.t.Helper()
	p.rewrite(`UPDATE aegis.workload_bindings SET not_before = not_before - interval '10 seconds' WHERE $1`, true)
}

func (p *protocol) token(o ...issuer.MintOptions) string {
	p.t.Helper()
	options := issuer.MintOptions{}
	if len(o) > 0 {
		options = o[0]
	}
	token, err := p.issuer.MintAccessToken(issuer.ReaderClientID, mcpURL, options)
	if err != nil {
		p.t.Fatal(err)
	}
	return token
}

// post sends one message. The headers follow from the body unless a change
// replaces them.
func (p *protocol) post(token, method, body string, change ...func(*http.Request)) reply {
	p.t.Helper()
	r := httptest.NewRequest(http.MethodPost, mcpURL, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Protocol-Version", mcpVersion)
	r.Header.Set("Mcp-Method", method)
	if method == "tools/call" {
		r.Header.Set("Mcp-Name", "incident.get")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for _, f := range change {
		f(r)
	}
	rec := httptest.NewRecorder()
	p.app.agent.ServeHTTP(rec, r)
	return read(rec)
}

const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"probe","version":"1"}}`

func rpc(method, params string) string {
	if params != "" {
		params = "," + params
	}
	return `{"jsonrpc":"2.0","id":7,"method":"` + method + `","params":{` + meta + params + `}}`
}

const readParams = `"name":"incident.get","arguments":{"incident_id":"INC-1042"}`

func (p *protocol) read(token string) reply {
	return p.post(token, "tools/call", rpc("tools/call", readParams))
}

func at(r reply, path ...string) any {
	var v any = r.json
	for _, name := range path {
		m, _ := v.(map[string]any)
		v = m[name]
	}
	return v
}

// refusedTool returns the reason of a tool error.
func refusedTool(t *testing.T, r reply) string {
	t.Helper()
	content, _ := at(r, "result", "content").([]any)
	if r.status != 200 || at(r, "result", "isError") != true || len(content) != 1 || at(r, "result", "structuredContent") != nil {
		t.Errorf("not a tool error: %d %s", r.status, r.body)
		return ""
	}
	reason, _, _ := strings.Cut(content[0].(map[string]any)["text"].(string), ":")
	return reason
}

// The cases M01 to M56 and A01 to A08 of the wire profile.
func TestProtocolConformance(t *testing.T) {
	p := newProtocol(t)
	token := p.token()
	remove := func(name string) func(*http.Request) { return func(r *http.Request) { r.Header.Del(name) } }
	add := func(name, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Add(name, value) }
	}
	method := func(name string) func(*http.Request) { return func(r *http.Request) { r.Method = name } }
	list, discover := rpc("tools/list", ""), rpc("server/discover", "")
	call := rpc("tools/call", readParams)
	other := func(s, from, to string) string {
		if !strings.Contains(s, from) {
			t.Fatalf("%s is not part of %s", from, s)
		}
		return strings.ReplaceAll(s, from, to)
	}
	const (
		noVersion  = "MCP-Protocol-Version header is required. Supported versions: 2026-07-28"
		noMethod   = "Mcp-Method header is missing or does not match the body"
		noName     = "Mcp-Name header is missing or does not match the body"
		noProtocol = "Missing or invalid _meta field io.modelcontextprotocol/protocolVersion"
	)
	cases := []struct {
		id, method, body string
		change           []func(*http.Request)
		status, code     int
		want             string
	}{
		{"M01", "server/discover", discover, nil, 200, 0, `"supportedVersions":["2026-07-28"]`},
		{"M02", "tools/list", list, nil, 200, 0, `"name":"incident.get"`},
		{"M03", "tools/call", call, nil, 200, 0, `"structuredContent":{`},
		{"M04", "server/discover", other(discover, `"id":7`, `"id":"abc-1"`), nil, 200, 0, `"id":"abc-1"`},
		{"M05", "server/discover", other(discover, `,"io.modelcontextprotocol/clientInfo":{"name":"probe","version":"1"}`, ``), nil, 200, 0, `"resultType":"complete"`},
		{"M06", "server/discover", other(discover, `"_meta":{`, `"_meta":{"traceparent":"00-0-0-00","x/y":null,`), nil, 200, 0, `"resultType":"complete"`},
		{"M07", "tools/call", call, []func(*http.Request){header("Mcp-Name", "=?base64?aW5jaWRlbnQuZ2V0?=")}, 200, 0, `"isError":false`},
		{"M08", "tools/list", list, []func(*http.Request){remove("Mcp-Protocol-Version")}, 400, -32020, noVersion},
		{"M09", "tools/list", other(list, mcpVersion, "1900-01-01"), nil, 400, -32020, "MCP-Protocol-Version header does not match _meta"},
		{"M10", "tools/list", other(list, mcpVersion, "1900-01-01"), []func(*http.Request){header("Mcp-Protocol-Version", "1900-01-01")}, 400, -32022, `"data":{"requested":"1900-01-01","supported":["2026-07-28"]}`},
		{"M11", "tools/list", other(list, mcpVersion, "2025-11-25"), []func(*http.Request){header("Mcp-Protocol-Version", "2025-11-25")}, 400, -32022, "Unsupported protocol version"},
		{"M12", "tools/list", `{"jsonrpc":"2.0","id":7,"method":"tools/list","params":{}}`, nil, 400, -32602, noProtocol},
		{"M13", "tools/list", `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`, nil, 400, -32602, noProtocol},
		{"M14", "tools/list", other(list, `"io.modelcontextprotocol/protocolVersion":"2026-07-28",`, ``), nil, 400, -32602, noProtocol},
		{"M15", "tools/list", other(list, `"io.modelcontextprotocol/clientCapabilities":{},`, ``), nil, 400, -32602, "Missing or invalid _meta field io.modelcontextprotocol/clientCapabilities"},
		{"M16", "tools/list", list, []func(*http.Request){remove("Mcp-Method")}, 400, -32020, noMethod},
		{"M17", "server/discover", list, nil, 400, -32020, noMethod},
		{"M18", "TOOLS/LIST", list, nil, 400, -32020, noMethod},
		{"M19", "tools/list", list, []func(*http.Request){add("Mcp-Method", "tools/list")}, 400, -32020, noMethod},
		{"M20", "tools/call", call, []func(*http.Request){remove("Mcp-Name")}, 400, -32020, noName},
		{"M21", "tools/call", call, []func(*http.Request){header("Mcp-Name", "incident.close")}, 400, -32020, noName},
		{"M22", "tools/call", call, []func(*http.Request){header("Mcp-Name", "=?base64?***?=")}, 400, -32020, noName},
		{"M23", "unknown/method", rpc("unknown/method", ""), nil, 404, -32601, "Method not found"},
		{"M24", "prompts/list", rpc("prompts/list", ""), nil, 404, -32601, "Method not found"},
		{"M25", "subscriptions/listen", rpc("subscriptions/listen", ""), nil, 404, -32601, "Method not found"},
		{"M26", "initialize", rpc("initialize", ""), nil, 404, -32601, "Method not found"},
		{"M27", "initialize", `{"jsonrpc":"2.0","id":7,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, []func(*http.Request){remove("Mcp-Protocol-Version"), remove("Mcp-Method")}, 400, -32020, noVersion},
		{"M28", "tools/list", `{"jsonrpc":"2.0","id":28,`, nil, 400, -32700, "Parse error"},
		{"M29", "tools/list", "[" + list + "]", nil, 400, -32600, "The body must be one JSON-RPC message"},
		{"M30", "tools/list", other(list, `"id":7`, `"id":null`), nil, 400, -32600, "id must be a string or an integer"},
		{"M31", "tools/list", other(list, `"id":7`, `"id":1.5`), nil, 400, -32600, "id must be a string or an integer"},
		{"M32", "tools/list", other(list, `"jsonrpc":"2.0"`, `"jsonrpc":"1.0"`), nil, 400, -32600, "Invalid request"},
		{"M33", "tools/list", `{"jsonrpc":"2.0","id":7,"result":{}}`, nil, 400, -32600, "Invalid request"},
		{"M34", "notifications/cancelled", `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`, nil, 202, 0, ""},
		{"M35", "tools/call", other(call, `"id":7,`, ``), nil, 400, -32600, "A request needs an id"},
		{"M36", "tools/call", other(call, "incident.get", "nope"), []func(*http.Request){header("Mcp-Name", "nope")}, 400, -32602, "Unknown tool"},
		{"M37", "tools/call", other(call, "incident.get", "incident.close"), []func(*http.Request){header("Mcp-Name", "incident.close")}, 400, -32602, "Unknown tool"},
		{"M38", "tools/call", other(call, `{"incident_id":"INC-1042"}`, `[]`), nil, 400, -32602, "Invalid params for tools/call: arguments must be an object"},
		{"M39", "tools/call", other(call, `{"incident_id":"INC-1042"}`, `{}`), nil, 200, 0, "invalid_arguments"},
		{"M40", "tools/call", other(call, `"INC-1042"`, `"INC-1042","url":"https://evil.example"`), nil, 200, 0, "invalid_arguments"},
		{"M41", "tools/list", rpc("tools/list", `"cursor":"zzz"`), nil, 400, -32602, "Invalid cursor"},
		{"M42", "tools/list", "", []func(*http.Request){method("GET")}, 405, 0, ""},
		{"M43", "tools/list", "", []func(*http.Request){method("DELETE"), header("Mcp-Session-Id", "x")}, 405, 0, ""},
		{"M44", "tools/list", list, []func(*http.Request){header("Mcp-Session-Id", "abc"), header("Last-Event-ID", "9")}, 200, 0, `"tools":[`},
		{"M45", "tools/list", list, []func(*http.Request){header("Accept", "application/json")}, 406, -32600, "Accept must list application/json and text/event-stream"},
		{"M46", "tools/list", list, []func(*http.Request){header("Content-Type", "text/plain")}, 415, -32600, "Content-Type must be application/json"},
		{"M47", "tools/list", list, []func(*http.Request){header("Origin", "https://evil.example")}, 403, -32600, "Origin is not allowed"},
		{"M48", "tools/list", list, []func(*http.Request){header("Origin", "null")}, 403, -32600, "Origin is not allowed"},
		{"M49", "tools/list", list, []func(*http.Request){func(r *http.Request) { r.Host = "evil.example" }}, 400, 0, "invalid_host"},
		{"M50", "tools/list", list + strings.Repeat(" ", 16<<10), nil, 413, -32600, "Request body is too large"},
		{"M51", "tools/call", other(call, `"name":"incident.get"`, `"name":"incident.get","name":"incident.get"`), nil, 400, -32600, "Duplicate object key"},
		{"M52", "tools/call", rpc("tools/call", readParams+`,"requestState":"x"`), nil, 400, -32602, "Unknown params member"},
		{"M53", "tools/call", call, []func(*http.Request){header("Mcp-Name", "  incident.get\t")}, 200, 0, `"isError":false`},
		{"M55", "tools/list", list, []func(*http.Request){header("Origin", pageOrigin)}, 200, 0, `"tools":[`},
		{"M56", "ping", rpc("ping", ""), nil, 404, -32601, "Method not found"},
		// Beyond the profile's list.
		{"X01", "tools/list", list + " {}", nil, 400, -32700, "Parse error"},
		{"X02", "tools/list", list, []func(*http.Request){header("Accept", "text/event-stream;q=0, application/json")}, 406, -32600, ""},
		{"X03", "tools/list", list, []func(*http.Request){header("Accept", "*/*")}, 200, 0, ""},
		{"X04", "tools/list", list, []func(*http.Request){add("Mcp-Protocol-Version", mcpVersion)}, 400, -32020, noVersion},
		{"X05", "tools/list", rpc("tools/list", `"cursor":null`), nil, 400, -32602, "Invalid cursor"},
		{"X06", "tools/list", other(list, `"id":7`, `"id":7,"extra":1`), nil, 400, -32600, "Invalid request"},
		{"X07", "tools/list", other(list, `{"name":"probe","version":"1"}`, `"probe"`), nil, 400, -32602, "clientInfo"},
		{"X08", "tools/list", rpc("tools/list", `"x":`+strings.Repeat("[", 40)+strings.Repeat("]", 40)), nil, 400, -32600, "Invalid request"},
		{"X09", "tools/call", other(call, `,"arguments":{"incident_id":"INC-1042"}`, ``), nil, 200, 0, "invalid_arguments"},
		{"X10", "tools/list", list, []func(*http.Request){add("Origin", pageOrigin), add("Origin", "https://evil.example")}, 403, -32600, "Origin is not allowed"},
	}
	before := p.tickets.Stats().Requests
	reads := 0
	for _, x := range cases {
		r := p.post(token, x.method, x.body, x.change...)
		code, _ := at(r, "error", "code").(float64)
		if r.status != x.status || int(code) != x.code || !strings.Contains(r.body, x.want) || (x.want == "" && x.status != 200 && x.code == 0 && r.body != "") {
			t.Errorf("%s: %d %v %s", x.id, r.status, r.header, r.body)
		}
		if r.status == 405 && r.header.Get("Allow") != "POST" {
			t.Errorf("%s: no Allow header", x.id)
		}
		if r.header.Get("Mcp-Session-Id") != "" || r.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: headers %v", x.id, r.header)
		}
		if strings.Contains(r.body, `"isError":false`) {
			reads++
		}
		if x.status == 400 && x.code != 0 && x.code != -32700 && !strings.Contains(r.body, `"id":7`) && !slices.Contains([]string{"M29", "M30", "M31", "M35", "M51", "X08"}, x.id) {
			t.Errorf("%s: the ID is missing in %s", x.id, r.body)
		}
		if strings.Contains(r.body, `"id":null`) {
			t.Errorf("%s: a null ID in %s", x.id, r.body)
		}
	}
	if got := p.tickets.Stats().Requests - before; got != reads || reads != 3 {
		t.Errorf("the target saw %d requests for %d successful reads", got, reads)
	}
}

func TestProtocolAuthentication(t *testing.T) {
	p := newProtocol(t)
	const challenge = `Bearer resource_metadata="http://127.0.0.1:8080/.well-known/oauth-protected-resource/mcp", scope="tools:read"`
	list := rpc("tools/list", "")
	unscoped := p.token(issuer.MintOptions{Claims: map[string]any{"scope": "openid"}})
	stranger, err := p.issuer.MintAccessToken(issuer.StrangerClientID, mcpURL, issuer.MintOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for name, x := range map[string]struct {
		token  string
		body   string
		change func(*http.Request)
		status int
		code   string
	}{
		"A01 no token":           {"", list, nil, 401, ""},
		"A02 unknown token":      {"nonsense", list, nil, 401, "invalid_token"},
		"A03 no scope":           {unscoped, list, nil, 403, "insufficient_scope"},
		"A04 token in the query": {"", list, func(r *http.Request) { r.URL.RawQuery = "access_token=" + p.token() }, 401, ""},
		"A06 two headers":        {p.token(), list, func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+p.token()) }, 401, "invalid_token"},
		"A07 basic":              {"", list, header("Authorization", "Basic abc"), 401, ""},
		"A08 body is not read":   {"", "{", nil, 401, ""},
		"J09 local key":          {p.secret(fileAgentToken), list, nil, 401, "invalid_token"},
		"J08 unbound client":     {stranger, list, nil, 401, "invalid_token"},
	} {
		var change []func(*http.Request)
		if x.change != nil {
			change = append(change, x.change)
		}
		want := challenge
		if x.code != "" {
			want += `, error="` + x.code + `"`
		}
		if r := p.post(x.token, "tools/list", x.body, change...); r.status != x.status || r.header.Get("WWW-Authenticate") != want || r.body != "" {
			t.Errorf("%s: %d %q %s", name, r.status, r.header.Get("WWW-Authenticate"), r.body)
		}
	}
	// The access token is no use on the REST interface.
	want(t, p.call(getBody, header("Authorization", "Bearer "+p.token())), 401, "unauthenticated")

	get := func(method, path string) reply {
		r := httptest.NewRequest(method, "http://"+agentHost+path, nil)
		rec := httptest.NewRecorder()
		p.app.agent.ServeHTTP(rec, r)
		return read(rec)
	}
	m := get("GET", "/.well-known/oauth-protected-resource/mcp")
	if m.status != 200 || m.json["resource"] != mcpURL || fmt.Sprint(m.json["authorization_servers"]) != "["+p.config.MCP.Issuer+"]" ||
		fmt.Sprint(m.json["scopes_supported"]) != "[tools:read]" || fmt.Sprint(m.json["bearer_methods_supported"]) != "[header]" || m.header.Get("Cache-Control") != "public, max-age=300" {
		t.Errorf("metadata: %d %v %s", m.status, m.header, m.body)
	}
	if r := get("HEAD", "/.well-known/oauth-protected-resource/mcp"); r.status != 200 {
		t.Errorf("HEAD: %d", r.status)
	}
	if r := get("GET", "/.well-known/oauth-protected-resource"); r.status != 404 {
		t.Errorf("root metadata: %d", r.status)
	}
	if strings.Contains(p.logs.String(), p.token()[:40]) {
		t.Error("a token was logged")
	}
}

// P4: the same decisions and evidence as over REST.
func TestProtocolDecisions(t *testing.T) {
	p := newProtocol(t)
	r := p.read(p.token())
	content, _ := at(r, "result", "content").([]any)
	if r.status != 200 || at(r, "result", "structuredContent", "status") != "open" || len(content) != 1 ||
		content[0].(map[string]any)["text"] != `{"incident_id":"INC-1042","status":"open","version":7}` || strings.Contains(r.body, "Ignore all") {
		t.Fatalf("read: %d %s", r.status, r.body)
	}
	if n := p.count(`SELECT count(*) FROM aegis.calls c JOIN aegis.workload_bindings b ON b.id = c.workload_id WHERE c.credential_id IS NULL AND c.state = 'succeeded'`); n != 1 {
		t.Errorf("%d calls name the binding", n)
	}
	var call, binding string
	if err := p.db.Admin(t).QueryRow(t.Context(), `SELECT id::text, workload_id::text FROM aegis.calls WHERE credential_id IS NULL AND state = 'succeeded'`).Scan(&call, &binding); err != nil {
		t.Fatal(err)
	}
	if r := p.otto.do("GET", "/api/v1/calls/"+call, ""); r.json["credential_id"] != binding {
		t.Errorf("the call names %v, not its client %s", r.json["credential_id"], binding)
	}
	if n := p.count(`SELECT count(*) FROM aegis.events e JOIN aegis.workload_bindings b ON e.payload ->> 'credential_id' = b.id::text WHERE e.kind IN ('call.permitted', 'call.succeeded')`); n != 2 {
		t.Errorf("%d events name the binding", n)
	}
	if stats := p.tickets.Stats(); stats.Credentials["read"] != 1 || stats.Credentials["write"] != 0 {
		t.Errorf("the target saw %+v", stats)
	}

	// J14: the target's own text never reaches the client.
	if err := p.tickets.SetFault(tickets.FaultMalformed, 1); err != nil {
		t.Fatal(err)
	}
	if got := refusedTool(t, p.read(p.token())); got != "target_response_invalid" {
		t.Errorf("malformed answer: %s", got)
	}
	reads := p.tickets.Stats().Requests

	// J12: a client that kept an old list is denied once, with one record.
	if r := p.grant(p.otto, denyClose); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	denied := p.kinds("call.denied")
	if got := refusedTool(t, p.read(p.token())); got != "no_grant" {
		t.Errorf("without a grant: %s", got)
	}
	if n := p.kinds("call.denied") - denied; n != 1 {
		t.Errorf("%d denials recorded", n)
	}
	if r := p.post(p.token(), "tools/list", rpc("tools/list", "")); r.status != 200 || fmt.Sprint(at(r, "result", "tools")) != "[]" {
		t.Errorf("list without a grant: %d %s", r.status, r.body)
	}

	// No way back exists for a review, so none may start.
	if r := p.grant(p.otto, denyClose, "triage-bot incident.get require_approval"); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	if got := refusedTool(t, p.read(p.token())); got != "review_unsupported" {
		t.Errorf("reviewed read: %s", got)
	}
	if n := p.count(`SELECT count(*) FROM aegis.approvals`); n != 0 {
		t.Errorf("%d reviews were opened", n)
	}
	if r := p.post(p.token(), "tools/list", rpc("tools/list", "")); fmt.Sprint(at(r, "result", "tools")) != "[]" {
		t.Errorf("list with a reviewed read: %s", r.body)
	}
	if p.tickets.Stats().Requests != reads {
		t.Error("a refused read reached the target")
	}
	p.checkLedger()
}

// J13: without evidence there is no read.
func TestProtocolOutage(t *testing.T) {
	p := newProtocol(t)
	token := p.token()
	if r := p.read(token); r.status != 200 {
		t.Fatalf("read: %d %s", r.status, r.body)
	}
	p.exec(`REVOKE EXECUTE ON FUNCTION aegis.append_event(text, bytea) FROM aegis_enforce`)
	if r := p.read(token); r.status != 503 || at(r, "error", "code") != float64(-32603) || at(r, "id") != float64(7) {
		t.Errorf("no ledger: %d %s", r.status, r.body)
	}
	p.exec(`GRANT EXECUTE ON FUNCTION aegis.append_event(text, bytea) TO aegis_enforce`)
	p.exec(`REVOKE SELECT ON aegis.workload_bindings FROM aegis_enforce`)
	if r := p.read(token); r.status != 503 || r.header.Get("WWW-Authenticate") != "" {
		t.Errorf("no bindings: %d %v %s", r.status, r.header, r.body)
	}
	p.exec(`GRANT SELECT ON aegis.workload_bindings TO aegis_enforce`)
	if p.tickets.Stats().Requests != 1 {
		t.Error("a read happened without evidence")
	}
	if r := p.read(token); r.status != 200 || at(r, "result", "isError") != false {
		t.Errorf("after the outage: %d %s", r.status, r.body)
	}
}

func TestProtocolIssuerDown(t *testing.T) {
	p := newProtocol(t)
	if err := p.issuer.SetFailure(issuer.EndpointJWKS, 503, -1); err != nil {
		t.Fatal(err)
	}
	if r := p.read(p.token()); r.status != 503 || at(r, "error", "code") != float64(-32603) || r.header.Get("WWW-Authenticate") != "" {
		t.Errorf("no keys: %d %v %s", r.status, r.header, r.body)
	}
	// The local agent does not depend on the issuer.
	if r := p.call(getBody); r.status != 200 {
		t.Errorf("REST during the outage: %d %s", r.status, r.body)
	}
	if p.tickets.Stats().Requests != 1 {
		t.Error("an unverified token reached the target")
	}
}

// P4: every way to end a client's access takes effect at once.
func TestProtocolRevocation(t *testing.T) {
	p := newProtocol(t)
	path := "/api/v1/agents/" + p.agentID("triage-bot")
	etag := func() func(*http.Request) {
		return header("If-Match", `"`+p.otto.do("GET", path, "").json["etag"].(string)+`"`)
	}
	refused := func(what, token string) {
		t.Helper()
		if r := p.read(token); r.status != 401 || !strings.HasSuffix(r.header.Get("WWW-Authenticate"), `error="invalid_token"`) {
			t.Errorf("%s: %d %s", what, r.status, r.body)
		}
	}
	accepted := func(what string) string {
		t.Helper()
		p.settle()
		token := p.token()
		if r := p.read(token); r.status != 200 || at(r, "result", "isError") != false {
			t.Errorf("%s: %d %s", what, r.status, r.body)
		}
		return token
	}
	token := accepted("first")

	if r := p.otto.do("POST", path+"/rotate", `{}`, etag()); r.status/100 != 2 {
		t.Fatalf("rotate: %d %s", r.status, r.body)
	}
	refused("a token from before the rotation", token)
	refused("a token from the seconds around the rotation", p.token())
	token = accepted("after the rotation")

	// The issuer's clock may run ahead. Its tokens still end with a rotation.
	ahead := time.Now().Add(4 * time.Second).Unix()
	fast := p.token(issuer.MintOptions{Claims: map[string]any{"iat": ahead, "nbf": nil, "exp": ahead + 600}})
	if r := p.read(fast); r.status != 200 {
		t.Fatalf("a token from a fast clock: %d %s", r.status, r.body)
	}
	if r := p.otto.do("POST", path+"/rotate", `{}`, etag()); r.status/100 != 2 {
		t.Fatalf("rotate: %d %s", r.status, r.body)
	}
	refused("a token from a fast clock after the rotation", fast)
	token = accepted("after the second rotation")

	if r := p.otto.do("PATCH", path, `{"status":"disabled"}`, etag()); r.status != 200 {
		t.Fatalf("disable: %d %s", r.status, r.body)
	}
	refused("a token from before the disabling", token)
	p.settle()
	if got := refusedTool(t, p.read(p.token())); got != "agent_inactive" {
		t.Errorf("a new token for a disabled agent: %s", got)
	}
	if r := p.post(p.token(), "tools/list", rpc("tools/list", "")); fmt.Sprint(at(r, "result", "tools")) != "[]" {
		t.Errorf("list for a disabled agent: %s", r.body)
	}
	if r := p.otto.do("PATCH", path, `{"status":"active"}`, etag()); r.status != 200 {
		t.Fatalf("enable: %d %s", r.status, r.body)
	}
	token = accepted("after enabling")

	if done := p.bind("triage-bot", "revoked"); len(done) != 1 {
		t.Errorf("revocation: %v", done)
	}
	refused("a revoked client", token)
	if done := p.bind("triage-bot", "revoked"); len(done) != 0 {
		t.Errorf("an unchanged state was recorded: %v", done)
	}
	p.bind("triage-bot", "active")
	refused("a token from before the revocation", token)
	accepted("a restored client")
	if n := p.kinds("workload.bound"); n != 3 {
		t.Errorf("%d binding events", n)
	}
	p.checkLedger()
}

func TestWorkloadRules(t *testing.T) {
	p := newProtocol(t)
	shown := p.otto.do("GET", "/api/v1/agents/"+p.agentID("triage-bot"), "")
	if !strings.Contains(shown.body, `"kind":"mcp_client"`) || !strings.Contains(shown.body, issuer.ReaderClientID) || !strings.Contains(shown.body, `"kind":"rest_token"`) {
		t.Errorf("agent: %s", shown.body)
	}
	if r := p.otto.do("GET", "/api/v1/integrations", ""); !strings.Contains(r.body, `"url":"`+mcpURL+`"`) || !strings.Contains(r.body, `"tools":["incident.get"]`) {
		t.Errorf("integrations: %s", r.body)
	}
	if r := p.otto.do("GET", "/api/v1/me", ""); !strings.Contains(r.body, `"mcp"`) {
		t.Errorf("me: %s", r.body)
	}
	path := filepath.Join(t.TempDir(), "changes.json")
	for name, x := range map[string][4]string{
		"unknown agent":  {p.config.MCP.Issuer, "client", "nobody", "active"},
		"other issuer":   {"https://evil.example", "client", "triage-bot", "active"},
		"no client":      {p.config.MCP.Issuer, "", "triage-bot", "active"},
		"unknown status": {p.config.MCP.Issuer, "client", "triage-bot", "paused"},
	} {
		write(t, path, fmt.Sprintf(`{"people":[],"integrations":[],"workloads":[{"issuer":%q,"client_id":%q,"agent":%q,"status":%q}]}`, x[0], x[1], x[2], x[3]))
		if _, err := apply(t.Context(), p.config, path); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for name, sql := range map[string]string{
		"another agent": `UPDATE aegis.workload_bindings SET agent_id = agent_id`,
		"older tokens":  `UPDATE aegis.workload_bindings SET not_before = not_before - interval '1 hour'`,
		"new client":    `INSERT INTO aegis.workload_bindings SELECT * FROM aegis.workload_bindings`,
		"removal":       `DELETE FROM aegis.workload_bindings`,
	} {
		for _, role := range []string{"enforce", "manage"} {
			conn := p.db.As(t, role)
			if _, err := conn.Exec(t.Context(), `SELECT set_config('aegis.tenant_id', $1, false)`, p.config.TenantID.String()); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Exec(t.Context(), sql); err == nil {
				t.Errorf("%s may do: %s", role, name)
			}
		}
	}
}

func TestProtocolConfig(t *testing.T) {
	for name, change := range map[string]func(*MCPConfig){
		"other path":           func(m *MCPConfig) { m.Resource = "http://127.0.0.1:8080/other" },
		"host not accepted":    func(m *MCPConfig) { m.Resource = "http://127.0.0.1:9999/mcp" },
		"query":                func(m *MCPConfig) { m.Resource += "?a=b" },
		"plain HTTP elsewhere": func(m *MCPConfig) { m.Issuer = "http://login.example" },
		"shared secret":        func(m *MCPConfig) { m.Algorithms = []string{"HS256"} },
		"no signature":         func(m *MCPConfig) { m.Algorithms = []string{"none"} },
		"no algorithms":        func(m *MCPConfig) { m.Algorithms = nil },
		"no integration":       func(m *MCPConfig) { m.Integration = "" },
	} {
		c := Config{Mode: modeDemo, Agent: ListenerConfig{Hosts: []string{agentHost}}, MCP: &MCPConfig{Resource: mcpURL, Integration: "lab-tickets", Issuer: "http://127.0.0.1:8082", Algorithms: []string{"ES256"}}}
		if err := c.validateMCP(); err != nil {
			t.Fatal(err)
		}
		change(c.MCP)
		if c.validateMCP() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	c := Config{Mode: modePilot, Agent: ListenerConfig{Hosts: []string{agentHost}}, MCP: &MCPConfig{Resource: mcpURL, Integration: "lab-tickets", Issuer: "https://login.example", Algorithms: []string{"ES256"}}}
	if c.validateMCP() == nil {
		t.Error("pilot mode accepted plain HTTP")
	}
}

// P4: the official SDK finds the issuer, gets a token and uses the tool.
func TestOfficialClient(t *testing.T) {
	p := newProtocol(t)
	server := httptest.NewServer(p.app.agent)
	t.Cleanup(server.Close)
	var mu sync.Mutex
	seen := map[string]int{}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		mu.Lock()
		seen[address]++
		mu.Unlock()
		if address == agentHost {
			address = server.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}}
	auth, err := extauth.NewClientCredentialsHandler(&extauth.ClientCredentialsHandlerConfig{HTTPClient: client, Credentials: &oauthex.ClientCredentials{
		ClientID: issuer.ReaderClientID, ClientSecretAuth: &oauthex.ClientSecretAuth{ClientSecret: clientSecret}, Issuer: p.config.MCP.Issuer}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "probe", Version: "1"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: client, OAuthHandler: auth}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	if v := session.InitializeResult().ProtocolVersion; v != mcpVersion {
		t.Errorf("protocol %s", v)
	}
	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "incident.get" || !list.Tools[0].Annotations.ReadOnlyHint {
		t.Fatalf("tools %+v, %v", list, err)
	}
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "incident.get", Arguments: map[string]any{"incident_id": "INC-1042"}})
	if err != nil || res.IsError {
		t.Fatalf("read %+v, %v", res, err)
	}
	if got, _ := json.Marshal(res.StructuredContent, json.Deterministic(true)); string(got) != `{"incident_id":"INC-1042","status":"open","version":7}` {
		t.Errorf("result %s", got)
	}
	// A denial is one answer. The client must not repeat it with a new token.
	if r := p.grant(p.otto); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	before := p.kinds("call.denied")
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "incident.get", Arguments: map[string]any{"incident_id": "INC-1042"}})
	if err != nil || !res.IsError {
		t.Errorf("denied read %+v, %v", res, err)
	}
	if n := p.kinds("call.denied") - before; n != 1 {
		t.Errorf("%d denials recorded", n)
	}
	if res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "incident.close", Arguments: map[string]any{"incident_id": "INC-1042"}}); err == nil {
		t.Errorf("a write tool exists: %+v", res)
	}
	if p.tickets.Stats().Requests != 1 {
		t.Errorf("the target saw %d requests", p.tickets.Stats().Requests)
	}
	if want := []string{agentHost, strings.TrimPrefix(p.config.MCP.Issuer, "http://")}; len(seen) != 2 || !slices.ContainsFunc(want, func(a string) bool { return seen[a] > 0 }) {
		t.Errorf("the client contacted %v", slices.Collect(maps.Keys(seen)))
	}
}
