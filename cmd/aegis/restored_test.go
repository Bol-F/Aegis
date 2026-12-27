package main

import (
	"strings"
	"testing"
)

// M2.7: a database that was restored without its owners or privileges does not
// serve, because any role could then read or change what it must not.
func TestStartRefusesExposedDatabase(t *testing.T) {
	c := newConnected(t)
	c.app.close()
	start := func() error {
		a, err := build(t.Context(), c.config, c.app.log)
		if err == nil {
			a.close()
		}
		return err
	}
	if err := start(); err != nil {
		t.Fatalf("before any change: %v", err)
	}
	for damage, undo := range map[string]string{
		`GRANT EXECUTE ON FUNCTION aegis.append_event(text, bytea) TO PUBLIC`: `REVOKE EXECUTE ON FUNCTION aegis.append_event(text, bytea) FROM PUBLIC`,
		`ALTER FUNCTION aegis.lock_head() OWNER TO postgres`:                  `ALTER FUNCTION aegis.lock_head() OWNER TO aegis_owner`,
		`ALTER TABLE aegis.agents OWNER TO postgres`:                          `ALTER TABLE aegis.agents OWNER TO aegis_owner`,
		`ALTER TABLE aegis.calls NO FORCE ROW LEVEL SECURITY`:                 `ALTER TABLE aegis.calls FORCE ROW LEVEL SECURITY`,
		`ALTER TABLE aegis.events DISABLE ROW LEVEL SECURITY`:                 `ALTER TABLE aegis.events ENABLE ROW LEVEL SECURITY`,
	} {
		c.rewrite(damage)
		if err := start(); err == nil || !strings.Contains(err.Error(), "restore the backup with its owners and privileges") {
			t.Errorf("%s: %v", damage, err)
		}
		c.rewrite(undo)
	}
	if err := start(); err != nil {
		t.Errorf("after everything was undone: %v", err)
	}
}
