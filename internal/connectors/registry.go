package connectors

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"sync"

	"github.com/Bol-F/Aegis/internal/connectors/outbound"
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Target is one destination from the operator's process configuration.
type Target struct {
	// Connector is the kind that this target speaks. An integration of another
	// kind cannot use it, so a changed row cannot send a credential with a
	// request that it was not made for. Empty means the original connector.
	Connector string
	// Settings belong to the connector. Nil means none.
	Settings []byte
	Origin   string
	RootCAs  *x509.CertPool
	// Networks are the approved addresses. Public stands for every address on the
	// internet instead.
	Networks []netip.Prefix
	Public   bool
	// Credentials maps the names used by integration revisions to values.
	Credentials map[string]string
}

// Registry resolves integration revisions to connectors. The database supplies
// only names, so it cannot introduce a destination or a credential.
type Registry struct {
	catalog  *Catalog
	targets  map[string]target
	disabled Disabled
	log      *slog.Logger
}

// target is ready for use and never changes.
type target struct {
	kind        string
	exchange    spec.Exchange // nil if this release does not have the connector
	client      *outbound.Client
	credentials map[string]string
	// step is held while the connector works and until its answer is copied, so
	// it may use its storage again. All targets of a kind share it, because a
	// package can share storage between them.
	step *sync.Mutex
}

var _ ports.Connectors = (*Registry)(nil)

// NewRegistry checks every target once at startup. A target of a connector that
// this release does not have only closes its own integrations, so a rollback
// needs no other configuration file.
func NewRegistry(catalog *Catalog, targets map[string]Target, log *slog.Logger) (*Registry, error) {
	r := &Registry{catalog: catalog, targets: map[string]target{}, log: log}
	steps := map[string]*sync.Mutex{}
	for name, t := range targets {
		fail := func(err error) (*Registry, error) { return nil, fmt.Errorf("target %s: %w", name, err) }
		kind, exchange, err := catalog.speak(t.Connector, t.Settings)
		if errors.Is(err, errUnknown) && kindPattern.MatchString(kind) {
			log.Warn("target names a connector that this release does not have, so nothing is sent to it", "target", name, "connector", kind)
		} else if err != nil {
			return fail(err)
		}
		client, err := outbound.New(outbound.Address{Origin: t.Origin, RootCAs: t.RootCAs, Networks: t.Networks, Public: t.Public, ReplyLimit: catalog.replies[kind]})
		if err != nil {
			return fail(err)
		}
		for credential, value := range t.Credentials {
			if credential == "" || value == "" {
				return fail(errors.New("a credential is empty"))
			}
		}
		if steps[kind] == nil {
			steps[kind] = new(sync.Mutex)
		}
		r.targets[name] = target{kind, exchange, client, t.Credentials, steps[kind]}
	}
	return r, nil
}

var errUnknown = errors.New("the connector is unknown")

// speak builds the connector of a target.
func (c *Catalog) speak(kind string, settings []byte) (string, spec.Exchange, error) {
	if kind == "" {
		kind = original
	}
	if !c.Knows(kind) {
		return kind, nil, fmt.Errorf("%w: %q", errUnknown, kind)
	}
	build := c.builds[kind]
	if build == nil {
		return kind, nil, fmt.Errorf("connector %s has no target", kind)
	}
	exchange, err := build(settings)
	if err == nil && exchange == nil {
		err = fmt.Errorf("connector %s was not built", kind)
	}
	return kind, exchange, err
}

// Fits says why an integration of this kind cannot use a target.
func (c *Catalog) Fits(kind, connector string, settings []byte) error {
	spoken, _, err := c.speak(connector, settings)
	if err == nil && spoken != kind {
		err = fmt.Errorf("the target speaks %s", spoken)
	}
	return err
}

// Credential reports whether a named credential is available for a target.
func (r *Registry) Credential(target, name string) bool {
	return name != "" && r.targets[target].credentials[name] != ""
}

// Reaches reports whether the configuration has the target of a revision and
// it speaks the connector of that revision.
func (r *Registry) Reaches(in ports.Integration) bool {
	t, ok := r.targets[in.TargetRef]
	return ok && t.exchange != nil && t.kind == in.Connector
}

// credential names what an operation needs.
func credential(in ports.Integration, effect model.Effect) string {
	if effect == model.Read {
		return in.ReadCredential
	}
	return in.WriteCredential
}

// Enabled reports whether the tool can be dispatched on this revision.
func (r *Registry) Enabled(in ports.Integration, tool string) bool {
	t, known := r.catalog.Tool(tool)
	// A changed or a new tool needs a new integration revision.
	applied, _ := r.catalog.Applied(in)
	return known && r.Reaches(in) && slices.Contains(applied, tool) && r.Credential(in.TargetRef, credential(in, t.Effect))
}

// Lists reports whether the target of a revision takes the object of a request.
// It sends nothing. A connector that panics lists nothing.
func (r *Registry) Lists(in ports.Integration, tool string, args model.Arguments) (listed bool) {
	if !r.Reaches(in) {
		return false
	}
	t := r.targets[in.TargetRef]
	defer func() {
		if recover() != nil {
			r.log.Error("connector panic", "connector", t.kind, "tool", tool, "step", "lists")
			listed = false
		}
	}()
	t.step.Lock()
	defer t.step.Unlock()
	return t.exchange.Lists(tool, args)
}

// For returns the connector of a revision. A revision that reaches nothing
// gets the connector that refuses everything.
func (r *Registry) For(in ports.Integration) (ports.Connector, error) {
	if !r.Reaches(in) {
		return &r.disabled, nil
	}
	return &call{registry: r, target: r.targets[in.TargetRef], integration: in}, nil
}

// call sends the operations of one integration revision.
type call struct {
	registry    *Registry
	target      target
	integration ports.Integration
}

// Invoke implements ports.Connector.
func (c *call) Invoke(ctx context.Context, in ports.Invocation) ports.Outcome {
	tool, known := c.registry.catalog.Tool(in.Action.Tool)
	if !known || !c.registry.Enabled(c.integration, tool.Name) {
		return spec.Failed(model.ReasonDispatchDisabled)
	}
	request, err := c.request(in)
	if errors.Is(err, errPanic) {
		return spec.Failed(model.ReasonInternal)
	} else if err != nil {
		return spec.Failed(model.ReasonDispatchDisabled)
	}
	reply, failure := c.target.client.Send(ctx, tool.Effect, c.target.credentials[credential(c.integration, tool.Effect)], request)
	if failure != nil {
		return *failure
	}
	return judge(tool.Effect, reply.Status, c.outcome(in, reply))
}

var errPanic = errors.New("the connector panicked")

// request asks the connector what to send. If it panics, nothing was sent.
func (c *call) request(in ports.Invocation) (r spec.Request, err error) {
	defer func() {
		if recover() != nil {
			c.panicked(in, "request")
			err = errPanic
		}
	}()
	c.target.step.Lock()
	defer c.target.step.Unlock()
	r, err = c.target.exchange.Request(in)
	r.Header, r.Body = maps.Clone(r.Header), bytes.Clone(r.Body)
	return r, err
}

// outcome asks the connector what an answer means and copies the result. If the
// connector or one of its values panics, it has said nothing.
func (c *call) outcome(in ports.Invocation, reply spec.Reply) (o ports.Outcome) {
	defer func() {
		if recover() != nil {
			c.panicked(in, "outcome")
			o = ports.Outcome{}
		}
	}()
	c.target.step.Lock()
	defer c.target.step.Unlock()
	o = c.target.exchange.Outcome(in, reply)
	if o.Status == ports.OutcomeSucceeded { // No other outcome has a result.
		o.Result = c.registry.catalog.output[in.Action.Tool].copy(o.Result)
	}
	return o
}

// panicked logs no value, because it can hold data of a request or a target.
func (c *call) panicked(in ports.Invocation, step string) {
	c.registry.log.Error("connector panic", "connector", c.target.kind, "tool", in.Action.Tool, "step", step, "call_id", in.OperationID)
}

// reasons are the failures that a connector may report. No text of a target
// can become a reason.
var reasons = []model.Reason{model.ReasonTargetConflict, model.ReasonTargetInvalid, model.ReasonTargetNotFound,
	model.ReasonTargetRejected, model.ReasonTargetTimeout, model.ReasonTargetUnavailable}

// judge limits what a connector can conclude from an answer. Only a success
// status can confirm a result, and only a client error can rule out the effect
// of a write.
func judge(effect model.Effect, status int, o ports.Outcome) ports.Outcome {
	unclear := spec.Unknown()
	if effect == model.Read {
		unclear = spec.Failed(model.ReasonTargetInvalid)
	}
	switch o.Status {
	case ports.OutcomeSucceeded:
		if effect == model.Read {
			o.ReceiptRef = "" // A read changed nothing that a receipt could prove.
		}
		if status/100 != 2 || o.Result == nil || (effect != model.Read && !spec.ValidReceipt(o.ReceiptRef)) {
			return unclear
		}
		return ports.Outcome{Status: o.Status, Reason: model.ReasonCompleted, Result: o.Result, ReceiptRef: o.ReceiptRef}
	case ports.OutcomeFailed:
		if (effect != model.Read && status/100 != 4) || !slices.Contains(reasons, o.Reason) {
			return unclear
		}
		return spec.Failed(o.Reason)
	default:
		return unclear
	}
}
