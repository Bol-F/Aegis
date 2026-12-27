// Package notes is a second connector that exists only for tests. It differs
// from the ticket service in every part of the contract: it has a setting,
// another name for its resource, another method and other meanings of a status.
package notes

import (
	json "encoding/json/v2"
	"errors"
	"regexp"
	"slices"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
)

// Operation names.
const (
	ReadTool  = "note.read"
	WriteTool = "note.write"
)

// Connector describes the synthetic notes service.
var Connector = spec.Connector{Kind: "notes@1", Build: build, Tools: []ports.Tool{
	{
		Name: ReadTool, Title: "Read note", Description: "Read one note.", Effect: model.Read, MinimumDecision: model.Allow,
		Decode: decode, Since: 1, ResourceField: "note",
		InputSchema:  []byte(`{"type":"object","additionalProperties":false,"required":["note"],"properties":{"note":{"type":"string","pattern":"^[a-z]+/[0-9]{1,6}$"}}}`),
		OutputSchema: []byte(`{"type":"object","additionalProperties":false,"required":["words"],"properties":{"words":{"type":"integer"}}}`),
	},
	{
		Name: WriteTool, Title: "Mark note as read", Description: "Mark one note as read.", Effect: model.Write, MinimumDecision: model.RequireApproval,
		Decode: decode, Since: 1, ResourceField: "note",
		InputSchema:  []byte(`{"type":"object","additionalProperties":false,"required":["note"],"properties":{"note":{"type":"string","pattern":"^[a-z]+/[0-9]{1,6}$"}}}`),
		OutputSchema: []byte(`{"type":"object","additionalProperties":false,"required":["words"],"properties":{"words":{"type":"integer"}}}`),
	},
}}

var (
	note  = regexp.MustCompile(`^([a-z]+)/([0-9]{1,6})$`)
	shelf = regexp.MustCompile(`^[a-z]+$`)
)

type arguments struct{ Note string }

func (a arguments) Fields() map[string]any  { return map[string]any{"note": a.Note} }
func (a arguments) Summary() map[string]any { return a.Fields() }

func decode(raw []byte) (model.Arguments, error) {
	var in struct {
		Note *string `json:"note"`
	}
	if err := strict.Decode(raw, &in); err != nil {
		return nil, err
	}
	if in.Note == nil || !note.MatchString(*in.Note) {
		return nil, strict.Fail(strict.InvalidValue)
	}
	return arguments{*in.Note}, nil
}

// exchange serves the shelves that the operator listed.
type exchange struct{ shelves []string }

func build(settings []byte) (spec.Exchange, error) {
	var in struct {
		Shelves []string `json:"shelves"`
	}
	if settings == nil || strict.Decode(settings, &in) != nil || len(in.Shelves) == 0 || slices.ContainsFunc(in.Shelves, func(s string) bool { return !shelf.MatchString(s) }) {
		return nil, errors.New("notes@1 needs the setting shelves, a list of names in small letters")
	}
	return exchange{in.Shelves}, nil
}

// Lists implements spec.Exchange.
func (e exchange) Lists(_ string, args model.Arguments) bool {
	a, ok := args.(arguments)
	if !ok {
		return false
	}
	parts := note.FindStringSubmatch(a.Note)
	return parts != nil && slices.Contains(e.shelves, parts[1])
}

func (e exchange) Request(in ports.Invocation) (spec.Request, error) {
	args, ok := in.Action.Args.(arguments)
	if !ok {
		return spec.Request{}, errors.New("the arguments belong to another tool")
	}
	parts := note.FindStringSubmatch(args.Note)
	if parts == nil || !slices.Contains(e.shelves, parts[1]) {
		return spec.Request{}, errors.New("the shelf is not listed")
	}
	path := "/shelves/" + parts[1] + "/notes/" + parts[2]
	if in.Action.Tool == ReadTool {
		return spec.Request{Method: "GET", Path: path}, nil
	}
	return spec.Request{Method: "PUT", Path: path + "/read", Body: []byte(`{}`), Header: map[string]string{"Content-Type": "application/json", "X-Operation": in.OperationID.String()}}, nil
}

func (e exchange) Outcome(in ports.Invocation, reply spec.Reply) ports.Outcome {
	switch reply.Status {
	case 200:
		var out struct {
			Note    string `json:"note"`
			Words   *int   `json:"words"`
			Receipt string `json:"receipt"`
		}
		if reply.Body == nil || json.Unmarshal(reply.Body, &out) != nil || out.Words == nil || in.Action.Args != (arguments{out.Note}) {
			return spec.Unknown()
		}
		return ports.Outcome{Status: ports.OutcomeSucceeded, Result: map[string]any{"words": *out.Words}, ReceiptRef: out.Receipt}
	case 409:
		return spec.Failed(model.ReasonTargetConflict) // Unlike a ticket service, this one promises that nothing changed.
	case 404:
		return spec.Failed(model.ReasonTargetNotFound)
	}
	return spec.Unknown()
}
