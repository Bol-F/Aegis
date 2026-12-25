package connectors

import (
	"crypto/x509"
	"log/slog"
	"net/netip"
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/ports"
)

// A target serves one connector. A target that names none is a ticket service,
// because configuration files from before M2 have no such key.
func TestTargetConnector(t *testing.T) {
	other := connector("other@1", []ports.Tool{synthetic("x.y", 1)})
	other.Build = tickets.Connector.Build
	broken := connector("broken@1", []ports.Tool{synthetic("x.z", 1)})
	c, err := NewCatalog(append(BuiltIn(), other, broken))
	if err != nil {
		t.Fatal(err)
	}
	kind := tickets.Connector.Kind
	target := Target{Origin: "https://target.example", RootCAs: x509.NewCertPool(), Networks: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")}, Credentials: map[string]string{"r": "read", "w": "write"}}
	in := func(kind string) ports.Integration {
		return ports.Integration{Connector: kind, TargetRef: "lab", ReadCredential: "r", WriteCredential: "w", CatalogDigest: c.Digest(kind)}
	}
	for spoken, fits := range map[string]string{"": kind, kind: kind, "other@1": "other@1"} {
		target.Connector = spoken
		r, err := NewRegistry(c, map[string]Target{"lab": target}, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		for _, integration := range []string{kind, "other@1", DisabledKind, "tickets@2", ""} {
			tool := map[string]string{kind: tickets.GetTool, "other@1": "x.y"}[integration]
			want := integration == fits
			if r.Reaches(in(integration)) != want || r.Enabled(in(integration), tool) != want {
				t.Errorf("an integration of %q uses a target of %q: %t", integration, spoken, !want)
			}
			if err := c.Fits(integration, spoken, nil); (err == nil) != want {
				t.Errorf("an integration of %q with a target of %q: %v", integration, spoken, err)
			}
			if used, _ := r.For(in(integration)); (used == ports.Connector(&r.disabled)) == want {
				t.Errorf("an integration of %q gets %T from a target of %q", integration, used, spoken)
			}
		}
	}
	for name, change := range map[string]func(*Target){
		"no connector":           func(x *Target) { x.Connector = "tickets" },
		"disabled connector":     func(x *Target) { x.Connector = DisabledKind },
		"connector without code": func(x *Target) { x.Connector = "broken@1" },
		"settings of another":    func(x *Target) { x.Settings = []byte(`{"canary-4711":1}`) },
		"empty settings":         func(x *Target) { x.Settings = []byte{} },
		"empty credential":       func(x *Target) { x.Credentials = map[string]string{"canary-4711": ""} },
		"plain address":          func(x *Target) { x.Origin = "http://target.example" },
	} {
		x := target
		x.Connector = ""
		change(&x)
		_, err := NewRegistry(c, map[string]Target{"lab": x}, slog.New(slog.DiscardHandler))
		if err == nil || !strings.HasPrefix(err.Error(), "target lab: ") || strings.Contains(err.Error(), "4711") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
