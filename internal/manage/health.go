package manage

import (
	"context"
	"net/http"
	"strconv"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
)

type toolBody struct {
	Name    string         `json:"name"`
	Effect  model.Effect   `json:"effect"`
	Minimum model.Decision `json:"minimum_decision"`
}

type integrationBody struct {
	ID              string     `json:"id"`
	UUID            string     `json:"uuid"`
	Revision        int        `json:"revision"`
	Connector       string     `json:"connector"`
	DispatchEnabled bool       `json:"dispatch_enabled"`
	TargetLabel     string     `json:"target_label"`
	ReadCredential  string     `json:"read_credential"`
	WriteCredential string     `json:"write_credential"`
	Tools           []toolBody `json:"tools"`
	MCP             *MCPInfo   `json:"mcp"`
}

// MCPInfo is what a developer needs to connect an MCP client.
type MCPInfo struct {
	URL             string   `json:"url"`
	Issuer          string   `json:"issuer"`
	Scope           string   `json:"scope"`
	ProtocolVersion string   `json:"protocol_version"`
	Tools           []string `json:"tools"`
}

func (s *Server) integrations(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	found, err := s.store.Integrations(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items := []integrationBody{}
	for _, i := range found {
		status := s.status(i.Integration)
		out := integrationBody{ID: i.Slug, UUID: i.ID.String(), Revision: i.Revision, Connector: i.Connector, DispatchEnabled: status.DispatchEnabled,
			TargetLabel: i.TargetLabel, ReadCredential: status.ReadCredential, WriteCredential: status.WriteCredential, Tools: []toolBody{}}
		for _, t := range s.catalog.Tools() {
			out.Tools = append(out.Tools, toolBody{t.Name, t.Effect, t.MinimumDecision})
		}
		if s.cfg.MCP != nil && s.cfg.MCPIntegration == i.Slug {
			out.MCP = s.cfg.MCP
		}
		items = append(items, out)
	}
	wire.JSON(w, http.StatusOK, map[string]any{"items": items})
}

type dispatchBody struct {
	Status string  `json:"status"`
	Since  *string `json:"since"`
	Reason *string `json:"reason"`
}

type healthBody struct {
	Ready     bool         `json:"ready"`
	StartedAt string       `json:"started_at"`
	Dispatch  dispatchBody `json:"dispatch"`
	Evidence  struct {
		LastSeq      string           `json:"last_seq"`
		LastEventAt  *string          `json:"last_event_at"`
		Verification verificationBody `json:"verification"`
	} `json:"evidence"`
	Calls struct {
		Unknown       int `json:"unknown"`
		Dispatching   int `json:"dispatching"`
		PendingReview int `json:"pending_review"`
	} `json:"calls"`
	Latency struct {
		Samples int64                 `json:"samples"`
		Gateway telemetry.Percentiles `json:"gateway"`
		Target  telemetry.Percentiles `json:"target"`
	} `json:"latency_ms"`
	Counters map[string]int64 `json:"counters"`
}

func (s *Server) health(w http.ResponseWriter, r *http.Request, _ identity.Principal) {
	out := healthBody{Ready: s.ready(r.Context()) == nil, StartedAt: stamp(s.started)}
	seq, at, err := s.store.LedgerEnd(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	counts, err := s.store.CallCounts(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	assurance, err := s.store.Assurance(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if out.Dispatch, err = s.dispatchStatus(r.Context(), assurance); err != nil {
		s.fail(w, r, err)
		return
	}
	out.Evidence.LastSeq, out.Evidence.LastEventAt = strconv.FormatInt(seq, 10), at
	out.Evidence.Verification = verification(assurance, seq)
	out.Calls.Unknown, out.Calls.Dispatching, out.Calls.PendingReview = counts[model.StateUnknown], counts[model.StateDispatching], counts[model.StatePending]
	m := s.metrics.Snapshot()
	out.Latency.Samples, out.Latency.Gateway, out.Latency.Target, out.Counters = m.Samples, m.Gateway, m.Target, m.Counters
	wire.JSON(w, http.StatusOK, out)
}

func (s *Server) dispatchStatus(ctx context.Context, a ports.LedgerAssurance) (dispatchBody, error) {
	switch s.cfg.Gate.Closed(a.Assurance) {
	case model.ReasonDispatchFrozen:
		return dispatchBody{Status: "frozen", Since: stampPtr(a.FrozenAt), Reason: a.FrozenReason}, nil
	case model.ReasonAwaitingCheckpoint:
		return dispatchBody{Status: "awaiting_checkpoint", Since: model.Ptr(stamp(s.cfg.Gate.Since))}, nil
	}
	found, err := s.store.Integrations(ctx)
	if err != nil {
		return dispatchBody{}, err
	}
	for _, i := range found {
		if s.status(i.Integration).DispatchEnabled {
			return dispatchBody{Status: "open"}, nil
		}
	}
	return dispatchBody{Status: "disabled"}, nil
}
