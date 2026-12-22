// Package manage breaks the import rules on purpose. It is never compiled.
package manage

import (
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/Bol-F/Aegis/internal/connectors"
	"github.com/Bol-F/Aegis/internal/evidence"
)

var (
	_ = connectors.NewCatalog
	_ = evidence.Verified
	_ = pgx.Connect
	_ = http.Get
	_ = `SELECT * FROM aegis.calls`
)
