// Package mcp serves one read tool over the Model Context Protocol, revision
// 2026-07-28, as a stateless Streamable HTTP endpoint. It decodes and maps, and
// leaves every decision to enforcement.
package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/enforce"
	"github.com/Bol-F/Aegis/internal/gateway"
	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
)

const (
	// Path is the endpoint and MetadataPath its RFC 9728 description.
	Path         = "/mcp"
	MetadataPath = "/.well-known/oauth-protected-resource" + Path
	// Version is the only supported protocol revision.
	Version = "2026-07-28"
	// Scope covers every tool of this endpoint.
	Scope = "tools:read"

	maxDepth  = 32
	keyPrefix = "io.modelcontextprotocol/"
)

// JSON-RPC and MCP error codes.
const (
	codeParse       = -32700
	codeInvalid     = -32600
	codeMethod      = -32601
	codeParams      = -32602
	codeUnavailable = -32603
	codeHeader      = -32020
	codeVersion     = -32022
)

// Config describes the endpoint. Every value comes from the operator.
type Config struct {
	// Resource is the exact URL that clients use.
	Resource string
	Issuer   string
	// Integration is the one integration behind the tools.
	Integration string
	// Origins are the accepted browser origins. Usually there are none.
	Origins []string
	// AuthDeadline bounds token verification.
	AuthDeadline time.Duration
	// Checks bounds how many tokens are verified at once. A check can wait for
	// the issuer and must not use up the capacity of the local tokens.
	Checks int
	// Server is the version shown to clients.
	Server string
}

// Authenticator verifies access tokens.
type Authenticator interface {
	Authenticate(ctx context.Context, bearer string) (model.Caller, error)
}

// Enforcer decides requests.
type Enforcer interface {
	Submit(ctx context.Context, caller model.Caller, req enforce.Request) enforce.Result
	Reject(ctx context.Context, caller model.Caller, request uuid.UUID, code string)
	Allowed(ctx context.Context, caller model.Caller, integration string, tools []ports.Tool) ([]ports.Tool, error)
}

// Limiter shares the quota and the concurrency limit of the agent listener.
type Limiter interface {
	Allow(agent uuid.UUID) bool
	Slot() (release func(), ok bool)
}

// Server is the MCP endpoint.
type Server struct {
	cfg       Config
	auth      Authenticator
	enforce   Enforcer
	limits    Limiter
	metrics   *telemetry.Metrics
	tools     []ports.Tool
	metadata  []byte
	challenge string
	checks    chan struct{}
}

var _ Limiter = (*gateway.Gateway)(nil)

// New returns the endpoint. It exposes only tools that read and that a policy
// may allow directly.
func New(cfg Config, auth Authenticator, enforcer Enforcer, limits Limiter, catalog ports.Catalog, metrics *telemetry.Metrics) (*Server, error) {
	u, err := url.Parse(cfg.Resource)
	if err != nil || u.Host == "" || u.Path != Path || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the MCP resource must be an absolute URL that ends with %s", Path)
	}
	s := &Server{cfg: cfg, auth: auth, enforce: enforcer, limits: limits, metrics: metrics, checks: make(chan struct{}, cfg.Checks)}
	for _, t := range catalog.Tools() {
		if Exposed(t) {
			s.tools = append(s.tools, t)
		}
	}
	s.metadata, err = json.Marshal(struct {
		Resource  string   `json:"resource"`
		Servers   []string `json:"authorization_servers"`
		Scopes    []string `json:"scopes_supported"`
		Methods   []string `json:"bearer_methods_supported"`
		ShownName string   `json:"resource_name"`
	}{cfg.Resource, []string{cfg.Issuer}, []string{Scope}, []string{"header"}, "Aegis tools"})
	s.challenge = fmt.Sprintf(`Bearer resource_metadata=%q, scope=%q`, u.Scheme+"://"+u.Host+MetadataPath, Scope)
	return s, err
}

// Exposed reports whether the endpoint can offer a tool.
func Exposed(t ports.Tool) bool { return t.Effect == model.Read && t.MinimumDecision == model.Allow }

// ToolNames lists the exposed tools.
func (s *Server) ToolNames() []string {
	var out []string
	for _, t := range s.tools {
		out = append(out, t.Name)
	}
	return out
}

// Register adds the endpoint and its metadata.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc(Path, s.serve)
	mux.HandleFunc("GET "+MetadataPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(s.metadata)
	})
}

// failure is a JSON-RPC error with its HTTP status. Texts are fixed.
type failure struct {
	status  int
	code    int
	message string
	data    any
}

func bad(code int, message string) *failure {
	return &failure{status: http.StatusBadRequest, code: code, message: message}
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitzero"`
}

type response struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id,omitzero"`
	Result  any            `json:"result,omitzero"`
	Error   *rpcError      `json:"error,omitzero"`
}

func reply(w http.ResponseWriter, status int, body response) {
	body.Version = "2.0"
	data, err := json.Marshal(body, json.Deterministic(true))
	if err != nil {
		status, data = http.StatusInternalServerError, []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"Internal error"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func fail(w http.ResponseWriter, id jsontext.Value, f *failure) {
	reply(w, f.status, response{ID: id, Error: &rpcError{f.code, f.message, f.data}})
}

func empty(w http.ResponseWriter, status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
}

// unavailable answers when no decision was stored. It must not look like one.
func unavailable(w http.ResponseWriter, id jsontext.Value) {
	fail(w, id, &failure{status: http.StatusServiceUnavailable, code: codeUnavailable, message: "Service unavailable"})
}

// serve applies the checks in the documented order and stops at the first one
// that fails.
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if origins := r.Header.Values("Origin"); len(origins) > 1 || (len(origins) == 1 && !slices.Contains(s.cfg.Origins, origins[0])) {
		fail(w, nil, &failure{status: http.StatusForbidden, code: codeInvalid, message: "Origin is not allowed"})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		empty(w, http.StatusMethodNotAllowed)
		return
	}
	if err := wire.CheckJSON(r, gateway.BodyLimit); err != nil {
		s.refuseBody(w, err)
		return
	}
	caller, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if !s.limits.Allow(caller.AgentID) {
		w.Header().Set("Retry-After", "1")
		fail(w, nil, &failure{status: http.StatusTooManyRequests, code: codeUnavailable, message: "Too many requests"})
		return
	}
	// Only a known client within its quota may make the server wait for a body.
	body, err := wire.ReadJSON(w, r, gateway.BodyLimit)
	if err != nil {
		s.refuseBody(w, err)
		return
	}
	release, ok := s.limits.Slot()
	if !ok {
		fail(w, nil, &failure{status: http.StatusServiceUnavailable, code: codeUnavailable, message: "Too many concurrent requests"})
		return
	}
	defer release()
	if !accepts(r) {
		fail(w, nil, &failure{status: http.StatusNotAcceptable, code: codeInvalid, message: "Accept must list application/json and text/event-stream"})
		return
	}
	in, f := parse(body)
	if f != nil {
		s.enforce.Reject(r.Context(), caller, wire.RequestID(r.Context()), rejection(f))
		fail(w, in.ID, f)
		return
	}
	if in.ID == nil {
		// Aegis has nothing to cancel: the ID in a cancellation is only the
		// client's own number. The dispatch deadline ends every call.
		empty(w, http.StatusAccepted)
		return
	}
	params, f := s.check(r, in)
	if f != nil {
		s.enforce.Reject(r.Context(), caller, wire.RequestID(r.Context()), rejection(f))
		fail(w, in.ID, f)
		return
	}
	switch in.Method {
	case "server/discover":
		reply(w, http.StatusOK, response{ID: in.ID, Result: s.discover()})
	case "tools/list":
		s.list(w, r, caller, in.ID)
	default:
		s.call(w, r, caller, in.ID, params, started)
	}
}

func (s *Server) refuseBody(w http.ResponseWriter, err error) {
	s.metrics.Count(telemetry.BodyRefused)
	switch {
	case errors.Is(err, wire.ErrTooLarge):
		fail(w, nil, &failure{status: http.StatusRequestEntityTooLarge, code: codeInvalid, message: "Request body is too large"})
	case errors.Is(err, wire.ErrMediaType):
		fail(w, nil, &failure{status: http.StatusUnsupportedMediaType, code: codeInvalid, message: "Content-Type must be application/json"})
	default:
		fail(w, nil, bad(codeParse, "Parse error"))
	}
}

// rejection is the validation code that enters the evidence.
func rejection(f *failure) string {
	switch {
	case f.message == unknownTool:
		return strict.UnknownTool
	case f.message == duplicateKey:
		return strict.DuplicateKey
	case f.code == codeParse:
		return strict.MalformedJSON
	}
	return strict.InvalidValue
}

// authenticate answers the request itself when it returns false. It never says
// which check a token failed.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (model.Caller, bool) {
	refuse := func(status int, code string) (model.Caller, bool) {
		challenge := s.challenge
		if code != "" {
			challenge += fmt.Sprintf(`, error=%q`, code)
		}
		w.Header().Set("WWW-Authenticate", challenge)
		empty(w, status)
		return model.Caller{}, false
	}
	values := r.Header.Values("Authorization")
	token := wire.Bearer(r)
	if token == "" {
		s.metrics.Count(telemetry.Unauthenticated)
		presented := slices.ContainsFunc(values, func(v string) bool { return len(v) > 6 && strings.EqualFold(v[:7], "bearer ") })
		if presented {
			return refuse(http.StatusUnauthorized, "invalid_token")
		}
		return refuse(http.StatusUnauthorized, "")
	}
	select {
	case s.checks <- struct{}{}:
		defer func() { <-s.checks }()
	default:
		s.metrics.Count(telemetry.Overloaded)
		unavailable(w, nil)
		return model.Caller{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.AuthDeadline)
	defer cancel()
	caller, err := s.auth.Authenticate(ctx, token)
	switch {
	case err == nil:
		return caller, true
	case errors.Is(err, identity.ErrUnauthenticated):
		s.metrics.Count(telemetry.Unauthenticated)
		return refuse(http.StatusUnauthorized, "invalid_token")
	case errors.Is(err, identity.ErrScope):
		s.metrics.Count(telemetry.Unauthenticated)
		return refuse(http.StatusForbidden, "insufficient_scope")
	case errors.Is(err, identity.ErrUnverifiable):
		s.metrics.Count(telemetry.TokenUnverifiable)
	case errors.Is(err, ports.ErrBusy):
		s.metrics.Count(telemetry.Overloaded)
	default:
		wire.StorageFailed(r.Context(), s.metrics)
	}
	unavailable(w, nil)
	return model.Caller{}, false
}

// accepts reports whether the client takes both response forms.
func accepts(r *http.Request) bool {
	covered := map[string]bool{}
	for part := range strings.SplitSeq(strings.Join(r.Header.Values("Accept"), ","), ",") {
		kind, params, err := mime.ParseMediaType(part)
		if err != nil {
			continue
		}
		if q, given := params["q"]; given {
			if v, err := strconv.ParseFloat(q, 64); err != nil || v <= 0 {
				continue
			}
		}
		for _, form := range []string{"application/json", "text/event-stream"} {
			family, _, _ := strings.Cut(form, "/")
			if kind == form || kind == "*/*" || kind == family+"/*" {
				covered[form] = true
			}
		}
	}
	return len(covered) == 2
}

const (
	duplicateKey = "Duplicate object key"
	unknownTool  = "Unknown tool"
)

// message is one JSON-RPC request or notification. ID is nil for the latter.
type message struct {
	ID     jsontext.Value
	Method string
	Params jsontext.Value
}

// parse reads the envelope. The returned message carries the ID as soon as it
// is known to be valid, so that an error can repeat it.
func parse(body []byte) (message, *failure) {
	var out message
	if err := strict.Check(body, maxDepth); err != nil {
		switch strict.Code(err) {
		case strict.DuplicateKey:
			return out, bad(codeInvalid, duplicateKey)
		case strict.MalformedJSON:
			return out, bad(codeParse, "Parse error")
		}
		return out, bad(codeInvalid, "Invalid request")
	}
	fields, ok := members(body)
	if !ok {
		return out, bad(codeInvalid, "The body must be one JSON-RPC message")
	}
	if id, given := fields["id"]; given {
		if id.Kind() != '"' && (id.Kind() != '0' || strings.ContainsAny(string(id), ".eE")) {
			return out, bad(codeInvalid, "id must be a string or an integer")
		}
		out.ID = id
	}
	for name := range fields {
		if name != "jsonrpc" && name != "id" && name != "method" && name != "params" {
			return out, bad(codeInvalid, "Invalid request")
		}
	}
	var version string
	if !text(fields["jsonrpc"], &version) || version != "2.0" || !text(fields["method"], &out.Method) || out.Method == "" {
		return out, bad(codeInvalid, "Invalid request")
	}
	out.Params = fields["params"]
	if out.ID == nil && !strings.HasPrefix(out.Method, "notifications/") {
		return out, bad(codeInvalid, "A request needs an id")
	}
	return out, nil
}

func text(v jsontext.Value, to *string) bool {
	return v != nil && v.Kind() == '"' && json.Unmarshal(v, to) == nil
}

// members decodes one JSON object.
func members(v jsontext.Value) (map[string]jsontext.Value, bool) {
	var out map[string]jsontext.Value
	if v == nil || v.Kind() != '{' || json.Unmarshal(v, &out) != nil {
		return nil, false
	}
	return out, true
}

func missingMeta(name string) *failure {
	return bad(codeParams, "Missing or invalid _meta field "+keyPrefix+name)
}

func unsupported(requested string) *failure {
	// The value goes back to the client only. Keep it short.
	if len(requested) > 32 {
		requested = requested[:32]
	}
	f := bad(codeVersion, "Unsupported protocol version")
	f.data = map[string]any{"supported": []string{Version}, "requested": strings.ToValidUTF8(requested, "?")}
	return f
}

// check compares the headers with the body, so an intermediary that routes by
// header and Aegis see the same request.
func (s *Server) check(r *http.Request, in message) (map[string]jsontext.Value, *failure) {
	named, ok := single(r, "Mcp-Protocol-Version")
	if !ok || named == "" {
		return nil, bad(codeHeader, "MCP-Protocol-Version header is required. Supported versions: "+Version)
	}
	params, _ := members(in.Params)
	meta, _ := members(params["_meta"])
	var version string
	if !text(meta[keyPrefix+"protocolVersion"], &version) {
		if named != Version {
			return nil, unsupported(named)
		}
		return nil, missingMeta("protocolVersion")
	}
	if version != named {
		return nil, bad(codeHeader, "MCP-Protocol-Version header does not match _meta")
	}
	if version != Version {
		return nil, unsupported(version)
	}
	if method, ok := single(r, "Mcp-Method"); !ok || method != in.Method {
		return nil, bad(codeHeader, "Mcp-Method header is missing or does not match the body")
	}
	if _, ok := members(meta[keyPrefix+"clientCapabilities"]); !ok {
		return nil, missingMeta("clientCapabilities")
	}
	if info, given := meta[keyPrefix+"clientInfo"]; given {
		var name, version string
		fields, ok := members(info)
		if !ok || !text(fields["name"], &name) || !text(fields["version"], &version) {
			return nil, missingMeta("clientInfo")
		}
	}
	known := map[string][]string{"server/discover": {"_meta"}, "tools/list": {"_meta", "cursor"}, "tools/call": {"_meta", "name", "arguments"}}[in.Method]
	if known == nil {
		return nil, &failure{status: http.StatusNotFound, code: codeMethod, message: "Method not found"}
	}
	for name := range params {
		if !slices.Contains(known, name) {
			return nil, bad(codeParams, "Unknown params member")
		}
	}
	if _, given := params["cursor"]; given {
		return nil, bad(codeParams, "Invalid cursor") // One page holds every tool.
	}
	if in.Method == "tools/call" {
		var name string
		if !text(params["name"], &name) {
			return nil, bad(codeParams, "Invalid params for tools/call: name must be a string")
		}
		if header, ok := single(r, "Mcp-Name"); !ok || decodeName(header) != name {
			return nil, bad(codeHeader, "Mcp-Name header is missing or does not match the body")
		}
		if args, given := params["arguments"]; given && args.Kind() != '{' {
			return nil, bad(codeParams, "Invalid params for tools/call: arguments must be an object")
		}
		if _, ok := s.tool(name); !ok {
			return nil, bad(codeParams, unknownTool)
		}
	}
	return params, nil
}

// single returns a header that must appear exactly once.
func single(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) != 1 {
		return "", false
	}
	return strings.Trim(values[0], " \t"), true
}

// decodeName reverses the encoding for names that a header cannot carry. An
// invalid encoding matches no tool.
func decodeName(v string) string {
	inner, ok := strings.CutPrefix(v, "=?base64?")
	if !ok {
		return v
	}
	if inner, ok = strings.CutSuffix(inner, "?="); !ok {
		return v
	}
	name, err := base64.StdEncoding.DecodeString(inner)
	if err != nil {
		return ""
	}
	return string(name)
}

func (s *Server) tool(name string) (ports.Tool, bool) {
	for _, t := range s.tools {
		if t.Name == name {
			return t, true
		}
	}
	return ports.Tool{}, false
}

func (s *Server) about() map[string]any {
	return map[string]any{keyPrefix + "serverInfo": map[string]string{"name": "aegis", "version": s.cfg.Server}}
}

func (s *Server) discover() any {
	return struct {
		Type         string         `json:"resultType"`
		Versions     []string       `json:"supportedVersions"`
		Capabilities map[string]any `json:"capabilities"`
		TTL          int            `json:"ttlMs"`
		Cache        string         `json:"cacheScope"`
		Meta         map[string]any `json:"_meta"`
	}{"complete", []string{Version}, map[string]any{"tools": map[string]any{}, "extensions": map[string]any{keyPrefix + "oauth-client-credentials": map[string]any{}}}, 300_000, "private", s.about()}
}

type toolBody struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Input       jsontext.Value  `json:"inputSchema"`
	Output      jsontext.Value  `json:"outputSchema"`
	Hints       map[string]bool `json:"annotations"`
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, caller model.Caller, id jsontext.Value) {
	allowed, err := s.enforce.Allowed(r.Context(), caller, s.cfg.Integration, s.tools)
	if err != nil {
		wire.StorageFailed(r.Context(), s.metrics)
		unavailable(w, id)
		return
	}
	tools := []toolBody{}
	for _, t := range allowed {
		tools = append(tools, toolBody{t.Name, t.Title, t.Description, t.InputSchema, t.OutputSchema, map[string]bool{"readOnlyHint": true, "openWorldHint": t.OpenWorld}})
	}
	// A list must not outlive a change of permissions, so clients keep none.
	reply(w, http.StatusOK, response{ID: id, Result: struct {
		Type  string         `json:"resultType"`
		Tools []toolBody     `json:"tools"`
		TTL   int            `json:"ttlMs"`
		Cache string         `json:"cacheScope"`
		Meta  map[string]any `json:"_meta"`
	}{"complete", tools, 0, "private", s.about()}})
}

type contentBody struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// answer writes a tool result. Policy denials and target failures are results
// and not HTTP errors, because clients treat 403 as a reason to fetch another
// token and to send the call again.
func (s *Server) answer(w http.ResponseWriter, id jsontext.Value, content string, structured map[string]any) {
	reply(w, http.StatusOK, response{ID: id, Result: struct {
		Type       string         `json:"resultType"`
		Content    []contentBody  `json:"content"`
		Structured map[string]any `json:"structuredContent,omitempty"`
		IsError    bool           `json:"isError"`
		Meta       map[string]any `json:"_meta"`
	}{"complete", []contentBody{{"text", content}}, structured, structured == nil, s.about()}})
}

func (s *Server) call(w http.ResponseWriter, r *http.Request, caller model.Caller, id jsontext.Value, params map[string]jsontext.Value, started time.Time) {
	var name string
	text(params["name"], &name)
	tool, _ := s.tool(name)
	raw := []byte(params["arguments"])
	if raw == nil {
		raw = []byte(`{}`)
	}
	args, err := tool.Decode(raw)
	if err != nil {
		s.enforce.Reject(r.Context(), caller, wire.RequestID(r.Context()), strict.Code(err))
		s.answer(w, id, "invalid_arguments: The arguments do not match the input schema.", nil)
		return
	}
	// A JSON-RPC ID only pairs a response with its request, so it is no retry
	// key. Repeating a read is harmless.
	res := s.enforce.Submit(r.Context(), caller, enforce.Request{RequestID: wire.RequestID(r.Context()), RetryKey: uuid.New(),
		IntegrationSlug: s.cfg.Integration, Tool: tool, Args: args, NoReview: true})
	defer func() { s.metrics.Observe(time.Since(started), res.Target) }()
	switch c := res.Call; {
	case c == nil && res.Reason == model.ReasonUnauthenticated:
		// The binding was revoked after the token was checked.
		w.Header().Set("WWW-Authenticate", s.challenge+`, error="invalid_token"`)
		empty(w, http.StatusUnauthorized)
	case c == nil || c.State == model.StateDispatching:
		unavailable(w, id)
	case c.State == model.StateSucceeded:
		content, err := json.Marshal(res.Output, json.Deterministic(true))
		if err != nil || res.Output == nil {
			unavailable(w, id)
			return
		}
		s.answer(w, id, string(content), res.Output)
	case c.State == model.StateDenied && c.Reason == model.ReasonResourceNotListed:
		s.answer(w, id, string(c.Reason)+": The operator did not list this object.", nil)
	case c.State == model.StateDenied:
		s.answer(w, id, string(c.Reason)+": Denied by policy.", nil)
	default:
		s.answer(w, id, string(c.Reason)+": The target gave no usable answer.", nil)
	}
}
