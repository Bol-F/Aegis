package connectors

import (
	"crypto/x509"
	"errors"
	"net/netip"
	"slices"
	"sync"

	"github.com/Bol-F/Aegis/internal/connectors/tickets"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Target is one destination from the operator's process configuration.
type Target struct {
	Origin   string
	RootCAs  *x509.CertPool
	Networks []netip.Prefix
	// Credentials maps the names used by integration revisions to values.
	Credentials map[string]string
}

// Registry resolves integration revisions to connectors. The database supplies
// only names, so it cannot introduce a destination or a credential.
type Registry struct {
	catalog  *Catalog
	targets  map[string]Target
	disabled Disabled

	mu      sync.Mutex
	clients map[clientKey]*tickets.Client
}

type clientKey struct{ target, read, write string }

var _ ports.Connectors = (*Registry)(nil)

// NewRegistry checks every target once at startup.
func NewRegistry(catalog *Catalog, targets map[string]Target) (*Registry, error) {
	for name, t := range targets {
		if _, err := tickets.New(tickets.Target{Origin: t.Origin, RootCAs: t.RootCAs, Networks: t.Networks}); err != nil {
			return nil, errors.New("target " + name + ": " + err.Error())
		}
		for credential, value := range t.Credentials {
			if credential == "" || value == "" {
				return nil, errors.New("target " + name + " has an empty credential")
			}
		}
	}
	return &Registry{catalog: catalog, targets: targets, clients: map[clientKey]*tickets.Client{}}, nil
}

// Credential reports whether a named credential is available for a target.
func (r *Registry) Credential(target, name string) bool {
	return name != "" && r.targets[target].Credentials[name] != ""
}

// Enabled reports whether the tool can be dispatched on this revision.
func (r *Registry) Enabled(in ports.Integration, tool string) bool {
	t, known := r.catalog.Tool(tool)
	_, configured := r.targets[in.TargetRef]
	// A changed or a new tool needs a new integration revision.
	applied, _ := r.catalog.Applied(in)
	if !known || !configured || in.Connector != tickets.Kind || !slices.Contains(applied, tool) {
		return false
	}
	if t.Effect == model.Read {
		return r.Credential(in.TargetRef, in.ReadCredential)
	}
	return r.Credential(in.TargetRef, in.WriteCredential)
}

// For returns the connector of a revision. Unknown kinds get the connector
// that refuses everything.
func (r *Registry) For(in ports.Integration) (ports.Connector, error) {
	target, ok := r.targets[in.TargetRef]
	if !ok || in.Connector != tickets.Kind {
		return &r.disabled, nil
	}
	key := clientKey{in.TargetRef, in.ReadCredential, in.WriteCredential}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[key]; ok {
		return c, nil
	}
	c, err := tickets.New(tickets.Target{Origin: target.Origin, RootCAs: target.RootCAs, Networks: target.Networks,
		ReadCredential: target.Credentials[in.ReadCredential], WriteCredential: target.Credentials[in.WriteCredential]})
	if err != nil {
		return nil, err
	}
	r.clients[key] = c
	return c, nil
}
