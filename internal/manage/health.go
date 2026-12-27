package manage

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/Bol-F/Aegis/internal/identity"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/telemetry"
	"github.com/Bol-F/Aegis/internal/wire"
)

type toolBody struct {
	Name            string         `json:"name"`
	Effect          model.Effect   `json:"effect"`
	Minimum         model.Decision `json:"minimum_decision"`
	DispatchEnabled bool           `json:"dispatch_enabled"`
}

type integrationBody struct {
	ID              string        `json:"id"`
	UUID            string        `json:"uuid"`
	Revision        int           `json:"revision"`
	Connector       string        `json:"connector"`
	DispatchEnabled bool          `json:"dispatch_enabled"`
	TargetLabel     string        `json:"target_label"`
	ReadCredential  string        `json:"read_credential"`
	WriteCredential string        `json:"write_credential"`
	ToolSet         ports.ToolSet `json:"tool_set"`
	Tools           []toolBody    `json:"tools"`
	MCP             *MCPInfo      `json:"mcp"`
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
			TargetLabel: i.TargetLabel, ReadCredential: status.ReadCredential, WriteCredential: status.WriteCredential, ToolSet: status.ToolSet, Tools: []toolBody{}}
		for _, t := range status.Tools {
			out.Tools = append(out.Tools, toolBody{t.Name, t.Effect, t.MinimumDecision, t.DispatchEnabled})
		}
		if s.cfg.MCP != nil && s.cfg.MCPIntegration == i.Slug {
			// The endpoint knows the reads of every connector. It offers those that
			// this integration can send.
			info := *s.cfg.MCP
			info.Tools = slices.DeleteFunc(slices.Clone(info.Tools), func(name string) bool {
				return !slices.ContainsFunc(out.Tools, func(t toolBody) bool { return t.Name == name && t.DispatchEnabled })
			})
			out.MCP = &info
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

// outdatedBody names an integration that an operator should apply again.
type outdatedBody struct {
	ID      string        `json:"id"`
	Label   string        `json:"target_label"`
	ToolSet ports.ToolSet `json:"tool_set"`
}

type healthBody struct {
	Ready     bool           `json:"ready"`
	StartedAt string         `json:"started_at"`
	Dispatch  dispatchBody   `json:"dispatch"`
	Outdated  []outdatedBody `json:"outdated_integrations"`
	Evidence  struct {
		LastSeq      string           `json:"last_seq"`
		LastEventAt  *string          `json:"last_event_at"`
		Verification verificationBody `json:"verification"`
	} `json:"evidence"`
	Database struct {
		SizeBytes  int64  `json:"size_bytes"`
		SpaceBytes *int64 `json:"space_bytes"`
		NeedsSpace bool   `json:"needs_space"`
	} `json:"database"`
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

// NeedsSpace says whether a database takes so much of its space that a person
// must act now. A full disk stops every decision.
func NeedsSpace(size, space int64) bool { return size >= space/100*80 }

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
	if out.Database.SizeBytes, err = s.store.DatabaseSize(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if s.cfg.Space != 0 {
		out.Database.SpaceBytes, out.Database.NeedsSpace = &s.cfg.Space, NeedsSpace(out.Database.SizeBytes, s.cfg.Space)
	}
	found, err := s.store.Integrations(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out.Dispatch, out.Outdated = s.dispatchStatus(assurance, found), []outdatedBody{}
	for _, i := range found {
		if set := s.status(i.Integration).ToolSet; set.Outdated() {
			out.Outdated = append(out.Outdated, outdatedBody{i.Slug, i.TargetLabel, set})
		}
	}
	out.Evidence.LastSeq, out.Evidence.LastEventAt = strconv.FormatInt(seq, 10), at
	out.Evidence.Verification = verification(assurance, seq)
	out.Calls.Unknown, out.Calls.Dispatching, out.Calls.PendingReview = counts[model.StateUnknown], counts[model.StateDispatching], counts[model.StatePending]
	m := s.metrics.Snapshot()
	out.Latency.Samples, out.Latency.Gateway, out.Latency.Target, out.Counters = m.Samples, m.Gateway, m.Target, m.Counters
	wire.JSON(w, http.StatusOK, out)
}

func (s *Server) dispatchStatus(a ports.LedgerAssurance, found []ports.IntegrationRecord) dispatchBody {
	switch s.cfg.Gate.Closed(a.Assurance) {
	case model.ReasonDispatchFrozen:
		return dispatchBody{Status: "frozen", Since: stampPtr(a.FrozenAt), Reason: a.FrozenReason}
	case model.ReasonAwaitingCheckpoint:
		return dispatchBody{Status: "awaiting_checkpoint", Since: model.Ptr(stamp(s.cfg.Gate.Since()))}
	}
	for _, i := range found {
		if s.status(i.Integration).DispatchEnabled {
			return dispatchBody{Status: "open"}
		}
	}
	return dispatchBody{Status: "disabled"}
}
