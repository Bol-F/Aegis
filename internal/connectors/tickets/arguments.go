// Package tickets holds the typed incident operations.
package tickets

import (
	"regexp"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// Operation names.
const (
	GetTool   = "incident.get"
	CloseTool = "incident.close"
)

var incidentID = regexp.MustCompile(`^INC-[0-9]{1,10}$`)

const maxVersion = 2147483647

// Get asks for one incident.
type Get struct{ IncidentID string }

// Fields returns the normalized arguments.
func (g Get) Fields() map[string]any { return map[string]any{"incident_id": g.IncidentID} }

// Summary returns the fields that may be recorded.
func (g Get) Summary() map[string]any { return g.Fields() }

// Resource names the incident.
func (g Get) Resource() string { return g.IncidentID }

// Close asks to close one incident at an expected version.
type Close struct {
	IncidentID      string
	ExpectedVersion int
	Resolution      string
}

// Fields returns the normalized arguments.
func (c Close) Fields() map[string]any {
	return map[string]any{"incident_id": c.IncidentID, "expected_version": c.ExpectedVersion, "resolution": c.Resolution}
}

// Summary returns the fields that may be recorded.
func (c Close) Summary() map[string]any { return c.Fields() }

// Resource names the incident.
func (c Close) Resource() string { return c.IncidentID }

func decodeGet(raw []byte) (model.Arguments, error) {
	var in struct {
		IncidentID *string `json:"incident_id"`
	}
	if err := strict.Decode(raw, &in); err != nil {
		return nil, err
	}
	if in.IncidentID == nil || !incidentID.MatchString(*in.IncidentID) {
		return nil, strict.Fail(strict.InvalidValue)
	}
	return Get{IncidentID: *in.IncidentID}, nil
}

func decodeClose(raw []byte) (model.Arguments, error) {
	var in struct {
		IncidentID      *string `json:"incident_id"`
		ExpectedVersion *int64  `json:"expected_version"`
		Resolution      *string `json:"resolution"`
	}
	if err := strict.Decode(raw, &in); err != nil {
		return nil, err
	}
	if in.IncidentID == nil || !incidentID.MatchString(*in.IncidentID) ||
		in.ExpectedVersion == nil || *in.ExpectedVersion < 1 || *in.ExpectedVersion > maxVersion ||
		in.Resolution == nil || (*in.Resolution != "resolved" && *in.Resolution != "duplicate") {
		return nil, strict.Fail(strict.InvalidValue)
	}
	return Close{IncidentID: *in.IncidentID, ExpectedVersion: int(*in.ExpectedVersion), Resolution: *in.Resolution}, nil
}

// Tools returns the reviewed descriptors of this family.
func Tools() []ports.Tool {
	return []ports.Tool{
		{
			Name: GetTool, Title: "Read incident", Description: "Read the status and version of one incident.",
			Effect: model.Read, MinimumDecision: model.Allow, Decode: decodeGet, Since: 1,
			InputSchema:  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,"required":["incident_id"],"properties":{"incident_id":{"type":"string","pattern":"^INC-[0-9]{1,10}$","description":"Incident reference, for example INC-1042."}}}`),
			OutputSchema: []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,"required":["incident_id","version","status"],"properties":{"incident_id":{"type":"string"},"version":{"type":"integer","minimum":1},"status":{"type":"string","enum":["open","in_progress","closed"]}}}`),
		},
		{
			Name: CloseTool, Title: "Close incident", Description: "Close one incident at an expected version.",
			Effect: model.Write, MinimumDecision: model.RequireApproval, Decode: decodeClose, Since: 1,
			InputSchema:  []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,"required":["incident_id","expected_version","resolution"],"properties":{"incident_id":{"type":"string","pattern":"^INC-[0-9]{1,10}$"},"expected_version":{"type":"integer","minimum":1,"maximum":2147483647},"resolution":{"type":"string","enum":["resolved","duplicate"]}}}`),
			OutputSchema: []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":false,"required":["incident_id","version","status"],"properties":{"incident_id":{"type":"string"},"version":{"type":"integer","minimum":1},"status":{"type":"string","enum":["closed"]}}}`),
		},
	}
}
