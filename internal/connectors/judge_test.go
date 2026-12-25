package connectors

import (
	"strings"
	"testing"

	"github.com/Bol-F/Aegis/internal/connectors/spec"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// A careless connector cannot turn an answer into more than it proves.
func TestJudge(t *testing.T) {
	result := map[string]any{"n": 1}
	done := func(receipt string) ports.Outcome {
		return ports.Outcome{Status: ports.OutcomeSucceeded, Reason: "text of a target", Result: result, ReceiptRef: receipt}
	}
	refused := spec.Failed(model.ReasonTargetRejected)
	for status := 100; status < 600; status++ {
		if o := judge(model.Write, status, refused); (o.Status == ports.OutcomeFailed) != (status/100 == 4) || (o.Status != ports.OutcomeFailed && o.Status != ports.OutcomeUnknown) {
			t.Errorf("a refused write with %d is %+v", status, o)
		}
		for _, effect := range []model.Effect{model.Read, model.Write} {
			if o := judge(effect, status, done("r-1")); (o.Status == ports.OutcomeSucceeded) != (status/100 == 2) {
				t.Errorf("a finished %s with %d is %+v", effect, status, o)
			}
		}
	}
	for name, o := range map[string]ports.Outcome{
		"own reason": spec.Failed("INC-1 belongs to someone"), "no reason": spec.Failed(""), "nothing": {}, "unknown state": {Status: 99},
		"no result": {Status: ports.OutcomeSucceeded},
	} {
		status := 200
		if o.Status == ports.OutcomeFailed {
			status = 400
		}
		if got := judge(model.Write, status, o); got.Status != ports.OutcomeUnknown || got.Reason != model.ReasonOutcomeUnknown || got.ReceiptRef != "" || got.Result != nil {
			t.Errorf("write, %s: %+v", name, got)
		}
		if got := judge(model.Read, status, o); got.Status != ports.OutcomeFailed || got.Reason != model.ReasonTargetInvalid || got.ReceiptRef != "" || got.Result != nil {
			t.Errorf("read, %s: %+v", name, got)
		}
	}
	for _, receipt := range []string{"", "closed by a person", strings.Repeat("a", 200)} {
		if o := judge(model.Write, 200, done(receipt)); o.Status != ports.OutcomeUnknown || o.ReceiptRef != "" {
			t.Errorf("a write with the receipt %q: %+v", receipt, o)
		}
		if o := judge(model.Read, 200, done(receipt)); o.Status != ports.OutcomeSucceeded || o.ReceiptRef != "" {
			t.Errorf("a read with the receipt %q: %+v", receipt, o)
		}
	}
	if o := judge(model.Write, 200, done("r-1")); o.Reason != model.ReasonCompleted {
		t.Errorf("the reason of a success is %q", o.Reason)
	}
}

// A setting can hold a mistake of an operator, so no message repeats it.
func TestSettingsStayOutOfErrors(t *testing.T) {
	c, err := NewCatalog(BuiltIn())
	if err != nil {
		t.Fatal(err)
	}
	for kind := range c.builds {
		if kind == DisabledKind {
			continue
		}
		for _, settings := range []string{`{"canary-4711":1}`, `"canary-4711"`, `{"repositories":"canary-4711"}`, `canary-4711`} {
			if err := c.Fits(kind, kind, []byte(settings)); err != nil && strings.Contains(err.Error(), "4711") {
				t.Errorf("%s repeats its setting: %v", kind, err)
			}
		}
	}
	forgets := spec.Connector{Kind: "forgets@1", Tools: BuiltIn()[0].Tools, Build: func([]byte) (spec.Exchange, error) { return nil, nil }}
	if c, err = NewCatalog([]spec.Connector{forgets}); err != nil {
		t.Fatal(err)
	}
	if err := c.Fits("forgets@1", "forgets@1", nil); err == nil {
		t.Error("a connector that was not built is accepted")
	}
}
