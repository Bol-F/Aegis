package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/postgres"
	"github.com/Bol-F/Aegis/tests/integration/pgtest"
)

// labWords are the names that belong to the demonstration only.
var labWords = regexp.MustCompile(`(?i)\blab\b|lab-|demo|triage|block-close|close_forbidden`)

// everything returns each row of each table as text.
func everything(t *testing.T, db *pgtest.Database) map[string][]string {
	t.Helper()
	admin := db.Admin(t)
	rows, err := admin.Query(t.Context(), `SELECT relname FROM pg_class WHERE relnamespace = 'aegis'::regnamespace AND relkind = 'r' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, name := range tables {
		var text []string
		if err := admin.QueryRow(t.Context(), `SELECT coalesce(array_agg(row_to_json(x)::text), '{}') FROM aegis.`+name+` x`).Scan(&text); err != nil {
			t.Fatal(err)
		}
		out[name] = text
	}
	return out
}

// M2.7-1: a pilot begins with its tenant, the key IDs, the ledger head and a
// policy without rules. Nothing of the lab is in any table.
func TestPilotBootstrap(t *testing.T) {
	t.Parallel()
	db := pgtest.New(t)
	c := newConfig(t, db)
	c.Mode, c.TenantSlug = modePilot, "acme"
	for _, name := range []string{fileAgentToken, fileReaderToken} {
		if err := os.Remove(filepath.Join(c.SecretsDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrate(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if created, err := seed(t.Context(), c); err != nil || !created {
		t.Fatalf("first run: %v %v", created, err)
	}
	have := everything(t, db)
	for table, rows := range have {
		want := map[string]int{"tenants": 1, "audit_heads": 1, "policies": 1, "events": 2}
		if table == "schema_migrations" {
			continue
		}
		if len(rows) != want[table] {
			t.Errorf("%s holds %d rows", table, len(rows))
		}
		for _, row := range rows {
			if found := labWords.FindString(row); found != "" {
				t.Errorf("%s names %q: %s", table, found, row)
			}
		}
	}
	var content, kinds string
	if err := db.Admin(t).QueryRow(t.Context(), `SELECT (SELECT content FROM aegis.policies), (SELECT string_agg(payload ->> 'kind', ' ' ORDER BY seq) FROM aegis.events)`).Scan(&content, &kinds); err != nil {
		t.Fatal(err)
	}
	var policy struct {
		Schema string `json:"schema"`
		Rules  []any  `json:"rules"`
	}
	if err := json.Unmarshal([]byte(content), &policy, json.MatchCaseInsensitiveNames(false)); err != nil || policy.Schema != "policy/v1" || policy.Rules == nil || len(policy.Rules) != 0 {
		t.Errorf("policy %s: %v", content, err)
	}
	if kinds != "system.bootstrapped policy.published" {
		t.Errorf("events %s", kinds)
	}

	// A repeat changes nothing, and other keys are refused.
	if created, err := seed(t.Context(), c); err != nil || created {
		t.Errorf("repeated: %v %v", created, err)
	}
	for file, item := range map[string]string{fileBindingKey: "action binding key", fileSigningKey: "audit signing key"} {
		path := filepath.Join(c.SecretsDir, file)
		old, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		write(t, path, strings.Repeat("ab", 32))
		if _, err := seed(t.Context(), c); err == nil || !strings.Contains(err.Error(), item) {
			t.Errorf("another %s: %v", item, err)
		}
		write(t, path, strings.TrimSpace(string(old)))
	}
	// The lab does not mix with it.
	demo := c
	demo.Mode = modeDemo
	if _, err := seed(t.Context(), demo); err == nil {
		t.Error("the lab was accepted without its tokens")
	}
	if after := everything(t, db); !equalRows(have, after) {
		t.Error("a refused or repeated run changed something")
	}
	if found := remains(t, c); len(found) != 0 {
		t.Errorf("lab records %v", found)
	}
}

func equalRows(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for table := range a {
		if !slices.Equal(a[table], b[table]) {
			return false
		}
	}
	return true
}

func remains(t *testing.T, c Config) []string {
	t.Helper()
	db, err := c.open(t.Context(), roleOwner, fileOwnerPassword, 1, maintenanceTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	found, err := postgres.OwnerStore{DB: db}.LabRecords(t.Context(), []string{labReader, labOwner}, labAgent)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// A pilot that an earlier release set up holds the lab records. It goes on
// without the two token files, and the command names what still works.
func TestPilotOfAnEarlierRelease(t *testing.T) {
	l := newLab(t)
	c := l.config
	c.Mode = modePilot
	for _, name := range []string{fileAgentToken, fileReaderToken} {
		if err := os.Remove(filepath.Join(c.SecretsDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	before := everything(t, l.db)
	if created, err := seed(t.Context(), c); err != nil || created {
		t.Fatalf("seed: %v %v", created, err)
	}
	if found := remains(t, c); !slices.Equal(found, []string{"agent triage-bot", "person demo-analyst", "person triage-owner"}) {
		t.Errorf("lab records %v", found)
	}
	if !equalRows(before, everything(t, l.db)) {
		t.Error("something changed")
	}
	if _, err := l.db.Admin(t).Exec(t.Context(), `UPDATE aegis.agents SET status = 'disabled'; UPDATE aegis.people SET status = 'disabled' WHERE slug = 'demo-analyst'`); err != nil {
		t.Fatal(err)
	}
	if found := remains(t, c); !slices.Equal(found, []string{"person triage-owner"}) {
		t.Errorf("lab records %v", found)
	}
}

// The files of a pilot are those of the lab without its two tokens. A set that
// an earlier release made is complete too.
func TestInitForPilot(t *testing.T) {
	t.Parallel()
	list := func(dir string) (names []string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	pilot, lab := filepath.Join(t.TempDir(), "pilot"), filepath.Join(t.TempDir(), "lab")
	for dir, args := range map[string][]string{pilot: {"--pilot", "--out", pilot}, lab: {"--out", lab}} {
		for range 2 {
			if err := runInit(args); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(list(dir)); n != map[string]int{pilot: 8, lab: 10}[dir] {
			t.Errorf("%d files", n)
		}
	}
	for _, name := range []string{fileAgentToken, fileReaderToken} {
		if slices.Contains(list(pilot), name) || !slices.Contains(list(lab), name) {
			t.Errorf("%s: pilot %v, lab %v", name, list(pilot), list(lab))
		}
	}
	if err := runInit([]string{"--pilot", "--out", lab}); err != nil || len(list(lab)) != 10 {
		t.Errorf("a set of the lab: %v", err)
	}
	if err := runInit([]string{"--out", pilot}); err == nil || !strings.Contains(err.Error(), fileAgentToken) || len(list(pilot)) != 8 {
		t.Errorf("a set of a pilot in the lab: %v", err)
	}
}
