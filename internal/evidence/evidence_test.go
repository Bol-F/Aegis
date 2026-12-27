package evidence

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	json "encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/Bol-F/Aegis/internal/model"
)

// These seeds exist only in this test.
var (
	testSeed  = bytes.Repeat([]byte{7}, 32)
	otherSeed = bytes.Repeat([]byte{9}, 32)
	tenant    = uuid.MustParse("aaaaaaaa-0000-4000-8000-000000000001")
	epoch     = time.Date(2026, 12, 22, 12, 0, 2, 143000000, time.UTC)
)

// memory is an in-memory ledger.
type memory struct {
	head model.Head
	rows []Record
}

func (m *memory) LockHead(context.Context) (model.Head, error) { return m.head, nil }

func (m *memory) AppendEvent(_ context.Context, payload, tag []byte) error {
	m.rows = append(m.rows, Record{Payload: payload, Tag: tag})
	m.head.Seq++
	m.head.Tag = tag
	m.head.Now = m.head.Now.Add(time.Second)
	return nil
}

func signer(t *testing.T, seed []byte) *Signer {
	t.Helper()
	s, err := NewSigner(seed)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func chain(t *testing.T, n int) *memory {
	t.Helper()
	s := signer(t, testSeed)
	m := &memory{head: model.Head{Tag: GenesisTag(), KeyID: s.KeyID(), Now: epoch}}
	w := NewWriter(tenant, s)
	for i := range n {
		if err := w.Append(context.Background(), m, sampleEvent(i)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func sampleEvent(i int) model.Event {
	id := func(prefix string) *uuid.UUID {
		return model.Ptr(uuid.MustParse(fmt.Sprintf("%s-0000-4000-8000-%012d", prefix, i+1)))
	}
	return model.Event{
		EventID: *id("eeeeeeee"), RequestID: id("99999999"), ActorType: model.ActorAgent, ActorID: model.Ptr("a1"),
		CredentialID: id("cccccccc"), Kind: model.KindCallDenied, CallID: id("dddddddd"), AgentID: id("bbbbbbbb"),
		Tool: model.Ptr("incident.close"), IntegrationID: id("ffffffff"), IntegrationRevision: model.Ptr(1),
		PolicyRevision: model.Ptr(1), PolicyDigest: model.Ptr("d1"), MatchedRules: []string{"block-close"},
		Decision: model.Ptr(model.Deny), State: model.Ptr(model.StateDenied), Reason: model.Ptr(model.Reason("close_forbidden")),
		SafeSummary: map[string]any{"incident_id": "INC-1042", "expected_version": 7, "resolution": "resolved"},
	}
}

func export(t *testing.T, rows []Record, first int64, previous []byte) string {
	t.Helper()
	var b bytes.Buffer
	line, err := json.Marshal(ManifestFor(tenant, first, first+int64(len(rows))-1, previous, epoch))
	if err != nil {
		t.Fatal(err)
	}
	b.Write(append(line, '\n'))
	for _, r := range rows {
		if err := WriteLine(&b, r); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

func headAt(m *memory, seq int, keyID string) *SavedHead {
	return position(tenant, int64(seq), m.rows[seq-1].Tag, keyID)
}

func trust(t *testing.T, signers ...*Signer) Trusted {
	t.Helper()
	var keys [][]byte
	for _, s := range signers {
		keys = append(keys, s.Public())
	}
	out, err := NewTrusted(keys...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// P1-EV-01. A change here means that the persisted format changed.
func TestFrozenFormat(t *testing.T) {
	m := chain(t, 1)
	const want = `{"actor_id":"a1","actor_type":"agent","agent_id":"bbbbbbbb-0000-4000-8000-000000000001","approval_id":null,"at":"2026-12-22T12:00:02.143000Z","call_id":"dddddddd-0000-4000-8000-000000000001","credential_id":"cccccccc-0000-4000-8000-000000000001","decision":"deny","event_id":"eeeeeeee-0000-4000-8000-000000000001","integration_id":"ffffffff-0000-4000-8000-000000000001","integration_revision":1,"key_id":"KEYID","kind":"call.denied","matched_rules":["block-close"],"policy_digest":"d1","policy_revision":1,"prev_tag":"ZERO","reason":"close_forbidden","request_id":"99999999-0000-4000-8000-000000000001","safe_summary":{"expected_version":7,"incident_id":"INC-1042","resolution":"resolved"},"schema":"aegis.event.v1","seq":"1","signal_codes":[],"state":"denied","target_receipt_ref":null,"tenant_id":"aaaaaaaa-0000-4000-8000-000000000001","tool":"incident.close"}`
	s := signer(t, testSeed)
	expected := strings.NewReplacer("KEYID", s.KeyID(), "ZERO", strings.Repeat("00", 64)).Replace(want)
	if got := string(m.rows[0].Payload); got != expected {
		t.Fatalf("canonical bytes changed\n got %s\nwant %s", got, expected)
	}
	// Check the signature with the standard library only.
	msg := append([]byte("aegis.event.v1\x00"), expected...)
	pub := ed25519.NewKeyFromSeed(testSeed).Public().(ed25519.PublicKey)
	if !ed25519.Verify(pub, msg, m.rows[0].Tag) {
		t.Fatal("signature does not cover the documented message")
	}
	const wantKeyID, wantTag = "4d0f31d590a5f9ad", "772b0a670df26de8fe62bdfcf7ece87422d7f9de890d11d242c3e7326c33ed3a617a992eeb5185ace8da9996edb03e41c67ee7693a0bc87a60f9d0df60e91806"
	if s.KeyID() != wantKeyID || hex.EncodeToString(m.rows[0].Tag) != wantTag {
		t.Fatalf("fixture changed: key %s tag %s", s.KeyID(), hex.EncodeToString(m.rows[0].Tag))
	}
}

func TestVerify(t *testing.T) {
	s, stranger := signer(t, testSeed), signer(t, otherSeed)
	m := chain(t, 5)
	good := export(t, m.rows, 1, GenesisTag())
	lines := strings.SplitAfter(strings.TrimSuffix(good, "\n"), "\n")
	join := func(parts ...string) string { return strings.Join(parts, "") }
	fixManifest := func(text string, last int) string {
		return strings.Replace(text, `"last_seq":"5"`, fmt.Sprintf(`"last_seq":"%d"`, last), 1)
	}
	resign := func() string {
		forged := chain(t, 2)
		w := NewWriter(tenant, stranger)
		forged.head.KeyID = stranger.KeyID()
		if err := w.Append(context.Background(), forged, sampleEvent(2)); err != nil {
			t.Fatal(err)
		}
		return export(t, forged.rows, 1, GenesisTag())
	}

	cases := []struct {
		name   string
		in     string
		keys   Trusted
		head   *SavedHead
		status Status
		bad    int64
	}{
		{"valid", good, trust(t, s), headAt(m, 3, s.KeyID()), Verified, 0},
		{"valid at the last event", good, trust(t, s), headAt(m, 5, s.KeyID()), Verified, 0},
		{"edited event", strings.Replace(good, `"seq":"3"`, `"seq":"3","tool":"x"`, 1), trust(t, s), headAt(m, 5, s.KeyID()), Mismatch, 3},
		{"edited value", strings.Replace(good, "close_forbidden", "close_forgotten", 1), trust(t, s), headAt(m, 5, s.KeyID()), Mismatch, 1},
		{"reordered", join(lines[0], lines[1], lines[3], lines[2], lines[4], lines[5]), trust(t, s), headAt(m, 5, s.KeyID()), Mismatch, 2},
		{"missing event", join(lines[0], lines[1], lines[2], lines[4], lines[5]), trust(t, s), headAt(m, 5, s.KeyID()), Mismatch, 3},
		{"cut off", join(lines[0], lines[1], lines[2]), trust(t, s), headAt(m, 5, s.KeyID()), Mismatch, 3},
		{"cut off with a matching manifest", fixManifest(join(lines[0], lines[1], lines[2]), 2), trust(t, s), headAt(m, 5, s.KeyID()), Mismatch, 3},
		{"different saved head", good, trust(t, s), position(tenant, 3, m.rows[3].Tag, s.KeyID()), Mismatch, 3},
		{"head of another tenant", good, trust(t, s), &SavedHead{Format: HeadFormat, TenantID: uuid.New(), Seq: "3", Tag: hex.EncodeToString(m.rows[2].Tag)}, Mismatch, 0},
		{"no key", good, Trusted{}, headAt(m, 3, s.KeyID()), Incomplete, 0},
		{"no head", good, trust(t, s), nil, Incomplete, 0},
		{"no export", "", trust(t, s), headAt(m, 3, s.KeyID()), Incomplete, 0},
		{"wrong trusted key", good, trust(t, stranger), headAt(m, 3, s.KeyID()), Mismatch, 1},
		{"event signed by another key", resign(), trust(t, s, stranger), headAt(chain(t, 2), 2, s.KeyID()), Mismatch, 3},
		{"range missing before the export", export(t, m.rows[3:], 4, m.rows[2].Tag), trust(t, s), headAt(m, 2, s.KeyID()), Incomplete, 0},
		{"range after the saved head", export(t, m.rows[3:], 4, m.rows[2].Tag), trust(t, s), headAt(m, 3, s.KeyID()), Verified, 0},
		{"range that does not continue the head", export(t, m.rows[3:], 4, m.rows[1].Tag), trust(t, s), headAt(m, 3, s.KeyID()), Mismatch, 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Verify(c.keys, c.head, strings.NewReader(c.in))
			if got.Status != c.status || got.BadSeq != c.bad {
				t.Fatalf("got %+v, want %s at %d", got, c.status, c.bad)
			}
		})
	}
}

// A stored record that Aegis could not have written is a mismatch, never an
// export that cannot be read.
func TestImpossibleRecords(t *testing.T) {
	s := signer(t, testSeed)
	for name, change := range map[string]func(*Record){
		"own tag": func(r *Record) { r.Payload = []byte(strings.Replace(string(r.Payload), "{", `{"tag":"00",`, 1)) },
		"too large": func(r *Record) {
			r.Payload = []byte(strings.Replace(string(r.Payload), "{", `{"x":"`+strings.Repeat("é", 1<<20)+`",`, 1))
		},
		"not JSON":    func(r *Record) { r.Payload = []byte("\xff{") },
		"not object":  func(r *Record) { r.Payload = []byte(`["x"]`) },
		"empty":       func(r *Record) { r.Payload = []byte(`{}`) },
		"short tag":   func(r *Record) { r.Tag = r.Tag[:8] },
		"wrong value": func(r *Record) { r.Payload = []byte(strings.Replace(string(r.Payload), "INC-1042", "INC-1043", 1)) },
	} {
		m := chain(t, 3)
		head := headAt(m, 3, s.KeyID())
		change(&m.rows[1])
		if got := Verify(trust(t, s), head, strings.NewReader(export(t, m.rows, 1, GenesisTag()))); got.Status != Mismatch || got.BadSeq != 2 {
			t.Errorf("%s: %+v", name, got)
		}
		if got := Check(m.rows[1], 2, keyring(t, s)); got != Forged {
			t.Errorf("%s: check says %d", name, got)
		}
		if got := Check(m.rows[0], 1, keyring(t, s)); got != Authentic {
			t.Errorf("%s: the neighbour is %d", name, got)
		}
	}
	good := chain(t, 1)
	long := export(t, good.rows, 1, GenesisTag()) + strings.Repeat("x", 1<<20) + "\n"
	if got := Verify(trust(t, s), headAt(good, 1, s.KeyID()), strings.NewReader(long)); got.Status != Mismatch || got.BadSeq != 2 {
		t.Errorf("an endless line: %+v", got)
	}
	if got := Check(good.rows[0], 1, keyring(t, signer(t, otherSeed))); got != Foreign {
		t.Errorf("another key: %d", got)
	}
}

// Ranges can be checked one after another, also before the saved head.
func TestWalk(t *testing.T) {
	s := signer(t, testSeed)
	m := chain(t, 6)
	part := func(first, last int) *strings.Reader {
		previous := GenesisTag()
		if first > 1 {
			previous = m.rows[first-2].Tag
		}
		return strings.NewReader(export(t, m.rows[first-1:last], int64(first), previous))
	}
	w := Walk(trust(t, s), headAt(m, 5, s.KeyID()))
	for i, x := range []struct {
		first, last int
		want        Status
	}{{1, 2, Incomplete}, {3, 4, Incomplete}, {5, 6, Verified}, {7, 6, Verified}} {
		if got := w.Next(part(x.first, x.last)); got.Status != x.want {
			t.Fatalf("range %d: %+v", i, got)
		}
	}
	if w.At().Seq != "6" {
		t.Errorf("ended at %s", w.At().Seq)
	}
	w = Walk(trust(t, s), headAt(m, 5, s.KeyID()))
	w.Next(part(1, 2))
	if got := w.Next(part(4, 6)); got.Status != Mismatch {
		t.Errorf("a gap: %+v", got)
	}
	w = Walk(trust(t, s), headAt(m, 5, s.KeyID()))
	w.Next(part(1, 4))
	if got := w.Next(part(5, 4)); got.Status != Mismatch || got.BadSeq != 5 {
		t.Errorf("an end before the saved head: %+v", got)
	}
}

func TestVerifyKeyRotation(t *testing.T) {
	old, next := signer(t, testSeed), signer(t, otherSeed)
	m := chain(t, 2)
	rotation := model.Event{ActorType: model.ActorOffline, Kind: model.KindAuditKeyRotated, SafeSummary: map[string]any{"new_key_id": next.KeyID()}}
	if err := NewWriter(tenant, old).Append(context.Background(), m, rotation); err != nil {
		t.Fatal(err)
	}
	m.head.KeyID = next.KeyID()
	if err := NewWriter(tenant, old).Append(context.Background(), m, sampleEvent(3)); err == nil {
		t.Fatal("the retired key could still append")
	}
	if err := NewWriter(tenant, next).Append(context.Background(), m, sampleEvent(3)); err != nil {
		t.Fatal(err)
	}
	text, head := export(t, m.rows, 1, GenesisTag()), headAt(m, 2, old.KeyID())
	if got := Verify(trust(t, old, next), head, strings.NewReader(text)); got.Status != Verified || got.Last.KeyID != next.KeyID() {
		t.Fatalf("with both keys: %+v", got)
	}
	if got := Verify(trust(t, old), head, strings.NewReader(text)); got.Status != Incomplete || got.BadSeq != 4 {
		t.Fatalf("without the new key: %+v", got)
	}
}

// M5: a ledger that starts right after the saved head goes on with the key of
// that head. Whoever holds a retired key could otherwise replace the rest.
func TestRetiredKeyAfterRemoval(t *testing.T) {
	old, next := signer(t, testSeed), signer(t, otherSeed)
	m := chain(t, 1)
	add := func(s *Signer, m *memory, e model.Event) {
		t.Helper()
		m.head.KeyID = s.KeyID()
		if err := NewWriter(tenant, s).Append(context.Background(), m, e); err != nil {
			t.Fatal(err)
		}
	}
	add(old, m, model.Event{ActorType: model.ActorOffline, Kind: model.KindAuditKeyRotated, SafeSummary: map[string]any{"new_key_id": next.KeyID()}})
	head := headAt(m, 2, next.KeyID())
	for name, c := range map[string]struct {
		by   *Signer
		want Status
	}{"the present key": {next, Verified}, "the retired key": {old, Mismatch}} {
		// The removal ends at the saved head, or claims to go beyond it.
		for _, beyond := range []int64{0, 5} {
			rest := &memory{head: m.head}
			if beyond > 0 {
				rest.head.Seq, rest.head.Tag = rest.head.Seq+beyond, bytes.Repeat([]byte{7}, TagSize)
				if c.want == Verified {
					c.want = Incomplete // The saved head is an old copy.
				}
			}
			start := position(tenant, rest.head.Seq, rest.head.Tag, "")
			add(c.by, rest, model.Event{ActorType: model.ActorOffline, Kind: model.KindLedgerTrimmed, SafeSummary: map[string]any{model.SummaryRemovedSeq: start.Seq, model.SummaryRemovedTag: start.Tag}})
			add(c.by, rest, sampleEvent(4))
			first, _ := parseSeq(start.Seq)
			tag, _ := hex.DecodeString(start.Tag)
			if got := Walk(trust(t, old, next), head).Next(strings.NewReader(export(t, rest.rows, first+1, tag))); got.Status != c.want {
				t.Errorf("%s, %d beyond: %+v", name, beyond, got)
			}
		}
	}
}

func keyring(t *testing.T, s *Signer, retired ...Retired) Keyring {
	t.Helper()
	out, err := NewKeyring(s.Public(), retired...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// M2.7: a retired key proves only the events from before its replacement, and
// an event proves itself only at its own place.
func TestRetiredKey(t *testing.T) {
	old, next := signer(t, testSeed), signer(t, otherSeed)
	m := chain(t, 5) // All signed with the old key.
	keys := keyring(t, next, Retired{old.Public(), 3})
	for i, want := range []Authenticity{Authentic, Authentic, Authentic, Forged, Forged} {
		if got := Check(m.rows[i], int64(i+1), keys); got != want {
			t.Errorf("event %d: %d, want %d", i+1, got, want)
		}
	}
	if got := Check(m.rows[1], 3, keys); got != Forged {
		t.Errorf("an event in another place: %d", got)
	}
	if got := Check(m.rows[1], 2, keyring(t, next)); got != Foreign {
		t.Errorf("without the retired key: %d", got)
	}
	text := export(t, m.rows, 1, GenesisTag())
	if _, err := Find(strings.NewReader(text), keys, tenant, 3); err != nil {
		t.Error(err)
	}
	if _, err := Find(strings.NewReader(text), keys, tenant, 4); err == nil {
		t.Error("a later event of the retired key was found")
	}

	// Of three keys each has its own range.
	third := signer(t, bytes.Repeat([]byte{11}, 32))
	keys = keyring(t, third, Retired{next.Public(), 4}, Retired{old.Public(), 2})
	for i, want := range []Authenticity{Authentic, Authentic, Forged, Forged, Forged} {
		if got := Check(m.rows[i], int64(i+1), keys); got != want {
			t.Errorf("event %d of three keys: %d, want %d", i+1, got, want)
		}
	}
}

func TestSummaryRefusesNestedAndLongValues(t *testing.T) {
	m := chain(t, 0)
	w := NewWriter(tenant, signer(t, testSeed))
	record := func(summary map[string]any) error {
		return w.Append(context.Background(), m, model.Event{Kind: "x", ActorType: "system", SafeSummary: summary})
	}
	for name, v := range map[string]any{"nested": map[string]any{"a": 1}, "list": []string{"a"}, "long": strings.Repeat("a", 257), "float": 1.5, "rounded": 1<<53 + 1, "rounded down": -1<<53 - 1, "NUL": "a\x00", "cut letter": "\xd0"} {
		if err := record(map[string]any{name: v}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	summary := map[string]any{}
	for i := range 17 {
		summary[strconv.Itoa(i)] = i
	}
	if err := record(summary); err == nil {
		t.Error("17 fields were accepted")
	}
	if len(m.rows) != 0 {
		t.Fatal("a refused event was stored")
	}
	delete(summary, "16")
	if err := record(summary); err != nil {
		t.Errorf("16 fields: %v", err)
	}
}

func TestSignerNeverPrintsItsKey(t *testing.T) {
	s := signer(t, testSeed)
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(format, s); strings.Contains(out, "7 7 7") || strings.Contains(out, "0x7, 0x7") || strings.Contains(out, hex.EncodeToString(testSeed)) {
			t.Errorf("%s prints key material", format)
		}
	}
}
