package main

import (
	"cmp"
	stdjson "encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"uuid"

	"github.com/google/jsonschema-go/jsonschema"
	"go.yaml.in/yaml/v3"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/tests/fixtures/github"
	fixture "github.com/Bol-F/Aegis/tests/fixtures/tickets"
)

type object = map[string]any

const (
	schemaRef   = "#/components/schemas/"
	responseRef = "#/components/responses/"
)

// contract is one API document. Every answer is checked twice. The published
// schema is what a client sees. The closed copy also refuses a field that the
// document does not name, because clients must tolerate it and so nobody else
// would notice a new name.
type contract struct {
	name              string
	doc               object
	routes            []route
	complete          bool // absent values are null, so every field is present
	published, closed object
	mu                sync.Mutex
	schemas           map[string]*jsonschema.Resolved
}

var (
	agentContract  = readContract("agent.v1.yaml", false)
	manageContract = readContract("management.v1.yaml", true)
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func readContract(name string, complete bool) *contract {
	var doc object
	if err := yaml.Unmarshal(must(os.ReadFile(filepath.Join("..", "..", "contracts", "rest", name))), &doc); err != nil {
		panic(err)
	}
	return newContract(name, doc, complete)
}

func newContract(name string, doc object, complete bool) *contract {
	c := &contract{name: name, doc: doc, routes: routes(doc), complete: complete, published: object{}, closed: object{}, schemas: map[string]*jsonschema.Resolved{}}
	for name, s := range doc["components"].(object)["schemas"].(object) {
		c.published[name] = s
		c.closed[name], c.closed[name+".part"] = c.close(s, false), c.close(s, true)
	}
	return c
}

// formats are the patterns of the two formats in use. The validator ignores the
// format itself.
var formats = map[any]string{
	"uuid":      `^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`,
	"date-time": `^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z$`,
}

// close copies a schema, forbids other fields and checks the formats. A part is
// a member of allOf. It sees only its own fields, so the schema around it does
// that.
func (c *contract) close(v any, part bool) any {
	in, ok := v.(object)
	if !ok {
		return v
	}
	each := func(v any, part bool) []any {
		var out []any
		for _, s := range v.([]any) {
			out = append(out, c.close(s, part))
		}
		return out
	}
	out := maps.Clone(in)
	if format := formats[in["format"]]; format != "" {
		out["pattern"] = format
	}
	for key, value := range in {
		switch key {
		case "$ref":
			if part {
				out[key] = value.(string) + ".part"
			}
		case "items":
			out[key] = c.close(value, false)
		case "oneOf":
			out[key] = each(value, part)
		case "allOf":
			out[key] = each(value, true)
		case "properties":
			fields := object{}
			for name, s := range value.(object) {
				fields[name] = c.close(s, false)
			}
			out[key] = fields
			if _, open := in["additionalProperties"]; c.complete && !open {
				out["required"] = slices.Sorted(maps.Keys(fields))
			}
		}
	}
	if (in["properties"] != nil || in["allOf"] != nil) && in["additionalProperties"] == nil && !part {
		out["unevaluatedProperties"] = false
	}
	return out
}

// validate compares a body with a schema that may refer to defs.
func (c *contract) validate(key string, defs object, schema any, body string) error {
	c.mu.Lock()
	r := c.schemas[key]
	if r == nil {
		raw := must(stdjson.Marshal(object{"$defs": defs, "allOf": []any{schema}}))
		var s jsonschema.Schema
		if err := stdjson.Unmarshal([]byte(strings.ReplaceAll(string(raw), schemaRef, "#/$defs/")), &s); err != nil {
			panic(err)
		}
		r = must(s.Resolve(nil))
		c.schemas[key] = r
	}
	c.mu.Unlock()
	var v any
	if err := stdjson.Unmarshal([]byte(body), &v); err != nil {
		return err
	}
	return r.Validate(v)
}

var parameter = regexp.MustCompile(`\{[^}]+\}`)

// route is one operation of a document.
type route struct {
	method, path string
	pattern      *regexp.Regexp
	op           object
}

func (r route) name() string { return r.method + " " + r.path }

// routes lists the operations. A path without parameters comes first.
func routes(doc object) []route {
	var out []route
	for path, item := range doc["paths"].(object) {
		for method, op := range item.(object) {
			out = append(out, route{strings.ToUpper(method), path, regexp.MustCompile("^" + parameter.ReplaceAllString(path, "[^/]+") + "$"), op.(object)})
		}
	}
	slices.SortFunc(out, func(a, b route) int {
		return cmp.Or(strings.Count(a.path, "{")-strings.Count(b.path, "{"), strings.Compare(a.name(), b.name()))
	})
	return out
}

func (c *contract) route(method, path string) (route, bool) {
	path, _, _ = strings.Cut(path, "?")
	i := slices.IndexFunc(c.routes, func(r route) bool { return r.method == method && r.pattern.MatchString(path) })
	if i < 0 {
		return route{}, false
	}
	return c.routes[i], true
}

// answer returns the entry for a status, or nil.
func (c *contract) answer(r route, status string) object {
	out, _ := r.op["responses"].(object)[status].(object)
	if ref, ok := out["$ref"].(string); ok {
		out = c.doc["components"].(object)["responses"].(object)[strings.TrimPrefix(ref, responseRef)].(object)
	}
	return out
}

// request returns the schema of the body, or nil.
func (r route) request() any {
	body, ok := r.op["requestBody"].(object)
	if !ok {
		return nil
	}
	return body["content"].(object)["application/json"].(object)["schema"]
}

// check compares one answer with the document, and the body that was sent if the
// request was accepted.
func (c *contract) check(method, path, sent string, r reply) error {
	to, ok := c.route(method, path)
	if !ok {
		// Paths outside the document answer with the common error body.
		if r.status < 400 {
			return fmt.Errorf("%s %s answers %d and is not in %s", method, path, r.status, c.name)
		}
		return c.validate("error", c.closed, object{"$ref": schemaRef + "Error"}, r.body)
	}
	status := strconv.Itoa(r.status)
	fail := func(err error) error { return fmt.Errorf("%s: %s with %s: %w", c.name, to.name(), status, err) }
	answer := c.answer(to, status)
	if answer == nil {
		return fail(fmt.Errorf("the status is not declared, body %.200s", r.body))
	}
	if reason, _ := r.json["reason"].(string); r.status >= 400 && r.json["call_id"] == nil {
		// The agent document names the reasons of every status.
		text, _ := to.op["responses"].(object)[status].(object)["description"].(string)
		if !c.complete && !slices.Contains(strings.FieldsFunc(text, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) }), reason) {
			return fail(fmt.Errorf("the reason %q is not declared", reason))
		}
		if reason == "rate_limited" && r.header.Get("Retry-After") == "" {
			return fail(errors.New("there is no Retry-After"))
		}
	}
	content, _ := answer["content"].(object)
	if content == nil {
		if r.body != "" {
			return fail(fmt.Errorf("a body is not declared: %.200s", r.body))
		}
	} else {
		kind, _, _ := mime.ParseMediaType(r.header.Get("Content-Type"))
		media, _ := content[kind].(object)
		if media == nil {
			return fail(fmt.Errorf("the media type %q is not declared", kind))
		}
		if kind == "application/json" {
			key := to.name() + status
			if err := c.validate(key, c.published, media["schema"], r.body); err != nil {
				return fail(err)
			}
			if err := c.validate(key+" closed", c.closed, c.close(media["schema"], false), r.body); err != nil {
				return fail(fmt.Errorf("a field has another name or is missing: %w, body %.300s", err, r.body))
			}
		}
	}
	if schema := to.request(); schema != nil && sent != "" && (r.status < 300 || r.json["call_id"] != nil) {
		if err := c.validate(to.name(), c.published, schema, sent); err != nil {
			return fail(fmt.Errorf("the request was accepted: %w", err))
		}
	}
	return nil
}

// answered is one checked answer.
type answered struct {
	contract           *contract
	method, path, sent string
	reply
}

// conforms fails the test if an answer contradicts its published contract.
func (l *lab) conforms(c *contract, method, path, sent string, r reply) {
	l.t.Helper()
	if r.header.Get("Aegis-Request-ID") == "" || r.header.Get("Cache-Control") != "no-store" {
		l.t.Errorf("%s %s with %d has no request ID or may be stored", method, path, r.status)
	}
	if l.config.connectors != nil {
		sent, r = l.unpublished(sent, r)
	}
	if err := c.check(method, path, sent, r); err != nil {
		l.t.Error(err)
	}
	if c == manageContract {
		for _, wrong := range misrecorded(r.json) {
			l.t.Errorf("%s %s: %s", method, path, wrong)
		}
	}
	if l.answers != nil {
		*l.answers = append(*l.answers, answered{c, method, path, sent, r})
	}
}

// publishedTools are the tools that the agent document describes.
var publishedTools = agentContract.published["CallRequest"].(object)["properties"].(object)["tool"].(object)["enum"].([]any)

// unpublished checks a call of a tool that the document does not know, because
// only a test registers it. Its own schemas take the place of the document for
// the arguments and the result. Everything else is left to the document.
func (l *lab) unpublished(sent string, r reply) (string, reply) {
	l.t.Helper()
	var call struct {
		Tool      string             `json:"tool"`
		Arguments stdjson.RawMessage `json:"arguments"`
	}
	if stdjson.Unmarshal([]byte(sent), &call) != nil || call.Tool == "" || slices.Contains(publishedTools, any(call.Tool)) {
		return sent, r
	}
	tool, known := must(l.config.catalog()).Tool(call.Tool)
	if !known {
		return sent, r
	}
	fits := func(schema, value []byte) {
		var s jsonschema.Schema
		var v any
		if err := errors.Join(stdjson.Unmarshal(schema, &s), stdjson.Unmarshal(value, &v)); err != nil {
			l.t.Fatal(err)
		}
		if err := must(s.Resolve(nil)).Validate(v); err != nil {
			l.t.Errorf("%s: %v, %s", call.Tool, err, value)
		}
	}
	if r.status < 300 || r.json["call_id"] != nil {
		fits(tool.InputSchema, call.Arguments)
	}
	if r.json["result"] != nil {
		fits(tool.OutputSchema, must(stdjson.Marshal(r.json["result"])))
		r.json = maps.Clone(r.json)
		delete(r.json, "result")
		r.body = string(must(stdjson.Marshal(r.json)))
	}
	return "", r
}

// bare drops the parts of a schema that only explain it.
func bare(schema any) any {
	switch x := schema.(type) {
	case object:
		out := object{}
		for name, v := range x {
			_, list := v.([]any)
			if _, text := v.(string); (!text || name != "$schema" && name != "description") && (!list || name != "examples") {
				out[name] = bare(v)
			}
		}
		return out
	case []any:
		out := []any{}
		for _, v := range x {
			out = append(out, bare(v))
		}
		return out
	}
	return schema
}

// Every tool of the release is in the agent document, with the same arguments
// and no result field that a client could not know.
func TestPublishedTools(t *testing.T) {
	missing := slices.Clone(publishedTools)
	fields := agentContract.published["CallResult"].(object)["properties"].(object)["result"].(object)["properties"].(object)
	for _, tool := range must(connectors.NewCatalog(connectors.BuiltIn())).Tools() {
		if !slices.Contains(missing, any(tool.Name)) {
			t.Errorf("the document does not know %s", tool.Name)
			continue
		}
		missing = slices.DeleteFunc(missing, func(name any) bool { return name == tool.Name })
		var input, output object
		if err := errors.Join(stdjson.Unmarshal(tool.InputSchema, &input), stdjson.Unmarshal(tool.OutputSchema, &output)); err != nil {
			t.Fatal(err)
		}
		var published any
		for _, each := range agentContract.published["CallRequest"].(object)["oneOf"].([]any) {
			properties := each.(object)["properties"].(object)
			if properties["tool"].(object)["const"] == tool.Name {
				ref := properties["arguments"].(object)["$ref"].(string)
				published = agentContract.published[strings.TrimPrefix(ref, schemaRef)]
			}
		}
		if got, want := string(must(stdjson.Marshal(bare(published)))), string(must(stdjson.Marshal(bare(input)))); got != want {
			t.Errorf("%s takes %s, the document says %s", tool.Name, want, got)
		}
		for name, field := range output["properties"].(object) {
			known, _ := fields[name].(object)
			if known == nil || !reflect.DeepEqual(known["type"], field.(object)["type"]) {
				t.Errorf("the document says %v about the result field %s of %s, which is %v", fields[name], name, tool.Name, field)
			}
		}
	}
	if len(missing) != 0 {
		t.Errorf("the release does not have %v", missing)
	}
}

// callEvents says what every kind of event tells about its call. The mock server
// of the console is checked against the same table.
var callEvents = func() map[string]struct{ State, Decision, Reason, Summary string } {
	var table map[string]struct{ State, Decision, Reason, Summary string }
	if err := stdjson.Unmarshal(must(os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "call-events.json"))), &table); err != nil {
		panic(err)
	}
	return table
}()

// misrecorded lists the events of an answer that callEvents does not allow.
func misrecorded(body object) []string {
	if v, _ := body["verification"].(object); v["status"] == "mismatch" {
		return nil // the test changed a stored event, and the answer says so
	}
	var out []string
	for _, field := range []string{"items", "events"} {
		events, _ := body[field].([]any)
		for _, each := range events {
			e, _ := each.(object)
			kind, _ := e["kind"].(string)
			if kind == "" || e["call_id"] == nil {
				continue // another record, or an event without a call
			}
			known, ok := callEvents[kind]
			if !ok {
				out = append(out, "the table has no "+kind)
				continue
			}
			summary, whole := e["safe_summary"].(object)
			if e["state"] != known.State || e["decision"] != known.Decision || e["reason"] == nil || known.Reason != "" && e["reason"] != known.Reason ||
				whole && known.Summary != "" && summary[known.Summary] == nil {
				out = append(out, fmt.Sprintf("%s has %v, %v, %v and %v", kind, e["state"], e["decision"], e["reason"], summary))
			}
		}
	}
	return out
}

// fields calls found for each field that a schema names. With all it also visits
// those that the value does not have.
func (c *contract) fields(at string, schema object, value any, all bool, found func(field, name string, in object)) {
	if ref, ok := schema["$ref"].(string); ok {
		at = strings.TrimPrefix(ref, schemaRef)
		schema = c.published[at].(object)
	}
	for _, key := range []string{"allOf", "oneOf"} {
		members, _ := schema[key].([]any)
		for _, member := range members {
			c.fields(at, member.(object), value, all, found)
		}
	}
	if items, ok := schema["items"].(object); ok {
		list, _ := value.([]any)
		if all {
			list = []any{nil}
		}
		for _, item := range list {
			c.fields(at+"[]", items, item, all, found)
		}
	}
	names, _ := schema["properties"].(object)
	in, _ := value.(object)
	for name, s := range names {
		if _, ok := in[name]; ok || all {
			found(at+"."+name, name, in)
			c.fields(at+"."+name, s.(object), in[name], all, found)
		}
	}
	// Any other name holds a value of one form.
	if others, ok := schema["additionalProperties"].(object); ok {
		if all {
			c.fields(at+"{}", others, nil, all, found)
		}
		for name, v := range in {
			if names[name] == nil {
				c.fields(at+"{}", others, v, all, found)
			}
		}
	}
}

// The comparison refuses values that a client would misread. Each pair differs
// only in that value.
func TestContractMismatch(t *testing.T) {
	call := func(state, reason, more string) string {
		return `{"call_id":"0a0e11f2-2a1d-48ec-a725-e865c2e0a000","decision":"allow","state":"` + state + `","reason":"` + reason + `","policy_revision":"p1"` + more + `}`
	}
	review := func(id, at string) string {
		return call("pending", "approval_required", `,"approval_id":"`+id+`","expires_at":"`+at+`","status_url":"/v1/calls/0a0e11f2-2a1d-48ec-a725-e865c2e0a000"`)
	}
	const id, at = "0a0e11f2-2a1d-48ec-a725-e865c2e0a001", "2026-12-23T10:00:00.123456Z"
	limited, soon := `{"reason":"rate_limited"}`, http.Header{"Retry-After": {"1"}}
	for _, x := range []struct {
		name       string
		status     int
		good, bad  string
		with, less http.Header
	}{
		{"identifier", 202, review(id, at), review("no-uuid", at), nil, nil},
		{"time", 202, review(id, at), review(id, "10:00"), nil, nil},
		{"reason", 409, `{"reason":"review_pending"}`, `{"reason":"review_open"}`, nil, nil},
		{"no time to wait", 429, limited, limited, soon, nil},
		{"a write that did not happen", 200, call("reconciled", "effect_confirmed", ""), call("reconciled", "no_effect", ""), nil, nil},
		{"a denied call as done", 200, call("succeeded", "completed", ""), call("denied", "completed", ""), nil, nil},
		{"an unknown write in progress", 202, call("dispatching", "test_rule", ""), call("unknown", "test_rule", ""), nil, nil},
		{"a finished call as unrecorded", 503, call("dispatching", "storage_unavailable", ""), call("succeeded", "storage_unavailable", ""), nil, nil},
	} {
		check := func(body string, more http.Header) error {
			h := http.Header{"Content-Type": {"application/json"}}
			maps.Copy(h, more)
			r := reply{status: x.status, body: body, header: h}
			_ = stdjson.Unmarshal([]byte(body), &r.json)
			return agentContract.check("POST", "/v1/calls", "", r)
		}
		if err := check(x.good, x.with); err != nil {
			t.Errorf("%s: %v", x.name, err)
		}
		if check(x.bad, x.less) == nil {
			t.Errorf("%s: nobody would notice", x.name)
		}
	}
}

// unreached lists the declared answers that TestContracts cannot cause.
var unreached = map[string]string{
	"500":                          "needs a fault in the program",
	"GET /api/v1/session with 503": "reads nothing, so only a full server answers 503",
	"GET /auth/login with 503":     "reads nothing, so only a full server answers 503",
	"GET /auth/callback with 503":  "sends the browser back instead, so only a full server answers 503",
}

// M1.5: both documents describe what the listeners answer. The walk causes every
// declared answer. The helpers compare each one with its document. Then the test
// renames each field of these answers, and the comparison has to notice.
func TestContracts(t *testing.T) {
	var hub *github.Service
	p := newProtocol(t, withGitHub(t, &hub, `{"repositories":["acme/app"],"text":true}`), func(c *Config) { c.MCP.Integration = "lab-tickets" })
	hub.Set("/repos/acme/app/issues/7", github.Answer{Status: 200, Body: github.Issue("Acme/App", 7, map[string]any{"state": "closed", "state_reason": "completed"})})
	p.apply(`{"people":[],"integrations":` + issuesIntegration + `}`)
	if r := p.grant(p.otto, denyClose, allowRead, allowIssue); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	var answers []answered
	p.answers = &answers
	c := &reviewed{connected: p.connected, otto: p.otto, rita: p.as("lab-reviewer")}
	want(t, c.call(issueBody("acme/app#7")), 200, "completed")
	walkAgent(t, c)
	walkManagement(t, c)

	seen, named := map[string]bool{}, map[string]bool{}
	for _, a := range answers {
		to, ok := a.contract.route(a.method, a.path)
		if !ok {
			continue
		}
		status := strconv.Itoa(a.status)
		seen[to.name()+" with "+status] = true
		content, _ := a.contract.answer(to, status)["content"].(object)
		media, ok := content["application/json"].(object)
		if !ok {
			continue
		}
		var body any
		if err := stdjson.Unmarshal([]byte(a.body), &body); err != nil {
			t.Fatal(err)
		}
		a.contract.fields(to.name(), media["schema"].(object), body, false, func(field, name string, in object) {
			if named[a.contract.name+field] {
				return
			}
			named[a.contract.name+field] = true
			value := in[name]
			delete(in, name)
			in["renamed"] = value
			changed := a.reply
			changed.body = string(must(stdjson.Marshal(body)))
			if a.contract.check(a.method, a.path, "", changed) == nil {
				t.Errorf("%s: nobody would notice another name of %s", a.contract.name, field)
			}
			delete(in, "renamed")
			in[name] = value
		})
	}
	for _, doc := range []*contract{agentContract, manageContract} {
		for _, to := range doc.routes {
			for status := range to.op["responses"].(object) {
				name := to.name() + " with " + status
				if unreached[status] == "" && unreached[name] == "" && !seen[name] {
					t.Errorf("%s: no answer for %s", doc.name, name)
				}
				content, _ := doc.answer(to, status)["content"].(object)
				if media, ok := content["application/json"].(object); ok {
					doc.fields(to.name(), media["schema"].(object), nil, true, func(field, _ string, _ object) {
						if !named[doc.name+field] {
							t.Errorf("%s: no answer has %s", doc.name, field)
							named[doc.name+field] = true
						}
					})
				}
			}
		}
	}
	recorded := map[string]bool{"call.abandoned": true} // TestInterruptedRead has it
	for _, a := range answers {
		for _, field := range []string{"items", "events"} {
			events, _ := a.json[field].([]any)
			for _, e := range events {
				kind, _ := e.(object)["kind"].(string)
				recorded[kind] = true
			}
		}
	}
	for kind := range callEvents {
		if !recorded[kind] {
			t.Errorf("no call has the event %s", kind)
		}
	}
	t.Logf("%d answers, %d of the declared kinds, %d fields", len(answers), len(seen), len(named))
}

var (
	otherHost = func(r *http.Request) { r.Host = "attacker.example" }
	tooLarge  = strings.Repeat(" ", 1<<20)
)

func walkAgent(t *testing.T, c *reviewed) {
	fault := func(mode fixture.FaultMode) {
		t.Helper()
		if err := c.tickets.SetFault(mode, 1); err != nil {
			t.Fatal(err)
		}
	}
	key := header("Idempotency-Key", uuid.New().String())
	want(t, c.call(getBody, key), 200, "completed")
	want(t, c.call(getBody, key), 200, "completed")
	want(t, c.call(closeBody, key), 409, "idempotency_mismatch")
	want(t, c.call(closeBody), 403, "test_rule_0")
	for _, x := range []struct {
		change func(*http.Request)
		status int
		reason string
	}{{otherHost, 400, "invalid_host"}, {header("Authorization", "Bearer x"), 401, "unauthenticated"}} {
		want(t, c.call(getBody, x.change), x.status, x.reason)
		want(t, c.status(uuid.New().String(), x.change), x.status, x.reason)
	}
	want(t, c.status(uuid.New().String()), 404, "not_found")
	want(t, c.call(tooLarge), 413, "body_too_large")
	want(t, c.call(getBody, header("Content-Type", "text/plain")), 415, "unsupported_media_type")
	fault(fixture.FaultHTTP500)
	want(t, c.call(getBody), 502, "target_unavailable")

	// Whatever the document forbids is refused, above all the arguments of
	// another tool.
	post, _ := agentContract.route("POST", "/v1/calls")
	for _, bad := range []string{
		`{}`,
		strings.Replace(getBody, "incident.get", "incident.close", 1),
		strings.Replace(closeBody, "incident.close", "incident.get", 1),
		strings.Replace(getBody, "INC-1042", "INC-", 1),
		strings.Replace(getBody, `"tool"`, `"agent":"x","tool"`, 1),
		strings.Replace(closeBody, `"expected_version":7,`, "", 1),
	} {
		want(t, c.call(bad), 400, "invalid_request")
		if agentContract.validate("request", agentContract.published, post.request(), bad) == nil {
			t.Errorf("the document allows %s", bad)
		}
	}

	if r := c.grant(c.otto, allowRead, reviewClose); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	stale := closing("INC-1043", 9)
	q := c.ask(stale)
	c.approve(q)
	want(t, c.resume(q, stale), 409, "target_conflict")
	q = c.ask(stale)
	c.overdue(q)
	want(t, c.rita.vote(q.approval, "1", "approve", "matches_ticket"), 410, "approval_expired")
	want(t, c.resume(q, stale), 410, "approval_expired")
	q = c.ask(closeBody)
	want(t, c.status(q.call), 200, "approval_required")
	c.approve(q)
	want(t, c.rita.vote(q.approval, "2", "approve", "matches_ticket"), 409, "already_decided")
	fault(fixture.FaultDropAfter)
	want(t, c.resume(q, closeBody), 504, "outcome_unknown")

	agent := "/api/v1/agents/" + c.agentID("triage-bot")
	set := func(status string) {
		t.Helper()
		tag := c.otto.do("GET", agent, "").json["etag"].(string)
		if r := c.otto.do("PATCH", agent, `{"status":"`+status+`"}`, header("If-Match", `"`+tag+`"`)); r.status != 200 {
			t.Fatalf("set the agent %s: %d %s", status, r.status, r.body)
		}
	}
	want(t, c.renew(otherHost), 400, "invalid_host")
	want(t, c.renew(header("Authorization", "Bearer x")), 401, "unauthenticated")
	want(t, c.renew(), 403, "not_renewable")
	c.issue(`{"renewable_days":1}`)
	c.ages(time.Minute)
	c.takes(c.renew())
	set("disabled")
	want(t, c.call(getBody, key), 403, "agent_inactive")
	want(t, c.status(q.call), 403, "agent_inactive")
	set("active")
}

func walkManagement(t *testing.T, c *reviewed) {
	do := func(b *browser, method, path, body string, status int, change ...func(*http.Request)) reply {
		t.Helper()
		r := b.do(method, path, body, change...)
		if r.status != status {
			t.Errorf("%s %s: %d %s", method, path, r.status, r.body)
		}
		return r
	}
	tagged := func(tag string) func(*http.Request) { return header("If-Match", `"`+tag+`"`) }

	// Every operation refuses the same mistakes in the same way.
	first := func(sql string) string {
		var id string
		if err := c.db.Admin(t).QueryRow(t.Context(), sql).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	known := map[string]string{"{agent_id}": c.agentID("triage-bot"), "{revision}": "p2",
		"{call_id}": first(`SELECT id::text FROM aegis.calls WHERE state = 'unknown'`), "{approval_id}": first(`SELECT id::text FROM aegis.approvals LIMIT 1`)}
	bodies := map[string]string{
		"POST /api/v1/calls/{call_id}/reconcile":    `{"effect":"no_effect","receipt_ref":"checked-1"}`,
		"PATCH /api/v1/agents/{agent_id}":           `{"status":"active"}`,
		"POST /api/v1/agents/{agent_id}/rotate":     `{}`,
		"POST /api/v1/approvals/{approval_id}/vote": `{"vote":"approve","reason":"matches_ticket"}`,
	}
	for _, to := range manageContract.routes {
		path := parameter.ReplaceAllStringFunc(to.path, func(name string) string { return known[name] })
		if to.path == "/api/v1/calls" {
			path += "?state=unknown&limit=1"
		}
		b := c.otto
		if strings.HasPrefix(path, "/api/v1/approvals") {
			b = c.rita
		}
		declared := func(status string) bool { return manageContract.answer(to, status) != nil }
		want(t, b.do(to.method, path, "", otherHost), 400, "invalid_host")
		want(t, b.do(to.method, path, "", header("Origin", "https://attacker.example")), 403, "invalid_origin")
		if declared("401") && to.path != "/api/v1/session" {
			want(t, c.manage(to.method, path, ""), 401, "unauthenticated")
		}
		if to.method == "GET" && declared("200") {
			do(b, "GET", path, "", 200)
		}
		if to.request() != nil {
			want(t, b.do(to.method, path, tooLarge, tagged("1")), 413, "body_too_large")
			want(t, b.do(to.method, path, "{}", tagged("1"), header("Content-Type", "text/plain")), 415, "unsupported_media_type")
			for _, bad := range []string{`{}`, `{"unknown":1}`} {
				if bad == bodies[to.name()] {
					continue
				}
				want(t, b.do(to.method, path, bad, tagged("1")), 400, "invalid_request")
				if manageContract.validate(to.name(), manageContract.published, to.request(), bad) == nil {
					t.Errorf("%s: the document allows %s", to.name(), bad)
				}
			}
		}
		if declared("428") {
			want(t, b.do(to.method, path, "{}"), 428, "precondition_required")
			want(t, b.do(to.method, path, "{}", header("If-Match", "x")), 412, "stale")
		}
		if strings.Contains(to.path, "{") {
			other := parameter.ReplaceAllString(to.path, uuid.New().String())
			want(t, b.do(to.method, other, bodies[to.name()], tagged("1")), 404, "not_found")
		}
	}

	// Then what each change answers.
	person, agent := c.personID("oona"), "/api/v1/agents/"+known["{agent_id}"]
	create := `{"name":"second-bot","owner_id":"` + person + `","ttl_hours":1}`
	second := do(c.otto, "POST", "/api/v1/agents", create, 201).json["agent"].(map[string]any)
	do(c.otto, "POST", "/api/v1/agents/"+second["id"].(string)+"/rotate", `{"ttl_hours":2,"renewable_days":1}`, 200, tagged(second["etag"].(string)))
	want(t, do(c.otto, "POST", "/api/v1/agents", create, 409), 409, "name_taken")
	stranger := `"owner_id":"` + uuid.New().String() + `"`
	want(t, c.otto.do("POST", "/api/v1/agents", `{"name":"third-bot",`+stranger+`}`), 422, "unknown_owner")
	tag := tagged(do(c.otto, "GET", agent, "", 200).json["etag"].(string))
	want(t, c.otto.do("PATCH", agent, `{`+stranger+`}`, tag), 422, "unknown_owner")

	wider, invalid := c.document("second-bot incident.get allow"), c.document("triage-bot incident.close allow")
	do(c.otto, "POST", "/api/v1/policies/preview", wider, 200)
	do(c.otto, "POST", "/api/v1/policies/preview", invalid, 200)
	active := do(c.otto, "GET", "/api/v1/policies/active", "", 200).json["etag"].(string)
	want(t, c.otto.do("POST", "/api/v1/policies", invalid, tagged(active)), 422, "policy_invalid")

	reconcile := "/api/v1/calls/" + known["{call_id}"] + "/reconcile"
	do(c.otto, "POST", reconcile, `{"effect":"effect_confirmed","receipt_ref":"checked-1"}`, 200)
	want(t, c.otto.do("POST", reconcile, `{"effect":"effect_confirmed","receipt_ref":"checked-1"}`), 409, "not_unknown")
	rejected, withdrawn := c.ask(closing("INC-1044", 1)), c.ask(closing("INC-1045", 1))
	do(c.rita, "POST", "/api/v1/approvals/"+rejected.approval+"/vote", `{"vote":"reject","reason":"wrong_target"}`, 200, tagged("1"))
	c.approve(withdrawn)
	c.grant(c.otto, allowRead)
	want(t, c.resume(withdrawn, closing("INC-1045", 1)), 409, "approval_invalidated")
	do(c.otto, "GET", "/api/v1/events?limit=100", "", 200)

	// Every kind of rule and every operator of the second document version.
	every := c.promised(20, c.rule("old-versions", "conditional@1", "incident.close", "deny",
		`{"arguments":{"expected_version":{"at_least":1,"at_most":2},"resolution":{"equals":"duplicate"}}}`))
	do(c.otto, "POST", "/api/v1/policies/preview", `{"document":`+every+`}`, 200)
	do(c.otto, "POST", "/api/v1/policies/dry-run", `{"document":`+every+`}`, 200)
	do(c.otto, "POST", "/api/v1/policies/dry-run", invalid, 200)
	c.publishes(every)

	do(c.as("lab-analyst"), "DELETE", "/api/v1/session", "", 204)
	want(t, c.manage("DELETE", "/api/v1/session", ""), 401, "unauthenticated")
	want(t, c.manage("POST", "/api/v1/session", `{"reader_token":"x"}`), 401, "unauthenticated")
	c.signIn()
	limited := reply{}
	for range 60 {
		if limited = c.manage("POST", "/api/v1/session", `{"reader_token":"x"}`); limited.status != 401 {
			break
		}
	}
	want(t, limited, 429, "rate_limited")

	// A release that changed a tool shows up on the health page.
	changed := tickets.Tools()
	changed[0].OutputSchema = []byte(`{"type":"object","properties":{"status":{"type":"string"}}}`)
	c.release(ticketsWith(changed))
	do(c.otto, "GET", "/api/v1/health", "", 200)
	c.config.connectors = nil

	// An agent that used up its quota.
	limits := c.config.Limits
	c.config.Limits.AgentPerSecond, c.config.Limits.AgentBurst = 1, 1
	c.start()
	c.status(uuid.New().String())
	want(t, c.status(uuid.New().String()), 429, "rate_limited")
	want(t, c.call(getBody), 429, "rate_limited")
	want(t, c.renew(), 429, "rate_limited")
	c.config.Limits = limits

	// The database is gone.
	c.start()
	c.app.close()
	want(t, c.call(getBody), 503, "storage_unavailable")
	want(t, c.renew(), 503, "storage_unavailable")
	want(t, c.status(uuid.New().String()), 503, "storage_unavailable")
	for _, to := range manageContract.routes {
		if unreached[to.name()+" with 503"] == "" {
			body := ""
			if to.path == "/api/v1/session" {
				body = `{"reader_token":"` + c.secret(fileReaderToken) + `"}`
			}
			want(t, c.otto.do(to.method, parameter.ReplaceAllString(to.path, "p1"), body), 503, "storage_unavailable")
		}
	}

	// An installation without demo mode and without an identity provider.
	c.config.Mode, c.config.OIDC, c.config.MCP, c.config.Targets = modePilot, nil, nil, nil
	c.start()
	want(t, c.manage("POST", "/api/v1/session", `{"reader_token":"x"}`), 404, "not_found")
	want(t, c.manage("GET", "/auth/login", ""), 404, "not_found")
	want(t, c.manage("GET", "/auth/callback", ""), 404, "not_found")
}
