// Package connectors lists the connectors that exist only for tests. No
// released binary contains them.
package connectors

import (
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/tests/connectors/notes"
)

// All lists them, one per line.
func All() []spec.Connector {
	return []spec.Connector{
		notes.Connector,
	}
}
