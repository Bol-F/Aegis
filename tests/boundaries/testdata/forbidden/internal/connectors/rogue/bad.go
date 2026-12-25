// Package rogue is a connector that reaches further than it may.
package rogue

import (
	h "net/http"
	"os"

	_ "github.com/Bol-F/Aegis/internal/connectors/other"
	_ "github.com/Bol-F/Aegis/internal/connectors/outbound"
)

var _, _ = h.Get(os.Getenv("X"))

func init() { println("text of a target") }
