package issuer

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	consoleSecret  = "synthetic-console-secret"
	readerSecret   = "synthetic+reader%secret/&="
	strangerSecret = "synthetic-stranger-secret"
	redirectURI    = "http://127.0.0.1:8081/auth/callback"
	resource       = "https://aegis.test/mcp"
	verifier       = "synthetic-verifier-0123456789-0123456789-0123456789"
)

type clock struct{ offset atomic.Int64 }

func (c *clock) now() time.Time          { return time.Now().Add(time.Duration(c.offset.Load())) }
func (c *clock) advance(d time.Duration) { c.offset.Add(int64(d)) }

type lab struct {
	*Issuer
	srv    *httptest.Server
	client *http.Client
	clock  *clock
	logs   *strings.Builder
	logMu  *sync.Mutex
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func start(t *testing.T, useTLS bool) *lab {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	scheme := "http://"
	if useTLS {
		scheme = "https://"
	}
	l := &lab{srv: srv, clock: &clock{}, logs: &strings.Builder{}, logMu: &sync.Mutex{}}
	iss, err := New(Options{
		IssuerURL: scheme + srv.Listener.Addr().String(),
		Clients: []Client{
			ConsoleClient(consoleSecret, redirectURI, redirectURI+"?mode=lab"),
			MachineClient(ReaderClientID, readerSecret),
			MachineClient(StrangerClientID, strangerSecret),
		},
		Resources: []string{resource, "https://other.test/mcp"},
		Now:       l.clock.now,
		Logger:    slog.New(slog.NewJSONHandler(lockedWriter{l.logMu, l.logs}, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Issuer = iss
	srv.Config.Handler = iss.Handler()
	if useTLS {
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)
	l.client = srv.Client()
	l.client.Timeout = 10 * time.Second
	l.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return l
}

func challenge(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func authorizeParams() url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {ConsoleClientID}, "redirect_uri": {redirectURI},
		"scope": {"openid profile"}, "state": {"state-1"}, "nonce": {"nonce-1"},
		"code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"},
	}
}

func changed(base url.Values, name string, values ...string) url.Values {
	out := maps.Clone(base)
	if len(values) == 0 {
		delete(out, name)
	} else {
		out[name] = values
	}
	return out
}

func (l *lab) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	res, err := l.client.Get(l.srv.URL + path)
	return finish(t, res, err)
}

func (l *lab) post(t *testing.T, path string, form url.Values, id, secret string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest("POST", l.srv.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if id != "" {
		req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	}
	res, err := l.client.Do(req)
	return finish(t, res, err)
}

func finish(t *testing.T, res *http.Response, err error) (*http.Response, string) {
	t.Helper()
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

// signIn returns a fresh code through the HTML form.
func (l *lab) signIn(t *testing.T, subject string) string {
	t.Helper()
	res, body := l.post(t, "/authorize", changed(authorizeParams(), "subject", subject), "", "")
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	target, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := target.Query()
	if !strings.HasPrefix(target.String(), redirectURI+"?") || q.Get("state") != "state-1" || q.Get("iss") != l.srv.URL || q.Get("code") == "" {
		t.Fatalf("unexpected callback to %s with %d parameters", target.Host, len(q))
	}
	return q.Get("code")
}

func codeForm(code string) url.Values {
	return url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI}, "code_verifier": {verifier},
	}
}

func decode(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	return out
}

// verify checks a token with go-jose against the published keys only.
func (l *lab) verify(t *testing.T, token string) (header jose.Header, claims map[string]any, err error) {
	t.Helper()
	jws, err := jose.ParseSignedCompact(token, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		return jose.Header{}, nil, err
	}
	res, body := l.get(t, "/jwks")
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	var set jose.JSONWebKeySet
	if err := json.Unmarshal([]byte(body), &set); err != nil {
		t.Fatal(err)
	}
	header = jws.Signatures[0].Protected
	keys := set.Key(header.KeyID)
	if len(keys) != 1 {
		return header, nil, jose.ErrCryptoFailure
	}
	payload, err := jws.Verify(keys[0])
	if err != nil {
		return header, nil, err
	}
	return header, decode(t, string(payload)), nil
}

func TestNewRejectsUnsafeOptions(t *testing.T) {
	ok := Options{IssuerURL: "http://127.0.0.1:9000"}
	for name, change := range map[string]func(*Options){
		"no issuer":           func(o *Options) { o.IssuerURL = "" },
		"trailing slash":      func(o *Options) { o.IssuerURL += "/" },
		"path":                func(o *Options) { o.IssuerURL += "/realm" },
		"query":               func(o *Options) { o.IssuerURL += "?x" },
		"other scheme":        func(o *Options) { o.IssuerURL = "ftp://127.0.0.1" },
		"short secret":        func(o *Options) { o.Clients = []Client{MachineClient("a", "short")} },
		"repeated client":     func(o *Options) { c := MachineClient("a", readerSecret); o.Clients = []Client{c, c} },
		"no redirect URI":     func(o *Options) { o.Clients = []Client{ConsoleClient(consoleSecret)} },
		"relative redirect":   func(o *Options) { o.Clients = []Client{ConsoleClient(consoleSecret, "/callback")} },
		"unknown grant":       func(o *Options) { o.Clients = []Client{{ID: "a", Secret: readerSecret, Grant: "password"}} },
		"resource fragment":   func(o *Options) { o.Resources = []string{resource + "#part"} },
		"relative resource":   func(o *Options) { o.Resources = []string{"mcp"} },
		"negative lifetime":   func(o *Options) { o.AccessTTL = -1 },
		"person without name": func(o *Options) { o.People = []Person{{Subject: "a"}} },
		"repeated person":     func(o *Options) { o.People = []Person{{Subject: "a", Name: "A"}, {Subject: "a", Name: "B"}} },
	} {
		t.Run(name, func(t *testing.T) {
			opts := ok
			change(&opts)
			if _, err := New(opts); err == nil {
				t.Fatal("New accepted the options")
			}
		})
	}
	if _, err := New(ok); err != nil {
		t.Fatal(err)
	}
}

func TestMetadata(t *testing.T) {
	l := start(t, true)
	_, oidc := l.get(t, "/.well-known/openid-configuration")
	_, oauth := l.get(t, "/.well-known/oauth-authorization-server")
	if oidc != oauth {
		t.Fatal("the metadata documents differ")
	}
	m := decode(t, oidc)
	for name, want := range map[string]any{
		"issuer":                                l.srv.URL,
		"authorization_endpoint":                l.srv.URL + "/authorize",
		"token_endpoint":                        l.srv.URL + "/token",
		"jwks_uri":                              l.srv.URL + "/jwks",
		"code_challenge_methods_supported":      []any{"S256"},
		"response_types_supported":              []any{"code"},
		"token_endpoint_auth_methods_supported": []any{"client_secret_basic"},
		"response_modes_supported":              []any{"query"},
		"request_parameter_supported":           false,
		"request_uri_parameter_supported":       false,
	} {
		if !reflect.DeepEqual(m[name], want) {
			t.Errorf("%s = %v, want %v", name, m[name], want)
		}
	}
	_, keys := l.get(t, "/jwks")
	set := decode(t, keys)["keys"].([]any)
	key := set[0].(map[string]any)
	if len(set) != 1 || key["kid"] != l.KeyID() || key["alg"] != "ES256" || key["use"] != "sig" || key["crv"] != "P-256" {
		t.Fatal("unexpected key set")
	}
	if _, private := key["d"]; private {
		t.Fatal("the key set publishes a private key")
	}
}

func TestCodeFlow(t *testing.T) {
	l := start(t, true)
	_, form := l.get(t, "/authorize?"+authorizeParams().Encode())
	for _, p := range DefaultPeople() {
		if !strings.Contains(form, `<button name="subject" value="`+p.Subject+`">`) {
			t.Errorf("no button for %s", p.Subject)
		}
	}
	if !strings.Contains(form, "Lab identity provider · synthetic people") {
		t.Error("the page does not say what it is")
	}
	before := time.Now().Unix()
	res, body := l.post(t, "/token", codeForm(l.signIn(t, "lab-operator")), ConsoleClientID, consoleSecret)
	if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d with cache control %q", res.StatusCode, res.Header.Get("Cache-Control"))
	}
	out := decode(t, body)
	if out["token_type"] != "Bearer" || strings.Count(out["access_token"].(string), ".") != 0 {
		t.Fatal("the unused access token should be opaque")
	}
	header, claims, err := l.verify(t, out["id_token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if header.KeyID != l.KeyID() || header.ExtraHeaders["typ"] != "JWT" {
		t.Fatalf("header %+v", header.ExtraHeaders)
	}
	for name, want := range map[string]any{
		"iss": l.srv.URL, "sub": "lab-operator", "aud": ConsoleClientID, "nonce": "nonce-1",
		"name": "Lab Operator", "amr": []any{"pwd", "mfa"},
	} {
		if !reflect.DeepEqual(claims[name], want) {
			t.Errorf("%s = %v, want %v", name, claims[name], want)
		}
	}
	iat, exp, authTime := claims["iat"].(float64), claims["exp"].(float64), claims["auth_time"].(float64)
	if int64(iat) < before || exp-iat != defaultIDTokenTTL.Seconds() || int64(authTime) < before || authTime > iat {
		t.Errorf("iat %v, exp %v, auth_time %v", iat, exp, authTime)
	}
}

// TestScope checks that a client gets a name only if it asked for one.
func TestScope(t *testing.T) {
	l := start(t, false)
	for requested, granted := range map[string]string{
		"openid":                    "openid",
		"openid profile":            "openid profile",
		"profile openid":            "openid profile",
		"openid email profiles":     "openid",
		"openid " + ScopeToolsRead:  "openid",
		"openid email profile more": "openid profile",
	} {
		t.Run(requested, func(t *testing.T) {
			callback, err := l.SignIn(l.srv.URL+"/authorize?"+changed(authorizeParams(), "scope", requested).Encode(), "lab-operator")
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(callback)
			if err != nil {
				t.Fatal(err)
			}
			res, body := l.post(t, "/token", codeForm(u.Query().Get("code")), ConsoleClientID, consoleSecret)
			if res.StatusCode != 200 {
				t.Fatal(res.Status)
			}
			out := decode(t, body)
			if out["scope"] != granted {
				t.Errorf("scope %v, want %q", out["scope"], granted)
			}
			_, claims, err := l.verify(t, out["id_token"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if name, present := claims["name"]; present != strings.Contains(granted, "profile") || (present && name != "Lab Operator") {
				t.Errorf("name %v for scope %q", name, granted)
			}
			if claims["sub"] != "lab-operator" || claims["amr"] == nil {
				t.Errorf("claims %v", claims)
			}
		})
	}
}

// TestSignInChecksTheAddress keeps a test from passing when the client under
// test would send a browser to another place.
func TestSignInChecksTheAddress(t *testing.T) {
	l := start(t, false)
	host, query := l.srv.Listener.Addr().String(), "?"+authorizeParams().Encode()
	for name, address := range map[string]string{
		"other host":       "http://elsewhere.invalid/authorize",
		"other port":       "http://127.0.0.1:1/authorize",
		"host as a prefix": "http://" + host + ".elsewhere.invalid/authorize",
		"user information": "http://" + host + "@elsewhere.invalid/authorize",
		"other path":       "http://" + host + "/token",
		"longer path":      "http://" + host + "/authorize/more",
		"trailing slash":   "http://" + host + "/authorize/",
		"doubled slash":    "http://" + host + "//authorize",
		"no path":          "http://" + host,
		"other scheme":     "https://" + host + "/authorize",
		"no scheme":        "//" + host + "/authorize",
		"path only":        "/authorize",
		"fragment":         "http://" + host + "/authorize#x",
	} {
		if callback, err := l.SignIn(address+query, "lab-analyst"); err == nil || callback != "" {
			t.Errorf("%s: SignIn accepted the URL", name)
		}
	}
	if len(l.codes) != 0 {
		t.Fatal("a refused URL left a code behind")
	}

	// SignIn meets the same simulated outage as a browser. A URL that leads
	// elsewhere does not use it up.
	if err := l.SetFailure(EndpointAuthorize, 503, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := l.SignIn("http://elsewhere.invalid/authorize"+query, "lab-analyst"); err == nil {
		t.Fatal("SignIn accepted another host")
	}
	if _, err := l.SignIn(l.srv.URL+"/authorize"+query, "lab-analyst"); err == nil || !strings.Contains(err.Error(), "503") || len(l.codes) != 0 {
		t.Fatalf("during the outage: %v", err)
	}
	if _, err := l.SignIn(l.srv.URL+"/authorize"+query, "lab-analyst"); err != nil {
		t.Fatalf("after the outage: %v", err)
	}
}

// TestAuthorizeFormKeepsOptionalParameters covers values that ask for what the
// page does anyway.
func TestAuthorizeFormKeepsOptionalParameters(t *testing.T) {
	l := start(t, false)
	params := changed(changed(authorizeParams(), "response_mode", "query"), "prompt", "login")
	res, body := l.get(t, "/authorize?"+params.Encode())
	if res.StatusCode != 200 || !strings.Contains(body, `name="response_mode" value="query"`) || !strings.Contains(body, `name="prompt" value="login"`) {
		t.Fatalf("%d without the parameters", res.StatusCode)
	}
	if res, _ := l.post(t, "/authorize", changed(params, "subject", "lab-analyst"), "", ""); !strings.Contains(res.Header.Get("Location"), "code=") {
		t.Fatalf("%d without a code", res.StatusCode)
	}
}

func TestAuthorizePageEscapesParameters(t *testing.T) {
	l := start(t, false)
	params := changed(authorizeParams(), "state", `"><script>alert(1)</script>`)
	params.Set("redirect_uri", redirectURI+"?mode=lab")
	res, body := l.get(t, "/authorize?"+params.Encode())
	if res.StatusCode != 200 || strings.Contains(body, "<script") {
		t.Fatalf("%d, script present: %v", res.StatusCode, strings.Contains(body, "<script"))
	}
	policy := res.Header.Get("Content-Security-Policy")
	if !strings.HasSuffix(policy, "form-action 'self' http://127.0.0.1:8081") || !strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "unsafe") {
		t.Fatalf("policy %q", policy)
	}
	target, err := l.SignIn(l.srv.URL+"/authorize?"+params.Encode(), "lab-analyst")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); q.Get("mode") != "lab" || q.Get("state") != params.Get("state") {
		t.Fatal("the callback lost a parameter")
	}
}

func TestAuthorizeRefusals(t *testing.T) {
	base := authorizeParams()
	for name, tc := range map[string]struct {
		params url.Values
		code   string // Empty means that nothing may be sent to the redirect URI.
	}{
		"unknown client":              {changed(base, "client_id", "someone"), ""},
		"machine client":              {changed(base, "client_id", ReaderClientID), ""},
		"missing redirect URI":        {changed(base, "redirect_uri"), ""},
		"redirect URI prefix":         {changed(base, "redirect_uri", redirectURI+"/more"), ""},
		"redirect URI query":          {changed(base, "redirect_uri", redirectURI+"?x=1"), ""},
		"redirect URI host":           {changed(base, "redirect_uri", "http://localhost:8081/auth/callback"), ""},
		"redirect URI case":           {changed(base, "redirect_uri", strings.ToUpper(redirectURI)), ""},
		"repeated redirect URI":       {changed(base, "redirect_uri", redirectURI, "https://collector.invalid/"), ""},
		"missing response type":       {changed(base, "response_type"), "invalid_request"},
		"implicit flow":               {changed(base, "response_type", "token"), "unsupported_response_type"},
		"hybrid flow":                 {changed(base, "response_type", "code id_token"), "unsupported_response_type"},
		"no openid scope":             {changed(base, "scope", "profile"), "invalid_scope"},
		"missing PKCE challenge":      {changed(base, "code_challenge"), "invalid_request"},
		"missing PKCE method":         {changed(base, "code_challenge_method"), "invalid_request"},
		"plain PKCE method":           {changed(base, "code_challenge_method", "plain"), "invalid_request"},
		"short PKCE challenge":        {changed(base, "code_challenge", "abc"), "invalid_request"},
		"repeated state":              {changed(base, "state", "a", "b"), "invalid_request"},
		"nonce over the size allowed": {changed(base, "nonce", strings.Repeat("n", maxOpaque+1)), "invalid_request"},
		"request object":              {changed(base, "request", "e30.e30."), "request_not_supported"},
		"empty request object":        {changed(base, "request", ""), "request_not_supported"},
		"request object by reference": {changed(base, "request_uri", "https://elsewhere.invalid/request"), "request_uri_not_supported"},
		"fragment response mode":      {changed(base, "response_mode", "fragment"), "invalid_request"},
		"form response mode":          {changed(base, "response_mode", "form_post"), "invalid_request"},
		"repeated response mode":      {changed(base, "response_mode", "query", "fragment"), "invalid_request"},
		"no prompt":                   {changed(base, "prompt", "none"), "login_required"},
		"no prompt among others":      {changed(base, "prompt", "login none"), "login_required"},
		"no prompt, invalid request":  {changed(changed(base, "prompt", "none"), "code_challenge"), "invalid_request"},
	} {
		t.Run(name, func(t *testing.T) {
			l := start(t, false)
			res, _ := l.get(t, "/authorize?"+tc.params.Encode())
			if tc.code == "" {
				if res.StatusCode != 400 || res.Header.Get("Location") != "" {
					t.Fatalf("%d to %q", res.StatusCode, res.Header.Get("Location"))
				}
			} else {
				u, err := url.Parse(res.Header.Get("Location"))
				if err != nil || !strings.HasPrefix(u.String(), redirectURI+"?") || u.Query().Get("error") != tc.code || u.Query().Has("code") {
					t.Fatalf("%d with %v", res.StatusCode, u)
				}
			}
			// The form endpoint must not trust that the page was shown.
			res, _ = l.post(t, "/authorize", changed(tc.params, "subject", "lab-analyst"), "", "")
			if strings.Contains(res.Header.Get("Location"), "code=") || (tc.code == "" && res.StatusCode != 400) {
				t.Fatal("the form endpoint issued a code")
			}
			if len(l.codes) != 0 {
				t.Fatal("a refused request left a code behind")
			}
		})
	}
	t.Run("unknown person", func(t *testing.T) {
		l := start(t, false)
		for _, subject := range []string{"", "lab-nobody"} {
			res, _ := l.post(t, "/authorize", changed(base, "subject", subject), "", "")
			if strings.Contains(res.Header.Get("Location"), "code=") {
				t.Fatalf("a code for subject %q", subject)
			}
		}
	})
}

func TestCodeExchangeRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(url.Values) url.Values
		client string
		secret string
		wait   time.Duration
		status int
		code   string
	}{
		"missing verifier":      {change: func(f url.Values) url.Values { return changed(f, "code_verifier") }, status: 400, code: "invalid_grant"},
		"wrong verifier":        {change: func(f url.Values) url.Values { return changed(f, "code_verifier", verifier+"x") }, status: 400, code: "invalid_grant"},
		"challenge as verifier": {change: func(f url.Values) url.Values { return changed(f, "code_verifier", challenge(verifier)) }, status: 400, code: "invalid_grant"},
		"other redirect URI": {change: func(f url.Values) url.Values { return changed(f, "redirect_uri", redirectURI+"?mode=lab") },
			status: 400, code: "invalid_grant"},
		"missing redirect URI":  {change: func(f url.Values) url.Values { return changed(f, "redirect_uri") }, status: 400, code: "invalid_grant"},
		"unknown code":          {change: func(f url.Values) url.Values { return changed(f, "code", "guess") }, status: 400, code: "invalid_grant"},
		"missing code":          {change: func(f url.Values) url.Values { return changed(f, "code") }, status: 400, code: "invalid_grant"},
		"repeated code":         {change: func(f url.Values) url.Values { return changed(f, "code", "a", "b") }, status: 400, code: "invalid_request"},
		"expired code":          {wait: defaultCodeTTL, status: 400, code: "invalid_grant"},
		"wrong secret":          {secret: consoleSecret + "x", status: 401, code: "invalid_client"},
		"unknown client":        {client: "someone", status: 401, code: "invalid_client"},
		"machine client":        {client: ReaderClientID, secret: readerSecret, status: 400, code: "unauthorized_client"},
		"secret in the body":    {change: func(f url.Values) url.Values { return changed(f, "client_secret", consoleSecret) }, status: 401, code: "invalid_client"},
		"other client_id":       {change: func(f url.Values) url.Values { return changed(f, "client_id", ReaderClientID) }, status: 400, code: "invalid_request"},
		"missing grant type":    {change: func(f url.Values) url.Values { return changed(f, "grant_type") }, status: 400, code: "invalid_request"},
		"password grant":        {change: func(f url.Values) url.Values { return changed(f, "grant_type", "password") }, status: 400, code: "unsupported_grant_type"},
		"client credentials":    {change: func(f url.Values) url.Values { return changed(f, "grant_type", "client_credentials") }, status: 400, code: "unauthorized_client"},
		"one second before end": {wait: defaultCodeTTL - time.Second, status: 200},
	} {
		t.Run(name, func(t *testing.T) {
			l := start(t, false)
			form := codeForm(l.signIn(t, "lab-analyst"))
			if tc.change != nil {
				form = tc.change(form)
			}
			client, secret := ConsoleClientID, consoleSecret
			if tc.client != "" {
				client = tc.client
			}
			if tc.secret != "" {
				secret = tc.secret
			}
			l.clock.advance(tc.wait)
			res, body := l.post(t, "/token", form, client, secret)
			out := decode(t, body)
			if res.StatusCode != tc.status || (tc.code != "" && out["error"] != tc.code) {
				t.Fatalf("%d %v, want %d %s", res.StatusCode, out["error"], tc.status, tc.code)
			}
			if _, issued := out["id_token"]; issued != (tc.status == 200) {
				t.Fatal("unexpected token")
			}
			if tc.status == 401 && !strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Basic") {
				t.Fatal("401 without a challenge")
			}
		})
	}
}

func TestCodeWorksOnce(t *testing.T) {
	l := start(t, false)
	form := codeForm(l.signIn(t, "lab-analyst"))
	if res, _ := l.post(t, "/token", form, ConsoleClientID, consoleSecret); res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	if res, body := l.post(t, "/token", form, ConsoleClientID, consoleSecret); res.StatusCode != 400 || decode(t, body)["error"] != "invalid_grant" {
		t.Fatalf("a replayed code returned %d", res.StatusCode)
	}

	failed := codeForm(l.signIn(t, "lab-analyst"))
	l.post(t, "/token", changed(failed, "code_verifier", verifier+"x"), ConsoleClientID, consoleSecret)
	if res, _ := l.post(t, "/token", failed, ConsoleClientID, consoleSecret); res.StatusCode != 400 {
		t.Fatal("a code survived a failed verifier")
	}

	racing := codeForm(l.signIn(t, "lab-analyst"))
	var issued atomic.Int64
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			req, _ := http.NewRequest("POST", l.srv.URL+"/token", strings.NewReader(racing.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.SetBasicAuth(ConsoleClientID, consoleSecret)
			res, err := l.client.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			if res.StatusCode == 200 {
				issued.Add(1)
			}
		})
	}
	wg.Wait()
	if issued.Load() != 1 {
		t.Fatalf("one code gave %d tokens", issued.Load())
	}
}

func TestTokenRequestShape(t *testing.T) {
	l := start(t, false)
	form := url.Values{"grant_type": {"client_credentials"}, "resource": {resource}}
	if res, _ := l.post(t, "/token?resource="+url.QueryEscape(resource), changed(form, "resource"), ReaderClientID, readerSecret); res.StatusCode != 400 {
		t.Errorf("a query parameter was accepted: %d", res.StatusCode)
	}
	if res, _ := l.post(t, "/token", changed(form, "padding", strings.Repeat("x", maxForm)), ReaderClientID, readerSecret); res.StatusCode != 400 {
		t.Errorf("an oversized form was accepted: %d", res.StatusCode)
	}
	res, err := l.client.Post(l.srv.URL+"/token", "application/json", strings.NewReader(`{}`))
	if res, _ = finish(t, res, err); res.StatusCode != 400 {
		t.Errorf("a JSON body was accepted: %d", res.StatusCode)
	}
	if res, _ := l.get(t, "/token"); res.StatusCode != 405 {
		t.Errorf("GET /token returned %d", res.StatusCode)
	}
}

func TestClientCredentials(t *testing.T) {
	base := url.Values{"grant_type": {"client_credentials"}, "resource": {resource}, "scope": {ScopeToolsRead}}
	for name, tc := range map[string]struct {
		form   url.Values
		status int
		code   string
	}{
		"valid":              {base, 200, ""},
		"default scope":      {changed(base, "scope"), 200, ""},
		"no resource":        {changed(base, "resource"), 400, "invalid_target"},
		"unknown resource":   {changed(base, "resource", "https://elsewhere.invalid/mcp"), 400, "invalid_target"},
		"resource by prefix": {changed(base, "resource", resource+"/"), 400, "invalid_target"},
		"two resources":      {changed(base, "resource", resource, "https://other.test/mcp"), 400, "invalid_target"},
		"repeated resource":  {changed(base, "resource", resource, resource), 400, "invalid_target"},
		"wider scope":        {changed(base, "scope", "tools:read tools:write"), 400, "invalid_scope"},
	} {
		t.Run(name, func(t *testing.T) {
			l := start(t, false)
			res, body := l.post(t, "/token", tc.form, ReaderClientID, readerSecret)
			out := decode(t, body)
			if res.StatusCode != tc.status {
				t.Fatalf("%d, want %d", res.StatusCode, tc.status)
			}
			if tc.status != 200 {
				if out["error"] != tc.code || out["access_token"] != nil {
					t.Fatalf("error %v, want %s", out["error"], tc.code)
				}
				return
			}
			if out["expires_in"] != 600.0 || out["scope"] != ScopeToolsRead || out["token_type"] != "Bearer" || out["id_token"] != nil {
				t.Fatal("unexpected token response")
			}
			header, claims, err := l.verify(t, out["access_token"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if header.ExtraHeaders["typ"] != "at+jwt" || header.Algorithm != "ES256" || header.KeyID != l.KeyID() {
				t.Fatal("unexpected header")
			}
			for name, want := range map[string]any{
				"iss": l.srv.URL, "sub": ReaderClientID, "client_id": ReaderClientID, "aud": resource, "scope": ScopeToolsRead,
			} {
				if claims[name] != want {
					t.Errorf("%s = %v, want %v", name, claims[name], want)
				}
			}
			if claims["exp"].(float64)-claims["iat"].(float64) != 600 || claims["nbf"] != claims["iat"] || claims["jti"] == "" {
				t.Error("unexpected time claims or ID")
			}
		})
	}
	t.Run("console client", func(t *testing.T) {
		l := start(t, false)
		if res, body := l.post(t, "/token", base, ConsoleClientID, consoleSecret); res.StatusCode != 400 || decode(t, body)["error"] != "unauthorized_client" {
			t.Fatal(res.Status)
		}
	})
	t.Run("token IDs differ", func(t *testing.T) {
		l := start(t, false)
		_, first := l.post(t, "/token", base, StrangerClientID, strangerSecret)
		_, second := l.post(t, "/token", base, StrangerClientID, strangerSecret)
		if decode(t, first)["access_token"] == decode(t, second)["access_token"] {
			t.Fatal("two requests returned one token")
		}
	})
}

func TestKeyRotation(t *testing.T) {
	l := start(t, false)
	if _, err := l.MintAccessToken(ReaderClientID, resource, MintOptions{Key: PreviousKey}); err == nil {
		t.Fatal("there is no previous key yet")
	}
	mint := func(key KeyChoice) string {
		t.Helper()
		token, err := l.MintAccessToken(ReaderClientID, resource, MintOptions{Key: key})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	old, oldID := mint(CurrentKey), l.KeyID()
	newID, err := l.RotateKey()
	if err != nil || newID == oldID || l.KeyID() != newID {
		t.Fatalf("rotation returned %q after %q: %v", newID, oldID, err)
	}
	for name, token := range map[string]string{"issued before": old, "previous key": mint(PreviousKey), "current key": mint(CurrentKey)} {
		if _, _, err := l.verify(t, token); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	l.RetireKeys()
	for name, token := range map[string]string{"issued before": old, "previous key": mint(PreviousKey), "foreign key": mint(ForeignKey)} {
		if _, _, err := l.verify(t, token); err == nil {
			t.Errorf("%s still verifies", name)
		}
	}
	if _, _, err := l.verify(t, mint(CurrentKey)); err != nil {
		t.Error(err)
	}
	if n := l.JWKSFetches(); n != 7 {
		t.Errorf("%d key set requests, want 7", n)
	}
}

func TestMintedTokensCanBeDistorted(t *testing.T) {
	l := start(t, false)
	past := time.Now().Add(-time.Hour).Unix()
	token, err := l.MintAccessToken(ReaderClientID, resource, MintOptions{
		Header: map[string]any{"typ": "JWT", "crit": []string{"x"}},
		Claims: map[string]any{"exp": past, "aud": []string{"https://other.test/mcp"}, "scope": nil, "extra": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	claims := decode(t, string(raw))
	if _, scoped := claims["scope"]; scoped || claims["exp"] != float64(past) || claims["extra"] != true || !reflect.DeepEqual(claims["aud"], []any{"https://other.test/mcp"}) {
		t.Fatalf("claims %v", claims)
	}
	raw, err = base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	if header := decode(t, string(raw)); header["typ"] != "JWT" || header["crit"] == nil {
		t.Fatalf("header %v", header)
	}

	forged, err := l.MintAccessToken(ReaderClientID, resource, MintOptions{Key: ForeignKey, Header: map[string]any{"kid": l.KeyID()}})
	if err != nil {
		t.Fatal(err)
	}
	if header, _, err := l.verify(t, forged); err == nil || header.KeyID != l.KeyID() {
		t.Fatal("a foreign signature verified under a known key ID")
	}
	unsigned, err := l.MintAccessToken(ReaderClientID, resource, MintOptions{Header: map[string]any{"alg": "none"}})
	if err != nil || !strings.HasSuffix(unsigned, ".") {
		t.Fatalf("unsigned token: %v", err)
	}
	if _, _, err := l.verify(t, unsigned); err == nil {
		t.Fatal("an unsigned token verified")
	}

	id, err := l.MintIDToken("lab-owner", ConsoleClientID, "n", MintOptions{Claims: map[string]any{"iss": "https://elsewhere.invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	header, claims, err := l.verify(t, id)
	if err != nil || header.ExtraHeaders["typ"] != "JWT" || claims["sub"] != "lab-owner" || claims["name"] != "Lab Owner" || claims["iss"] != "https://elsewhere.invalid" {
		t.Fatalf("ID token %v: %v", claims, err)
	}
}

func TestIDTokenOverrideAndAMR(t *testing.T) {
	l := start(t, false)
	exchange := func() map[string]any {
		t.Helper()
		res, body := l.post(t, "/token", codeForm(l.signIn(t, "lab-reviewer")), ConsoleClientID, consoleSecret)
		if res.StatusCode != 200 {
			t.Fatal(res.Status)
		}
		_, claims, err := l.verify(t, decode(t, body)["id_token"].(string))
		if err != nil {
			t.Fatal(err)
		}
		return claims
	}
	l.OverrideIDTokens(&MintOptions{Claims: map[string]any{"nonce": "another"}})
	if got := exchange()["nonce"]; got != "another" {
		t.Fatalf("nonce %v", got)
	}
	l.OverrideIDTokens(nil)
	if err := l.SetAMR("lab-reviewer", "pwd"); err != nil {
		t.Fatal(err)
	}
	if got := exchange(); got["nonce"] != "nonce-1" || !reflect.DeepEqual(got["amr"], []any{"pwd"}) {
		t.Fatalf("nonce %v, amr %v", got["nonce"], got["amr"])
	}
	if err := l.SetAMR("lab-reviewer"); err != nil {
		t.Fatal(err)
	}
	if _, present := exchange()["amr"]; present {
		t.Fatal("amr is still present")
	}
	if err := l.SetAMR("lab-nobody", "pwd"); err == nil {
		t.Fatal("SetAMR accepted an unknown person")
	}
}

func TestEndpointFailures(t *testing.T) {
	l := start(t, false)
	if err := l.SetFailure("elsewhere", 503, 1); err == nil {
		t.Error("an unknown endpoint was accepted")
	}
	if err := l.SetFailure(EndpointJWKS, 200, 1); err == nil {
		t.Error("a success status was accepted")
	}
	for endpoint, path := range map[Endpoint]string{
		EndpointDiscovery: "/.well-known/openid-configuration",
		EndpointJWKS:      "/jwks",
		EndpointAuthorize: "/authorize?" + authorizeParams().Encode(),
	} {
		if err := l.SetFailure(endpoint, 503, 2); err != nil {
			t.Fatal(err)
		}
		for i, want := range []int{503, 503, 200} {
			if res, _ := l.get(t, path); res.StatusCode != want {
				t.Errorf("%s request %d returned %d, want %d", endpoint, i, res.StatusCode, want)
			}
		}
	}
	if n := l.JWKSFetches(); n != 3 {
		t.Errorf("%d key set requests, want 3", n)
	}
	form := codeForm(l.signIn(t, "lab-analyst"))
	if err := l.SetFailure(EndpointToken, 500, -1); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if res, _ := l.post(t, "/token", form, ConsoleClientID, consoleSecret); res.StatusCode != 500 {
			t.Fatal(res.Status)
		}
	}
	if err := l.SetFailure(EndpointToken, 0, 0); err != nil {
		t.Fatal(err)
	}
	if res, _ := l.post(t, "/token", form, ConsoleClientID, consoleSecret); res.StatusCode != 200 {
		t.Fatalf("a simulated failure used the code up: %s", res.Status)
	}
}

func TestLogsHoldNoSecret(t *testing.T) {
	l := start(t, false)
	l.get(t, "/authorize?"+authorizeParams().Encode())
	form := codeForm(l.signIn(t, "lab-analyst"))
	_, body := l.post(t, "/token", form, ConsoleClientID, consoleSecret)
	l.post(t, "/token", form, ConsoleClientID, consoleSecret)
	l.srv.Close()
	logs := l.logs.String()
	if !strings.Contains(logs, `"route":"POST /token"`) || strings.Count(logs, "\n") != 4 {
		t.Fatalf("unexpected log lines: %d", strings.Count(logs, "\n"))
	}
	for name, secret := range map[string]string{
		"secret": consoleSecret, "code": form.Get("code"), "verifier": verifier, "state": "state-1", "nonce": "nonce-1",
		"token": decode(t, body)["id_token"].(string),
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("the log repeats the %s", name)
		}
	}
}
