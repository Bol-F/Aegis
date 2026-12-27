package connectors

import (
	"github.com/Bol-F/Aegis/internal/connectors/github"
	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/connectors/tickets"
)

// BuiltIn lists the connectors of this release, one per line.
func BuiltIn() []spec.Connector {
	return []spec.Connector{
		tickets.Connector,
		github.Connector,
	}
}

// original is the connector of a target that names none. It was the only one
// when targets could not name theirs.
var original = tickets.Connector.Kind
