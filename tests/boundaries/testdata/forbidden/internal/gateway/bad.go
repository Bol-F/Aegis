// Package gateway hides a connection behind another name and uses connectors.
package gateway

import (
	. "net/http"

	_ "github.com/Bol-F/Aegis/internal/connectors/other"
	_ "github.com/Bol-F/Aegis/tests/connectors/notes"
)

var _, _ = Get("https://target.example")
