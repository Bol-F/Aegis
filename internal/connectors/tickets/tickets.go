package tickets

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"slices"
	"strconv"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Connector describes the ticket service.
var Connector = spec.Connector{Kind: "tickets@1", Tools: Tools(), Build: build}

// exchange knows the two approved operations. A ticket service has no settings.
type exchange struct{}

func build(settings []byte) (spec.Exchange, error) {
	if settings != nil {
		return nil, errors.New("tickets@1 has no settings")
	}
	return exchange{}, nil
}

// Lists implements spec.Exchange. A ticket service has no settings that could
// leave out an incident.
func (exchange) Lists(string, model.Arguments) bool { return true }

var errArguments = errors.New("the arguments belong to another tool")

// Request implements spec.Exchange. The path is built from a validated
// incident ID.
func (exchange) Request(in ports.Invocation) (spec.Request, error) {
	switch args := in.Action.Args.(type) {
	case Get:
		if in.Action.Tool == GetTool {
			return spec.Request{Method: "GET", Path: "/incidents/" + args.IncidentID}, nil
		}
	case Close:
		if in.Action.Tool == CloseTool {
			body, err := json.Marshal(map[string]string{"resolution": args.Resolution})
			return spec.Request{Method: "POST", Path: "/incidents/" + args.IncidentID + "/close", Body: body, Header: map[string]string{
				"If-Match":        strconv.Quote(strconv.Itoa(args.ExpectedVersion)),
				"Idempotency-Key": in.OperationID.String(),
				"Content-Type":    "application/json",
			}}, err
		}
	}
	return spec.Request{}, errArguments
}

// Outcome implements spec.Exchange.
func (exchange) Outcome(in ports.Invocation, reply spec.Reply) ports.Outcome {
	switch args := in.Action.Args.(type) {
	case Get:
		return read(args, reply)
	case Close:
		return closed(args, reply)
	}
	return spec.Unknown()
}

func read(args Get, reply spec.Reply) ports.Outcome {
	switch {
	case reply.Status == 200:
		if out, ok := parse(reply.Body, args.IncidentID); ok {
			return ports.Outcome{Status: ports.OutcomeSucceeded, Reason: model.ReasonCompleted, Result: out.fields()}
		}
		return spec.Failed(model.ReasonTargetInvalid)
	case reply.Status == 404:
		return spec.Failed(model.ReasonTargetNotFound)
	case reply.Status >= 500:
		return spec.Failed(model.ReasonTargetUnavailable)
	default:
		return spec.Failed(model.ReasonTargetRejected)
	}
}

// closed judges the answer to a change. Only a clear refusal counts as no
// effect.
func closed(args Close, reply spec.Reply) ports.Outcome {
	switch reply.Status {
	case 200:
		if out, ok := parse(reply.Body, args.IncidentID); ok && out.Status == "closed" && out.ReceiptRef != "" && out.Version > args.ExpectedVersion {
			return ports.Outcome{Status: ports.OutcomeSucceeded, Reason: model.ReasonCompleted, Result: out.fields(), ReceiptRef: out.ReceiptRef}
		}
		return spec.Unknown()
	case 412:
		return spec.Failed(model.ReasonTargetConflict)
	case 404:
		return spec.Failed(model.ReasonTargetNotFound)
	case 400, 401, 403, 413, 415, 422, 428:
		return spec.Failed(model.ReasonTargetRejected)
	default:
		// This includes redirects, 409, 429 and every server error. The
		// contract does not promise that they had no effect.
		return spec.Unknown()
	}
}

type incident struct {
	IncidentID string
	Version    int
	Status     string
	ReceiptRef string
}

func (i incident) fields() map[string]any {
	return map[string]any{"incident_id": i.IncidentID, "version": i.Version, "status": i.Status}
}

// parse accepts only a valid object about the requested incident. Extra
// members are ignored and never returned.
func parse(data []byte, want string) (incident, bool) {
	var in struct {
		IncidentID *string        `json:"incident_id"`
		Version    *int64         `json:"version"`
		Status     *string        `json:"status"`
		ReceiptRef string         `json:"receipt_ref"`
		Rest       jsontext.Value `json:",embed"`
	}
	if data == nil || json.Unmarshal(data, &in) != nil || in.IncidentID == nil || in.Version == nil || in.Status == nil {
		return incident{}, false
	}
	if *in.IncidentID != want || *in.Version < 1 || *in.Version > maxVersion || !slices.Contains([]string{"open", "in_progress", "closed"}, *in.Status) ||
		(in.ReceiptRef != "" && !spec.ValidReceipt(in.ReceiptRef)) {
		return incident{}, false
	}
	return incident{IncidentID: *in.IncidentID, Version: int(*in.Version), Status: *in.Status, ReceiptRef: in.ReceiptRef}, true
}
