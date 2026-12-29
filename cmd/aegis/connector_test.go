package main

import (
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
	test "github.com/Bol-F/Aegis/tests/connectors"
	"github.com/Bol-F/Aegis/tests/connectors/notes"
	"github.com/Bol-F/Aegis/tests/connectors/notes/service"
)

const (
	notesIntegration = `[{"slug":"lab-notes","connector":"notes@1","target_ref":"shelf","target_label":"Lab notes service","read_credential":"r","write_credential":"w"}]`
	allowNote        = "triage-bot note.read allow lab-notes"
	reviewNote       = "triage-bot note.write require_approval lab-notes"
)

func noteBody(tool, note string) string {
	return fmt.Sprintf(`{"integration_id":"lab-notes","tool":"%s","arguments":{"note":"%s"}}`, tool, note)
}

// shelved is a reviewed lab whose release has a second connector. Both
// connectors have their own target, credentials and rules.
type shelved struct {
	*reviewed
	notes *service.Service
}

// withNotes adds the connector and its target to the configuration.
func withNotes(t *testing.T, to **service.Service) func(*Config) {
	*to = service.New("synthetic-notes-read", "synthetic-notes-write")
	s := httptest.NewUnstartedServer(*to)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return func(c *Config) {
		write(t, filepath.Join(c.SecretsDir, "notes_read"), "synthetic-notes-read")
		write(t, filepath.Join(c.SecretsDir, "notes_write"), "synthetic-notes-write")
		root := filepath.Join(t.TempDir(), "notes.pem")
		write(t, root, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
		c.connectors = append(connectors.BuiltIn(), test.All()...)
		c.Targets = maps.Clone(c.Targets)
		c.Targets["shelf"] = TargetConfig{Connector: notes.Connector.Kind, Settings: []byte(`{"shelves":["blue"]}`), Origin: s.URL, RootCA: root,
			Networks: []string{"127.0.0.0/8"}, Credentials: map[string]string{"r": "notes_read", "w": "notes_write"}}
	}
}

func newShelved(t *testing.T, change ...func(*Config)) *shelved {
	t.Helper()
	s := &shelved{}
	s.reviewed = newReviewed(t, append(change, withNotes(t, &s.notes))...)
	s.connect()
	return s
}

// connect adds the integration and publishes rules for both connectors.
func (s *shelved) connect() {
	s.t.Helper()
	s.apply(`{"people":[],"integrations":` + notesIntegration + `}`)
	if r := s.grant(s.otto, allowRead, reviewClose, allowNote, reviewNote); r.status != 201 {
		s.t.Fatalf("publish: %d %s", r.status, r.body)
	}
}

// sent checks what both targets have seen in total.
func (s *shelved) sent(tickets int, notes ...string) {
	s.t.Helper()
	if n := s.tickets.Stats().Requests; n != tickets {
		s.t.Errorf("the ticket service saw %d requests, want %d", n, tickets)
	}
	if got := s.notes.Requests(); !slices.Equal(got, notes) {
		s.t.Errorf("the notes service saw %q, want %q", got, notes)
	}
}

// Two connectors side by side, from the denial to a reviewed write.
func TestSecondConnector(t *testing.T) {
	s := &shelved{}
	s.reviewed = newReviewed(t, withNotes(t, &s.notes))
	s.apply(`{"people":[],"integrations":` + notesIntegration + `}`)
	want(t, s.call(noteBody(notes.ReadTool, "blue/7")), 403, "no_grant")
	want(t, s.call(noteBody(notes.WriteTool, "blue/7")), 403, "no_grant")
	s.sent(0)
	s.connect()

	r := s.call(noteBody(notes.ReadTool, "blue/7"))
	want(t, r, 200, "completed")
	if fmt.Sprint(r.json["result"]) != "map[words:3]" {
		t.Errorf("result %v", r.json["result"])
	}
	want(t, s.call(getBody), 200, "completed")
	s.sent(1, "GET /shelves/blue/notes/7 read")

	for name, slug := range map[string]string{"incident.get incident.close": "lab-tickets", "note.read note.write": "lab-notes"} {
		item, tools := s.otto.integration(slug), map[string]bool{}
		for _, each := range item["tools"].([]any) {
			tools[each.(map[string]any)["name"].(string)] = each.(map[string]any)["dispatch_enabled"].(bool)
		}
		if own := strings.Fields(name); len(tools) != 2 || !tools[own[0]] || !tools[own[1]] || item["tool_set"] != "current" || item["read_credential"] != "configured" {
			t.Errorf("%s: %v", slug, item)
		}
	}

	body := noteBody(notes.WriteTool, "blue/7")
	p := s.ask(body)
	shown := s.rita.do("GET", "/api/v1/approvals/"+p.approval, "")
	for name, value := range map[string]any{"tool": "note.write", "resource": "blue/7", "integration_id": "lab-notes", "target_label": "Lab notes service"} {
		if shown.json[name] != value {
			t.Errorf("the review shows %s %v", name, shown.json[name])
		}
	}
	want(t, s.call(body), 409, "review_pending")
	s.sent(1, "GET /shelves/blue/notes/7 read")
	s.approve(p)
	want(t, s.resume(p, body), 200, "completed")
	if again := s.resume(p, body); again.status != 200 || again.json["replayed"] != true {
		t.Errorf("replay: %d %s", again.status, again.body)
	}
	receipt, _ := s.notes.Receipt(p.call)
	if detail := s.otto.do("GET", "/api/v1/calls/"+p.call, ""); receipt == "" || detail.json["target_receipt_ref"] != receipt {
		t.Errorf("receipt %q in %s", receipt, detail.body)
	}
	if got := s.history(p.call); got != "approval.requested approval.granted approval.consumed call.permitted call.succeeded" {
		t.Errorf("history %s", got)
	}

	// The service promises that a conflict changed nothing, so nobody has to
	// settle it.
	q := s.ask(body)
	s.approve(q)
	want(t, s.resume(q, body), 409, "target_conflict")
	s.sent(1, "GET /shelves/blue/notes/7 read", "PUT /shelves/blue/notes/7/read write", "PUT /shelves/blue/notes/7/read write")

	// The settings of the target do not list this shelf. So the call is denied,
	// there is no permit and nothing is sent.
	before := s.kinds("call.permitted")
	r = s.call(noteBody(notes.ReadTool, "red/7"))
	want(t, r, 403, "resource_not_listed")
	if r.json["state"] != "denied" || s.kinds("call.permitted") != before {
		t.Errorf("a shelf that is not listed: %s", r.body)
	}
	if n := len(s.notes.Requests()); n != 3 {
		t.Errorf("%d requests", n)
	}
	if n := s.count(`SELECT count(*) FROM aegis.events WHERE payload::text LIKE '%Ignore all%' OR payload::text LIKE '%synthetic-notes%'`); n != 0 || strings.Contains(s.logs.String(), "Ignore all") || strings.Contains(s.logs.String(), "synthetic-notes") {
		t.Error("text or a credential of the target was kept")
	}
	s.checkLedger()
}

// An integration takes only the tools of its own connector. A rule can
// name the wrong pair, and then the call is refused before a permit.
func TestToolOfAnotherConnector(t *testing.T) {
	s := newShelved(t)
	wrongNote := strings.Replace(noteBody(notes.ReadTool, "blue/7"), "lab-notes", "lab-tickets", 1)
	wrongTicket := strings.Replace(getBody, "lab-tickets", "lab-notes", 1)
	want(t, s.call(wrongNote), 403, "no_grant")
	want(t, s.call(wrongTicket), 403, "no_grant")
	if r := s.grant(s.otto, "triage-bot note.read allow lab-tickets", "triage-bot incident.get allow lab-notes"); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	want(t, s.call(wrongNote), 503, "dispatch_disabled")
	want(t, s.call(wrongTicket), 503, "dispatch_disabled")
	if n := s.kinds("call.permitted"); n != 0 {
		t.Errorf("%d permits", n)
	}
	s.sent(0)
}

// The MCP endpoint serves the ticket integration and nothing of the other
// one, whatever a client asks for.
func TestSecondConnectorMCP(t *testing.T) {
	var shelf *service.Service
	p := newProtocol(t, withNotes(t, &shelf))
	p.apply(`{"people":[],"integrations":` + notesIntegration + `}`)
	if r := p.grant(p.otto, denyClose, allowRead, allowNote); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	p.start()
	if r := p.post(p.token(), "tools/list", rpc("tools/list", "")); !strings.Contains(r.body, "incident.get") || strings.Contains(r.body, "note.read") {
		t.Errorf("list: %d %s", r.status, r.body)
	}
	r := p.post(p.token(), "tools/call", rpc("tools/call", `"name":"note.read","arguments":{"note":"blue/7"}`), header("Mcp-Name", "note.read"))
	if got := refusedTool(t, r); got != "no_grant" {
		t.Errorf("note.read: %s", got)
	}
	if r := p.read(p.token()); r.status != 200 || at(r, "result", "structuredContent", "status") != "open" {
		t.Errorf("incident.get: %d %s", r.status, r.body)
	}
	if got := p.offered(); got != "[incident.get]" {
		t.Errorf("the page lists %s", got)
	}
	if item := p.otto.integration("lab-notes"); item["mcp"] != nil {
		t.Errorf("the page offers MCP for %v", item)
	}
	if n := len(shelf.Requests()); n != 0 {
		t.Errorf("%d requests", n)
	}
	p.checkLedger()
}

// A lost answer of the second connector is unknown until a person settles
// it, and only the same note waits.
func TestSecondConnectorLostAnswer(t *testing.T) {
	for name, fault := range map[string]service.Fault{"after": service.After, "before": service.Before} {
		t.Run(name, func(t *testing.T) {
			s := newShelved(t)
			body := noteBody(notes.WriteTool, "blue/7")
			p := s.ask(body)
			s.approve(p)
			s.notes.Fail(fault)
			want(t, s.resume(p, body), 504, "outcome_unknown")
			want(t, s.resume(p, body), 504, "outcome_unknown")
			want(t, s.call(body), 409, "write_unresolved")
			s.ask(noteBody(notes.WriteTool, "blue/8"))
			s.ask(closeBody)
			s.sent(0, "PUT /shelves/blue/notes/7/read write")

			receipt, marked := s.notes.Receipt(p.call)
			settle, status := `{"effect":"effect_confirmed","receipt_ref":"`+receipt+`"}`, 200
			reason := "effect_confirmed"
			if !marked {
				settle, status, reason = `{"effect":"no_effect","receipt_ref":"checked-1"}`, 502, "no_effect"
			}
			if marked != (fault == service.After) {
				t.Fatalf("marked %t", marked)
			}
			want(t, s.otto.do("POST", "/api/v1/calls/"+p.call+"/reconcile", settle), 200, reason)
			want(t, s.resume(p, body), status, reason)
			if got := s.history(p.call); !strings.HasSuffix(got, "call.permitted call.unknown call.reconciled") {
				t.Errorf("history %s", got)
			}
			s.checkLedger()
		})
	}
}

// A changed row cannot pair a connector with the target and the
// credentials of another one, and admin apply refuses the pair.
func TestConnectorTargetMismatch(t *testing.T) {
	s := newShelved(t)
	body := noteBody(notes.WriteTool, "blue/7")
	p, q := s.ask(body), s.ask(closeBody)
	s.approve(p)
	s.approve(q)
	for name, file := range map[string]string{
		"notes on the ticket service":   strings.Replace(notesIntegration, `"shelf"`, `"lab"`, 1),
		"tickets on the notes service":  strings.Replace(ticketsIntegration, `"target_ref":"lab"`, `"target_ref":"shelf"`, 1),
		"connector that does not exist": strings.Replace(notesIntegration, "notes@1", "notes@2", 1),
	} {
		path := filepath.Join(t.TempDir(), "changes.json")
		write(t, path, `{"people":[],"integrations":`+file+`}`)
		if done, err := apply(t.Context(), s.config, path); err == nil {
			t.Errorf("%s was accepted: %v", name, done)
		}
	}
	s.rewrite(`UPDATE aegis.integration_revisions r SET target_ref = CASE r.connector WHEN 'notes@1' THEN 'lab' ELSE 'shelf' END,
		read_credential = CASE r.connector WHEN 'notes@1' THEN 'reader' ELSE 'r' END, write_credential = CASE r.connector WHEN 'notes@1' THEN 'closer' ELSE 'w' END
		WHERE r.connector IN ('notes@1', 'tickets@1') AND $1`, true)
	s.start()
	for _, r := range []reply{s.call(noteBody(notes.ReadTool, "blue/7")), s.call(getBody)} {
		want(t, r, 503, "dispatch_disabled")
	}
	for _, r := range []reply{s.resume(p, body), s.resume(q, closeBody)} {
		want(t, r, 409, "approval_invalidated")
	}
	s.sent(0)
}

// A crash and equal requests at the same time send a write of the second
// connector at most once.
func TestSecondConnectorSendsOnce(t *testing.T) {
	body := noteBody(notes.WriteTool, "blue/7")
	t.Run("lost permit", func(t *testing.T) {
		var cut *cutter
		s := newShelved(t, behind(t, &cut))
		p := s.ask(body)
		s.approve(p)
		done := cut.cut(lost)
		want(t, s.resume(p, body), 503, "storage_unavailable")
		finished(t, done)
		want(t, s.resume(p, body), 502, "dispatch_expired")
		s.sent(0)
		s.checkLedger()
	})
	t.Run("outcome not recorded", func(t *testing.T) {
		s := newShelved(t)
		p := s.ask(body)
		s.approve(p)
		s.exec(`ALTER TABLE aegis.events ADD CONSTRAINT broken CHECK (kind <> 'call.succeeded') NOT VALID`)
		want(t, s.resume(p, body), 504, "outcome_unknown")
		s.start()
		if err := s.app.core.Sweep(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		want(t, s.resume(p, body), 504, "outcome_unknown")
		want(t, s.call(body), 409, "write_unresolved")
		s.sent(0, "PUT /shelves/blue/notes/7/read write")
	})
	t.Run("equal requests", func(t *testing.T) {
		s := newShelved(t)
		p := s.ask(body)
		s.approve(p)
		start := make(chan struct{})
		var group sync.WaitGroup
		for range 8 {
			group.Go(func() {
				<-start
				if r := s.resume(p, body); r.json["call_id"] != p.call || r.json["state"] == "approved" {
					t.Errorf("resume: %d %s", r.status, r.body)
				}
			})
		}
		close(start)
		group.Wait()
		s.sent(0, "PUT /shelves/blue/notes/7/read write")
		s.checkLedger()
	})
}

// A release with another version of the connector, or without it, sends
// nothing for a review that was approved before. The tickets keep working.
func TestConnectorChangedDuringReview(t *testing.T) {
	body := noteBody(notes.WriteTool, "blue/7")
	for name, x := range map[string]struct {
		status int
		reason string
		change func(*Config)
	}{
		"changed tool": {503, "dispatch_disabled", func(c *Config) {
			changed := notes.Connector
			changed.Tools = slices.Clone(changed.Tools)
			for i := range changed.Tools {
				changed.Tools[i].OutputSchema = []byte(`{"type":"object","properties":{"status":{"type":"string"}}}`)
			}
			c.connectors = append(connectors.BuiltIn(), changed)
		}},
		"target of another name": {503, "dispatch_disabled", func(c *Config) {
			c.Targets = maps.Clone(c.Targets)
			c.Targets["shelf-2"] = c.Targets["shelf"]
			delete(c.Targets, "shelf")
		}},
		// Aegis asks the connector before the permit, so the approval ends.
		"shelf not listed any more": {409, "approval_invalidated", func(c *Config) {
			c.Targets = maps.Clone(c.Targets)
			target := c.Targets["shelf"]
			target.Settings = []byte(`{"shelves":["green"]}`)
			c.Targets["shelf"] = target
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelved(t)
			p := s.ask(body)
			s.approve(p)
			x.change(&s.config)
			s.start()
			want(t, s.resume(p, body), x.status, x.reason)
			want(t, s.call(getBody), 200, "completed")
			s.sent(1)
			s.checkLedger()
		})
	}
	t.Run("connector removed", func(t *testing.T) {
		s := newShelved(t)
		p := s.ask(body)
		s.approve(p)
		// The same configuration file, so its target names a connector that this
		// release does not have.
		with := s.config
		s.config.connectors = nil
		s.start()
		if got := s.logs.String(); !strings.Contains(got, `"msg":"target names a connector that this release does not have, so nothing is sent to it","target":"shelf","connector":"notes@1"`) {
			t.Errorf("log: %s", got)
		}
		want(t, s.resume(p, body), 400, "invalid_request")
		want(t, s.call(getBody), 200, "completed")
		if r := s.otto.do("GET", "/api/v1/calls/"+p.call, ""); r.json["state"] != "approved" || r.json["tool"] != "note.write" || r.json["resource"] != "blue/7" {
			t.Errorf("the stored call: %s", r.body)
		}
		if item := s.otto.integration("lab-notes"); item["tool_set"] != "unknown" || item["dispatch_enabled"] != false || fmt.Sprint(item["tools"]) != "[]" {
			t.Errorf("the integration: %v", item)
		}
		s.sent(1)
		s.checkLedger()
		// Back on the release that knows it, the same grant still works once.
		s.config = with
		s.start()
		want(t, s.resume(p, body), 200, "completed")
		s.checkLedger()
	})
}

// move is the request of a synthetic write. Its author chooses what a decision
// covers. As an exchange it notes what it is asked to send and refuses it.
type move struct {
	ID              *string `json:"case_id"`
	Team            *string `json:"team"`
	fields, summary map[string]any
}

func (m move) Fields() map[string]any  { return m.fields }
func (m move) Summary() map[string]any { return m.summary }

type mover struct{ asked *[]string }

func (m mover) Lists(string, model.Arguments) bool { return true }

func (m mover) Request(in ports.Invocation) (spec.Request, error) {
	args := in.Action.Args.(move)
	*m.asked = append(*m.asked, *args.ID+" to "+*args.Team)
	return spec.Request{}, errors.New("nothing is sent")
}

func (m mover) Outcome(ports.Invocation, spec.Reply) ports.Outcome { return spec.Unknown() }

// moves adds the write to the ticket connector and applies the new set.
func (c *reviewed) moves(choose func(id, team string) (fields, summary map[string]any)) *[]string {
	c.t.Helper()
	asked := new([]string)
	release := ticketsWith(append(tickets.Tools(), ports.Tool{
		Name: "case.move", Title: "Move case", Description: "Synthetic.", Effect: model.Write, MinimumDecision: model.RequireApproval, Since: 2, ResourceField: "case_id",
		InputSchema:  []byte(`{"type":"object","additionalProperties":false,"required":["case_id","team"],"properties":{"case_id":{"type":"string"},"team":{"type":"string"}}}`),
		OutputSchema: []byte(`{"type":"object","properties":{"case_id":{"type":"string"}}}`),
		Decode: func(raw []byte) (model.Arguments, error) {
			var in move
			if err := strict.Decode(raw, &in); err != nil {
				return nil, err
			}
			if in.ID == nil || in.Team == nil {
				return nil, strict.Fail(strict.InvalidValue)
			}
			in.fields, in.summary = choose(*in.ID, *in.Team)
			return in, nil
		},
	}))
	release.Build = func([]byte) (spec.Exchange, error) { return mover{asked}, nil }
	c.release(release)
	c.apply(`{"people":[],"integrations":` + ticketsIntegration + `}`)
	return asked
}

func moveBody(team string) string {
	return `{"integration_id":"lab-tickets","tool":"case.move","arguments":{"case_id":"CASE-7","team":"` + team + `"}}`
}

func wholeMove(id, team string) (_, _ map[string]any) {
	m := map[string]any{"case_id": id, "team": team}
	return m, m
}

// A request that no event could hold is refused with an event, also if the
// policy has no rule for it.
func TestRequestThatNoEventHolds(t *testing.T) {
	c := newReviewed(t)
	c.moves(wholeMove)
	want(t, c.call(moveBody("network")), 403, "no_grant")
	events := c.count(`SELECT count(*) FROM aegis.events`)
	for i, team := range []string{strings.Repeat("a", 257), `net\u0000work`} {
		want(t, c.call(moveBody(team)), 400, "invalid_request")
		if n := c.count(`SELECT count(*) FROM aegis.events`); n != events+i+1 {
			t.Errorf("%.10q left %d events", team, n-events-i)
		}
	}
}

// An approval covers the whole request, also if the author of a connector
// forgot an argument.
func TestDecisionCoversTheRequest(t *testing.T) {
	c := newReviewed(t)
	asked := c.moves(wholeMove)
	if r := c.grant(c.otto, "triage-bot case.move require_approval"); r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	p := c.ask(moveBody("network"))
	c.approve(p)
	if r := c.resume(p, moveBody("access")); r.status == 200 || len(*asked) != 0 {
		t.Errorf("changed after the approval: %d %s, asked for %q", r.status, r.body, *asked)
	}
	c.resume(p, moveBody("network"))
	if !slices.Equal(*asked, []string{"CASE-7 to network"}) {
		t.Errorf("asked for %q", *asked)
	}

	for name, forget := range map[string]func(id, team string) (_, _ map[string]any){
		"not bound": func(id, _ string) (_, _ map[string]any) { m := map[string]any{"case_id": id}; return m, m },
		"not shown": func(id, team string) (_, _ map[string]any) {
			return map[string]any{"case_id": id, "team": team}, map[string]any{"case_id": id}
		},
		"cut": func(id, team string) (_, _ map[string]any) { return wholeMove(id, team[:3]) },
	} {
		asked := c.moves(forget)
		key := header("Idempotency-Key", uuid.New().String())
		r := c.call(moveBody("network"), key)
		if r.status == 202 {
			p := pending{key: key, call: r.json["call_id"].(string), approval: r.json["approval_id"].(string)}
			c.approve(p)
			c.resume(p, moveBody("netbook"))
			t.Errorf("%s: approved for network, asked for %q", name, *asked)
			continue
		}
		want(t, r, 400, "invalid_request")
	}
}
