// Package strict decodes untrusted JSON without tolerating ambiguity.
// It is pure and imports no other project package.
package strict

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
)

// Validation codes recorded in evidence. They never contain caller input.
const (
	MalformedJSON      = "malformed_json"
	DuplicateKey       = "duplicate_key"
	UnknownField       = "unknown_field"
	InvalidValue       = "invalid_value"
	UnknownTool        = "unknown_tool"
	UnknownIntegration = "unknown_integration"
	BadRetryKey        = "bad_retry_key"
	BadApprovalID      = "bad_approval_id"
)

// MaxDepth bounds nesting of objects and arrays.
const MaxDepth = 8

// Invalid is a validation failure with a fixed code.
type Invalid struct{ Code string }

func (e *Invalid) Error() string { return "invalid input: " + e.Code }

// Code returns the validation code of err, or an empty string.
func Code(err error) string {
	if bad, ok := errors.AsType[*Invalid](err); ok {
		return bad.Code
	}
	return ""
}

// Fail returns an Invalid error with the given code.
func Fail(code string) error { return &Invalid{Code: code} }

// Decode parses exactly one JSON document into v. It rejects duplicate and
// unknown names, nulls, invalid UTF-8, trailing data, fractional or exponent
// forms for integers, and nesting beyond MaxDepth. Required fields are the
// caller's responsibility, so v should use pointers for them.
func Decode(data []byte, v any) error {
	if err := scan(data, MaxDepth, false); err != nil {
		return err
	}
	if err := json.Unmarshal(data, v, json.RejectUnknownMembers(true)); err != nil {
		if errors.Is(err, json.ErrUnknownName) {
			return Fail(UnknownField)
		}
		return Fail(InvalidValue)
	}
	return nil
}

// Check accepts exactly one JSON document without duplicate names, down to the
// given depth. Protocols with open objects use it before they pick the members
// they know.
func Check(data []byte, depth int) error { return scan(data, depth, true) }

// scan checks properties that decoding into Go values would hide.
func scan(data []byte, depth int, nulls bool) error {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	seen := false
	for {
		if seen && dec.StackDepth() == 0 {
			// Exactly one top-level value. Anything but whitespace is an error.
			if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
				return Fail(MalformedJSON)
			}
			return nil
		}
		token, err := dec.ReadToken()
		if err != nil {
			if errors.Is(err, jsontext.ErrDuplicateName) {
				return Fail(DuplicateKey)
			}
			return Fail(MalformedJSON)
		}
		seen = true
		if token.Kind() == 'n' && !nulls {
			return Fail(InvalidValue)
		}
		if dec.StackDepth() > depth {
			return Fail(InvalidValue)
		}
	}
}

// Canonical encodes v using RFC 8785. Callers must keep integers within the
// exact range of a double, which Aegis does by sending sequences as strings.
func Canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	value := jsontext.Value(raw)
	if err := value.Canonicalize(); err != nil {
		return nil, err
	}
	return value, nil
}
