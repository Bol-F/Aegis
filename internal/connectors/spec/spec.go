// Package spec is the contract between Aegis and a connector. The connector
// says what to send and what an answer means. Aegis chooses the address and
// the credential, sends the request once and judges every failed exchange.
package spec

import (
	"regexp"

	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
)

// Connector is everything that Aegis knows about one kind of target.
type Connector struct {
	// Kind is the name and the contract major, for example tickets@1.
	// Integrations store it.
	Kind string
	// Tools are the reviewed operations. The effect of a tool decides which
	// credential it needs: a read never gets the one for writes.
	// Decode of a tool runs for several requests at a time and returns new
	// arguments for each, which nothing changes afterwards.
	Tools []ports.Tool
	// Build checks the settings of one target. Without settings it gets nil. It
	// runs at the start and in admin apply, so an error names the setting and
	// never its value. A setting can only narrow what the tools reach. The
	// resource of a request names its object completely, because a setting is in
	// no event and no approval.
	Build func(settings []byte) (Exchange, error)
	// ReplyLimit is the largest answer that the tools need, in bytes. Zero means
	// 64 KiB, and more than MaxReply is refused at the start.
	ReplyLimit int
	// Page turns the resource of a request into the path of the page that shows
	// the object to a person, below the address that the operator configured. Nil
	// means that the resource is the path.
	Page func(resource string) string
}

// MaxReply is the most that a connector may ask for as its ReplyLimit.
const MaxReply = 512 << 10

// Exchange is the connector's part of a call to one target. It sees neither an
// address nor a credential. Aegis runs one of these functions at a time for each
// connector and copies what it returns, so they may use their storage again.
type Exchange interface {
	// Lists reports whether the settings of this target include the object of a
	// request. Aegis asks before it decides, so a request for another object is
	// denied with an event and gets no permit. A connector without settings says
	// yes.
	Lists(tool string, args model.Arguments) bool
	// Request describes the single request of a call and has no other effect. It
	// says exactly what the arguments say, because only these were approved.
	// An error means that this target does not take the object.
	Request(in ports.Invocation) (Request, error)
	// Outcome says what an answer proves. It is asked only when an answer
	// arrived. An answer about another object than the requested one proves
	// nothing. A result has only fields of the output schema and every required
	// one, and a finished write needs a receipt. Aegis checks the names of the
	// fields and that the values have a JSON form. It does not judge the values,
	// so never copy free text of the target, except into a field whose name
	// starts with untrusted_, cut to a fixed length. The zero outcome means that
	// the effect is unknown.
	Outcome(in ports.Invocation, reply Reply) ports.Outcome
}

// Request is one HTTP request without its address and credential. A read is a
// GET without a body. A write is a POST, PUT, PATCH or DELETE and always has a
// body, which can be read only once and so never be sent twice.
type Request struct {
	Method string
	// Path is plain text, and the sender escapes it. A query, a fragment and a
	// path that is escaped already are refused before sending.
	Path   string
	Header map[string]string
	Body   []byte
}

// Reply is the answer of a target.
type Reply struct {
	Status int
	// Body is nil unless the status is 200 and the target calls the body JSON.
	// It is at most the ReplyLimit and can be anything, so expect an error.
	Body []byte
	// Throttled means that the target takes no more requests at the moment.
	Throttled bool
}

// Failed says that nothing was changed.
func Failed(reason model.Reason) ports.Outcome {
	return ports.Outcome{Status: ports.OutcomeFailed, Reason: reason}
}

// Unknown says that something may have been changed.
func Unknown() ports.Outcome {
	return ports.Outcome{Status: ports.OutcomeUnknown, Reason: model.ReasonOutcomeUnknown}
}

var receipt = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$`)

// ValidReceipt reports whether the ledger accepts the receipt of a target.
func ValidReceipt(s string) bool { return receipt.MatchString(s) }
