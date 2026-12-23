package connectors

import (
	"context"
	"sync/atomic"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// DisabledKind marks an integration revision that cannot dispatch.
const DisabledKind = "disabled@1"

// Disabled refuses and counts every invocation. It is the second safeguard
// behind the policy decision.
type Disabled struct{ attempts atomic.Int64 }

// Invoke always reports a definite failure without any effect.
func (d *Disabled) Invoke(context.Context, ports.Invocation) ports.Outcome {
	d.attempts.Add(1)
	return ports.Outcome{Status: ports.OutcomeFailed, Reason: model.ReasonDispatchDisabled}
}

// Attempts returns how often the connector was called. It should stay zero.
func (d *Disabled) Attempts() int64 { return d.attempts.Load() }
