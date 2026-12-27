package main

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/tests/integration/pgtest"
)

func TestMain(m *testing.M) {
	if os.Getenv(asCommand) != "" {
		localTargets, minKeepDays = true, 0
		main()
		return
	}
	pgtest.Main(m)
}

// asCommand makes the test binary behave as the command itself.
const asCommand = "AEGIS_TEST_COMMAND"

const (
	agentHost      = "127.0.0.1:8080"
	managementHost = "127.0.0.1:8081"
	origin         = "http://127.0.0.1:8081"
)

// lab is one seeded installation with its own database.
type lab struct {
	t      *testing.T
	db     *pgtest.Database
	config Config
	app    *app
	logs   *bytes.Buffer
	// answers keeps every checked answer if it is set.
	answers *[]answered
}

func newConfig(t *testing.T, db *pgtest.Database) Config {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "secrets")
	if _, err := createSecrets(dir, false); err != nil {
		t.Fatal(err)
	}
	// The server's roles already exist, so use their passwords.
	for _, name := range []string{fileOwnerPassword, fileEnforcePassword, fileManagePassword, fileExportPassword} {
		write(t, filepath.Join(dir, name), db.Password(name))
	}
	c := Config{TenantID: uuid.New(), TenantSlug: "lab", Mode: modeDemo, SecretsDir: dir,
		Database:   DatabaseConfig{Host: "127.0.0.1", Port: db.Port(), Name: db.Name, SSLMode: "disable"},
		Agent:      ListenerConfig{Address: agentHost, Hosts: []string{agentHost, "localhost:8080"}},
		Management: ListenerConfig{Address: managementHost, Hosts: []string{managementHost, "localhost:8081"}, Origins: []string{origin}},
		// Shared test machines are slower than the budgeted host. The budget
		// itself is measured in tests/load.
		Limits: LimitsConfig{AdmissionDeadlineMS: 3000, AgentPerSecond: 1000, AgentBurst: 1000},
	}
	c.defaults()
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	return c
}

func write(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newLab(t *testing.T, change ...func(*Config)) *lab {
	t.Helper()
	t.Parallel()
	db := pgtest.New(t)
	l := &lab{t: t, db: db, config: newConfig(t, db), logs: &bytes.Buffer{}}
	for _, f := range change {
		f(&l.config)
	}
	if _, err := migrate(t.Context(), l.config); err != nil {
		t.Fatal(err)
	}
	if _, err := seed(t.Context(), l.config); err != nil {
		t.Fatal(err)
	}
	l.start()
	return l
}

// neighbour seeds a second tenant in the same database.
func (l *lab) neighbour() *lab {
	l.t.Helper()
	other := &lab{t: l.t, db: l.db, config: l.config, logs: &bytes.Buffer{}}
	other.config.TenantID, other.config.TenantSlug = uuid.New(), "second"
	other.config.SecretsDir = filepath.Join(l.t.TempDir(), "other")
	if _, err := createSecrets(other.config.SecretsDir, false); err != nil {
		l.t.Fatal(err)
	}
	for _, name := range []string{fileOwnerPassword, fileEnforcePassword, fileManagePassword, fileExportPassword} {
		write(l.t, filepath.Join(other.config.SecretsDir, name), l.db.Password(name))
	}
	if _, err := seed(l.t.Context(), other.config); err != nil {
		l.t.Fatal(err)
	}
	return other
}

// start builds the process as serve does, without opening ports.
func (l *lab) start() {
	l.t.Helper()
	a, err := build(context.Background(), l.config, slog.New(slog.NewJSONHandler(&syncWriter{w: l.logs}, nil)))
	if err != nil {
		l.t.Fatal(err)
	}
	l.app = a
	l.t.Cleanup(a.close)
}

type reply struct {
	status int
	header http.Header
	body   string
	json   map[string]any
}

func read(rec *httptest.ResponseRecorder) reply {
	body, _ := io.ReadAll(rec.Result().Body)
	out := reply{status: rec.Code, header: rec.Result().Header, body: string(body)}
	_ = json.Unmarshal(body, &out.json)
	return out
}

const closeBody = `{"integration_id":"lab-tickets","tool":"incident.close","arguments":{"incident_id":"INC-1042","expected_version":7,"resolution":"resolved"}}`

const getBody = `{"integration_id":"lab-tickets","tool":"incident.get","arguments":{"incident_id":"INC-1042"}}`

func (l *lab) secret(name string) string {
	l.t.Helper()
	v, err := l.config.secret(name)
	if err != nil {
		l.t.Fatal(err)
	}
	return v
}

// call sends a request to the agent listener with the lab agent's token.
func (l *lab) call(body string, change ...func(*http.Request)) reply {
	l.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://"+agentHost+"/v1/calls", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+l.secret(fileAgentToken))
	r.Header.Set("Idempotency-Key", uuid.New().String())
	for _, f := range change {
		f(r)
	}
	rec := httptest.NewRecorder()
	l.app.agent.ServeHTTP(rec, r)
	out := read(rec)
	l.conforms(agentContract, r.Method, r.URL.Path, body, out)
	return out
}

func header(name, value string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set(name, value) }
}

// browser is a signed-in management client.
type browser struct {
	l      *lab
	cookie *http.Cookie
	csrf   string
}

func (l *lab) manage(method, path, body string, change ...func(*http.Request)) reply {
	l.t.Helper()
	r := httptest.NewRequest(method, "http://"+managementHost+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		r.Header.Set("Origin", origin)
	}
	for _, f := range change {
		f(r)
	}
	rec := httptest.NewRecorder()
	l.app.management.ServeHTTP(rec, r)
	out := read(rec)
	// Everything else on this listener is the console.
	if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/auth/") {
		l.conforms(manageContract, method, path, body, out)
	}
	return out
}

func (l *lab) signIn() *browser {
	l.t.Helper()
	r := l.manage("POST", "/api/v1/session", `{"reader_token":"`+l.secret(fileReaderToken)+`"}`)
	if r.status != 200 {
		l.t.Fatalf("sign-in: %d %s", r.status, r.body)
	}
	cookies := (&http.Response{Header: r.header}).Cookies()
	return &browser{l: l, cookie: cookies[0], csrf: r.json["csrf_token"].(string)}
}

func (b *browser) do(method, path, body string, change ...func(*http.Request)) reply {
	b.l.t.Helper()
	return b.l.manage(method, path, body, append([]func(*http.Request){func(r *http.Request) {
		r.AddCookie(b.cookie)
		if method != http.MethodGet {
			r.Header.Set("X-CSRF-Token", b.csrf)
		}
	}}, change...)...)
}

// count runs a scalar query as the superuser.
func (l *lab) count(sql string, args ...any) int {
	l.t.Helper()
	var n int
	if err := l.db.Admin(l.t).QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		l.t.Fatal(err)
	}
	return n
}

func (l *lab) exec(sql string, args ...any) {
	l.t.Helper()
	if _, err := l.db.Admin(l.t).Exec(context.Background(), sql, args...); err != nil {
		l.t.Fatal(err)
	}
}

// rewrite changes stored history, which the database forbids to every role that
// Aegis uses.
func (l *lab) rewrite(sql string, args ...any) {
	l.t.Helper()
	ctx := context.Background()
	tx, err := l.db.Admin(l.t).Begin(ctx)
	if err == nil {
		if _, err = tx.Exec(ctx, `SET LOCAL session_replication_role = replica`); err == nil {
			_, err = tx.Exec(ctx, sql, args...)
		}
	}
	if err = errors.Join(err, tx.Commit(ctx)); err != nil {
		l.t.Fatal(err)
	}
}

// status asks for a stored call as the lab agent.
func (l *lab) status(id string, change ...func(*http.Request)) reply {
	l.t.Helper()
	r := httptest.NewRequest(http.MethodGet, "http://"+agentHost+"/v1/calls/"+id, nil)
	r.Header.Set("Authorization", "Bearer "+l.secret(fileAgentToken))
	for _, f := range change {
		f(r)
	}
	rec := httptest.NewRecorder()
	l.app.agent.ServeHTTP(rec, r)
	out := read(rec)
	l.conforms(agentContract, r.Method, r.URL.Path, "", out)
	return out
}

// agentID returns the ID of one of this tenant's agents.
func (l *lab) agentID(slug string) string {
	l.t.Helper()
	var id string
	if err := l.db.Admin(l.t).QueryRow(context.Background(), `SELECT id::text FROM aegis.agents WHERE slug = $1 AND tenant_id = $2`, slug, l.config.TenantID).Scan(&id); err != nil {
		l.t.Fatal(err)
	}
	return id
}

func (l *lab) personID(slug string) string {
	l.t.Helper()
	var id string
	if err := l.db.Admin(l.t).QueryRow(context.Background(), `SELECT id::text FROM aegis.people WHERE slug = $1 AND tenant_id = $2`, slug, l.config.TenantID).Scan(&id); err != nil {
		l.t.Fatal(err)
	}
	return id
}

// hold keeps the locks of a statement in an open transaction until release.
func (l *lab) hold(sql string) (release func()) {
	l.t.Helper()
	ctx := context.Background()
	tx, err := l.db.Admin(l.t).Begin(ctx)
	if err == nil {
		_, err = tx.Exec(ctx, sql)
	}
	if err != nil {
		l.t.Error(err)
		return func() {}
	}
	return func() { _ = tx.Rollback(ctx) }
}

// waiting returns when n sessions wait for a lock in this lab's database.
func (l *lab) waiting(n int) {
	l.t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if l.count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) >= n {
			return
		}
	}
	l.t.Errorf("fewer than %d sessions wait for a lock", n)
}

func (l *lab) kinds(kind string) int {
	return l.count(`SELECT count(*) FROM aegis.events WHERE kind = $1`, kind)
}

func (l *lab) calls() int { return l.count(`SELECT count(*) FROM aegis.calls`) }
