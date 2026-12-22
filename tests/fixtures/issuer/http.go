package issuer

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	maxForm     = 8 << 10
	maxOpaque   = 1 << 10 // state and nonce
	pageSources = "default-src 'none'; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
)

//go:embed page.html lab.css
var assets embed.FS

var (
	page             = template.Must(template.ParseFS(assets, "page.html"))
	challengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	verifierPattern  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

	// authorizeParameters survive from the authorization request to the form.
	authorizeParameters = []string{
		"response_type", "client_id", "redirect_uri", "scope", "state", "nonce", "code_challenge", "code_challenge_method",
		"response_mode", "prompt",
	}
)

type authorizationCode struct {
	clientID    string
	redirectURI string
	challenge   string
	nonce       string
	scope       string // The granted scope.
	subject     string
	authTime    time.Time
	expires     time.Time
}

type oauthError struct {
	status      int
	code        string
	description string
}

func (e *oauthError) Error() string { return e.code + ": " + e.description }

func refuse(code, description string) *oauthError {
	return &oauthError{http.StatusBadRequest, code, description}
}

// errUntrustedRedirect marks a request that must not be answered by redirect.
var errUntrustedRedirect = errors.New("unknown client or redirect URI")

// Handler returns the issuer's endpoints.
func (i *Issuer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", i.guard(EndpointDiscovery, i.metadata))
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", i.guard(EndpointDiscovery, i.metadata))
	mux.HandleFunc("GET /jwks", i.jwks)
	mux.HandleFunc("GET /authorize", i.guard(EndpointAuthorize, i.showAuthorize))
	mux.HandleFunc("POST /authorize", i.guard(EndpointAuthorize, i.postAuthorize))
	mux.HandleFunc("POST /token", i.guard(EndpointToken, i.token))
	mux.HandleFunc("GET /lab.css", func(w http.ResponseWriter, _ *http.Request) {
		css, _ := assets.ReadFile("lab.css")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(css)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "ok\n")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		out := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		mux.ServeHTTP(out, r)
		if r.Pattern == "GET /healthz" {
			return
		}
		// The query and the form can hold a state, a code or a verifier.
		i.log.LogAttrs(r.Context(), slog.LevelInfo, "issuer request",
			slog.String("route", r.Pattern), slog.Int("status", out.status), slog.Int64("took_us", time.Since(start).Microseconds()))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (i *Issuer) guard(e Endpoint, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if status, fail := i.takeFailure(e); fail {
			writeJSON(w, status, map[string]string{"error": "temporarily_unavailable"})
			return
		}
		next(w, r)
	}
}

func (i *Issuer) metadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         i.url,
		"authorization_endpoint":                         i.url + "/authorize",
		"token_endpoint":                                 i.url + "/token",
		"jwks_uri":                                       i.url + "/jwks",
		"scopes_supported":                               []string{"openid", "profile", ScopeToolsRead},
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []Grant{GrantAuthorizationCode, GrantClientCredentials},
		"token_endpoint_auth_methods_supported":          []string{"client_secret_basic"},
		"code_challenge_methods_supported":               []string{"S256"},
		"subject_types_supported":                        []string{"public"},
		"id_token_signing_alg_values_supported":          []string{"ES256"},
		"claims_supported":                               []string{"iss", "sub", "aud", "exp", "iat", "nonce", "name", "auth_time", "amr"},
		"authorization_response_iss_parameter_supported": true,
		"request_parameter_supported":                    false,
		"request_uri_parameter_supported":                false, // Discovery reads an absent value as true.
	})
}

func (i *Issuer) jwks(w http.ResponseWriter, _ *http.Request) {
	i.mu.Lock()
	i.jwksFetches++
	set := jose.JSONWebKeySet{}
	for _, k := range i.keys {
		set.Keys = append(set.Keys, k.public())
	}
	i.mu.Unlock()
	if status, fail := i.takeFailure(EndpointJWKS); fail {
		writeJSON(w, status, map[string]string{"error": "temporarily_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (i *Issuer) showAuthorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if err := i.checkAuthorize(query); err != nil {
		i.refuseAuthorize(w, r, query, err)
		return
	}
	type field struct{ Name, Value string }
	var hidden []field
	for _, name := range authorizeParameters {
		if query.Has(name) {
			hidden = append(hidden, field{name, query.Get(name)})
		}
	}
	i.mu.Lock()
	people := slices.Clone(i.people)
	i.mu.Unlock()
	i.render(w, http.StatusOK, query.Get("redirect_uri"), map[string]any{
		"Client": query.Get("client_id"), "Hidden": hidden, "People": people,
	})
}

func (i *Issuer) postAuthorize(w http.ResponseWriter, r *http.Request) {
	form, err := readForm(w, r)
	if err != nil {
		i.render(w, http.StatusBadRequest, "", map[string]any{"Problem": "The form could not be read."})
		return
	}
	target, err := i.approve(form, form.Get("subject"))
	if err != nil {
		i.refuseAuthorize(w, r, form, err)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// SignIn approves an authorization request as the given person without the HTML
// page. It returns the callback URL with the code, exactly as a browser would
// receive it. Refused requests return an error. So does a URL that would lead a
// browser elsewhere. SetFailure counts one call as one request.
func (i *Issuer) SignIn(authorizationURL, subject string) (string, error) {
	endpoint, _, _ := strings.Cut(authorizationURL, "?")
	u, err := url.Parse(authorizationURL)
	if err != nil || endpoint != i.url+"/authorize" {
		return "", errors.New("issuer: not an authorization URL of this issuer")
	}
	if status, fail := i.takeFailure(EndpointAuthorize); fail {
		return "", fmt.Errorf("issuer: the authorization endpoint answered %d", status)
	}
	return i.approve(u.Query(), subject)
}

func (i *Issuer) approve(params url.Values, subject string) (string, error) {
	if err := i.checkAuthorize(params); err != nil {
		return "", err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if len(params["subject"]) > 1 || i.person(subject) == nil {
		return "", refuse("invalid_request", "choose one of the listed people")
	}
	now := i.now()
	for digest, code := range i.codes {
		if !now.Before(code.expires) {
			delete(i.codes, digest)
		}
	}
	if len(i.codes) >= maxOutstandingCode {
		return "", refuse("temporarily_unavailable", "too many outstanding codes")
	}
	code := randomToken()
	i.codes[sha256.Sum256([]byte(code))] = authorizationCode{
		clientID:    params.Get("client_id"),
		redirectURI: params.Get("redirect_uri"),
		challenge:   params.Get("code_challenge"),
		nonce:       params.Get("nonce"),
		scope:       grantedScope(params.Get("scope")),
		subject:     subject,
		authTime:    now,
		expires:     now.Add(defaultCodeTTL),
	}
	return i.callback(params, url.Values{"code": {code}}), nil
}

// grantedScope returns the part of a requested scope that people can grant.
// OpenID Connect ignores the rest. checkAuthorize requires openid.
func grantedScope(requested string) string {
	if slices.Contains(strings.Fields(requested), "profile") {
		return "openid profile"
	}
	return "openid"
}

// callback adds the response, the state and the RFC 9207 issuer to the redirect
// URI. The caller has verified that URI.
func (i *Issuer) callback(params, response url.Values) string {
	if params.Has("state") {
		response.Set("state", params.Get("state"))
	}
	response.Set("iss", i.url)
	target := params.Get("redirect_uri")
	separator := "?"
	if strings.Contains(target, "?") {
		separator = "&"
	}
	return target + separator + response.Encode()
}

// checkAuthorize validates an authorization request. It verifies the redirect
// URI first, because only a registered one may receive an error.
func (i *Issuer) checkAuthorize(params url.Values) error {
	client, ok := i.clients[params.Get("client_id")]
	if !ok || len(params["client_id"]) != 1 || len(params["redirect_uri"]) != 1 ||
		!slices.Contains(client.RedirectURIs, params.Get("redirect_uri")) {
		return errUntrustedRedirect
	}
	for _, name := range authorizeParameters {
		if len(params[name]) > 1 {
			return refuse("invalid_request", "a parameter is repeated")
		}
	}
	switch {
	case params.Has("request"):
		return refuse("request_not_supported", "request objects are not supported")
	case params.Has("request_uri"):
		return refuse("request_uri_not_supported", "request objects are not supported")
	case params.Has("response_mode") && params.Get("response_mode") != "query":
		return refuse("invalid_request", "only the query response mode is supported")
	case !params.Has("response_type"):
		return refuse("invalid_request", "response_type is missing")
	case params.Get("response_type") != "code":
		return refuse("unsupported_response_type", "only the code flow is supported")
	case !slices.Contains(strings.Fields(params.Get("scope")), "openid"):
		return refuse("invalid_scope", "the openid scope is required")
	case params.Get("code_challenge_method") != "S256":
		return refuse("invalid_request", "code_challenge_method must be S256")
	case !challengePattern.MatchString(params.Get("code_challenge")):
		return refuse("invalid_request", "code_challenge is missing or malformed")
	case len(params.Get("state")) > maxOpaque || len(params.Get("nonce")) > maxOpaque:
		return refuse("invalid_request", "state or nonce is too long")
	case slices.Contains(strings.Fields(params.Get("prompt")), "none"):
		return refuse("login_required", "there are no sessions here, so a person has to choose an account")
	}
	return nil
}

func (i *Issuer) refuseAuthorize(w http.ResponseWriter, r *http.Request, params url.Values, err error) {
	refusal, ok := errors.AsType[*oauthError](err)
	if !ok {
		i.render(w, http.StatusBadRequest, "", map[string]any{
			"Problem": "The client or its redirect URI is not registered here. Nothing was sent to it.",
		})
		return
	}
	http.Redirect(w, r, i.callback(params, url.Values{
		"error": {refusal.code}, "error_description": {refusal.description},
	}), http.StatusSeeOther)
}

// render writes the only HTML page. Browsers apply form-action to redirects
// after a form too, so the policy has to name the origin of the callback.
func (i *Issuer) render(w http.ResponseWriter, status int, redirectURI string, data map[string]any) {
	policy := pageSources
	if u, err := url.Parse(redirectURI); err == nil && redirectURI != "" {
		policy += " " + u.Scheme + "://" + u.Host
	}
	var body bytes.Buffer
	if err := page.Execute(&body, data); err != nil {
		http.Error(w, "The page could not be rendered.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	body.WriteTo(w)
}

func (i *Issuer) token(w http.ResponseWriter, r *http.Request) {
	response, err := i.exchange(w, r)
	if err != nil {
		refusal, ok := errors.AsType[*oauthError](err)
		if !ok {
			i.log.LogAttrs(r.Context(), slog.LevelError, "token request failed", slog.String("error", err.Error()))
			refusal = &oauthError{http.StatusInternalServerError, "server_error", "the token could not be issued"}
		}
		if refusal.status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="lab-issuer"`)
		}
		writeJSON(w, refusal.status, map[string]string{"error": refusal.code, "error_description": refusal.description})
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (i *Issuer) exchange(w http.ResponseWriter, r *http.Request) (map[string]any, error) {
	form, err := readForm(w, r)
	if err != nil {
		return nil, refuse("invalid_request", "send one URL-encoded form and no query")
	}
	client, err := i.authenticate(r, form)
	if err != nil {
		return nil, err
	}
	for name, values := range form {
		if len(values) > 1 && name != "resource" {
			return nil, refuse("invalid_request", "a parameter is repeated")
		}
	}
	grant := Grant(form.Get("grant_type"))
	switch {
	case grant == "":
		return nil, refuse("invalid_request", "grant_type is missing")
	case grant != GrantAuthorizationCode && grant != GrantClientCredentials:
		return nil, refuse("unsupported_grant_type", "use authorization_code or client_credentials")
	case grant != client.Grant:
		return nil, refuse("unauthorized_client", "this client may not use the grant")
	case grant == GrantAuthorizationCode:
		return i.redeem(client.ID, form)
	default:
		return i.issueAccess(client.ID, form)
	}
}

// authenticate accepts client_secret_basic only. RFC 6749 form-encodes both
// parts before the Basic encoding.
func (i *Issuer) authenticate(r *http.Request, form url.Values) (registeredClient, error) {
	denied := &oauthError{http.StatusUnauthorized, "invalid_client", "use client_secret_basic with a registered client"}
	if form.Has("client_secret") || form.Has("client_assertion") {
		return registeredClient{}, denied
	}
	rawID, rawSecret, ok := r.BasicAuth()
	if !ok || len(r.Header.Values("Authorization")) != 1 {
		return registeredClient{}, denied
	}
	id, idErr := url.QueryUnescape(rawID)
	secret, secretErr := url.QueryUnescape(rawSecret)
	client, known := i.clients[id] // An unknown client compares with a zero digest.
	digest := sha256.Sum256([]byte(secret))
	matches := subtle.ConstantTimeCompare(digest[:], client.digest[:]) == 1
	if idErr != nil || secretErr != nil || !known || !matches {
		return registeredClient{}, denied
	}
	if form.Has("client_id") && form.Get("client_id") != id {
		return registeredClient{}, refuse("invalid_request", "client_id does not match the credentials")
	}
	return client, nil
}

// redeem exchanges a code. Any attempt by its own client uses the code up, so a
// guessed verifier cannot be tried twice.
func (i *Issuer) redeem(clientID string, form url.Values) (map[string]any, error) {
	invalid := refuse("invalid_grant", "the code is unknown, used, expired or bound to other values")
	digest := sha256.Sum256([]byte(form.Get("code")))
	i.mu.Lock()
	code, ok := i.codes[digest]
	if !ok || code.clientID != clientID {
		i.mu.Unlock()
		return nil, invalid
	}
	delete(i.codes, digest)
	person := *i.person(code.subject)
	var distortion MintOptions
	if i.idOverride != nil {
		distortion = *i.idOverride
	}
	i.mu.Unlock()

	verifier := form.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if !i.now().Before(code.expires) || form.Get("redirect_uri") != code.redirectURI ||
		!verifierPattern.MatchString(verifier) || subtle.ConstantTimeCompare([]byte(challenge), []byte(code.challenge)) != 1 {
		return nil, invalid
	}
	idToken, err := i.mint("JWT", i.idClaims(person, clientID, code.nonce, code.scope, code.authTime), distortion)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		// OAuth requires an access token. This one is random and opens nothing.
		"access_token": "lab-unused-" + randomToken(),
		"token_type":   "Bearer",
		"expires_in":   int64(i.accessTTL / time.Second),
		"id_token":     idToken,
		"scope":        code.scope,
	}, nil
}

func (i *Issuer) issueAccess(clientID string, form url.Values) (map[string]any, error) {
	resources := form["resource"]
	if len(resources) != 1 || !slices.Contains(i.resources, resources[0]) {
		return nil, refuse("invalid_target", "send exactly one known resource")
	}
	if form.Has("scope") && form.Get("scope") != ScopeToolsRead {
		return nil, refuse("invalid_scope", "only "+ScopeToolsRead+" is available")
	}
	token, err := i.mint("at+jwt", i.accessClaims(clientID, resources[0]), MintOptions{})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"access_token": token,
		"token_type":   "Bearer",
		"expires_in":   int64(i.accessTTL / time.Second),
		"scope":        ScopeToolsRead,
	}, nil
}

// readForm returns the body parameters only. Codes and secrets never belong in
// a URL, so any query string is an error.
func readForm(w http.ResponseWriter, r *http.Request) (url.Values, error) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
		return nil, errors.New("not a plain form")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	return r.PostForm, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		http.Error(w, `{"error":"server_error"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(body)
}

func randomToken() string {
	var b [32]byte
	rand.Read(b[:]) // Never returns an error; it stops the process instead.
	return base64.RawURLEncoding.EncodeToString(b[:])
}
