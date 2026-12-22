package strict

import (
	"strings"
	"testing"
)

type sample struct {
	ID    *string `json:"id"`
	N     *int64  `json:"n"`
	Inner *struct {
		A *string `json:"a"`
	} `json:"inner"`
}

func TestDecodeRejectsAmbiguity(t *testing.T) {
	cases := []struct{ name, in, code string }{
		{"valid", `{"id":"x","n":7}`, ""},
		{"surrounding whitespace", " \n{\"id\":\"x\"}\t ", ""},
		{"duplicate", `{"id":"x","id":"y"}`, DuplicateKey},
		{"duplicate through escape", `{"id":"x","\u0069d":"y"}`, DuplicateKey},
		{"nested duplicate", `{"inner":{"a":"1","a":"2"}}`, DuplicateKey},
		{"unknown", `{"tenant":"x"}`, UnknownField},
		{"different case", `{"ID":"x"}`, UnknownField},
		{"null", `{"id":null}`, InvalidValue},
		{"nested null", `{"inner":{"a":null}}`, InvalidValue},
		{"top-level null", `null`, InvalidValue},
		{"fraction", `{"n":7.0}`, InvalidValue},
		{"exponent", `{"n":7e0}`, InvalidValue},
		{"number as string", `{"n":"7"}`, InvalidValue},
		{"overflow", `{"n":9223372036854775808}`, InvalidValue},
		{"trailing document", `{"id":"x"}{"id":"y"}`, MalformedJSON},
		{"trailing text", `{"id":"x"} x`, MalformedJSON},
		{"empty", ``, MalformedJSON},
		{"truncated", `{"id":"x"`, MalformedJSON},
		{"byte order mark", "\ufeff{\"id\":\"x\"}", MalformedJSON},
		{"invalid utf-8", "{\"id\":\"\xff\"}", MalformedJSON},
		{"lone surrogate", `{"id":"\ud800"}`, MalformedJSON},
		{"comment", `{/* */"id":"x"}`, MalformedJSON},
		{"array instead of object", `[]`, InvalidValue},
		{"too deep", strings.Repeat("[", 9) + strings.Repeat("]", 9), InvalidValue},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var v sample
			err := Decode([]byte(c.in), &v)
			if got := Code(err); got != c.code || (c.code == "" && err != nil) {
				t.Fatalf("code = %q (%v), want %q", got, err, c.code)
			}
		})
	}
}

// Vectors from RFC 8785 section 3.2.3 and appendix B.
func TestCanonicalMatchesRFC8785(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"sorted by UTF-16", map[string]any{"\u20ac": "Euro Sign", "\r": "Carriage Return", "\ufb33": "Hebrew Letter Dalet With Dagesh", "1": "One", "\U0001f600": "Emoji: Grinning Face", "\u0080": "Control", "\u00f6": "Latin Small Letter O With Diaeresis"},
			"{\"\\r\":\"Carriage Return\",\"1\":\"One\",\"\u0080\":\"Control\",\"\u00f6\":\"Latin Small Letter O With Diaeresis\",\"\u20ac\":\"Euro Sign\",\"\U0001f600\":\"Emoji: Grinning Face\",\"\ufb33\":\"Hebrew Letter Dalet With Dagesh\"}"},
		{"numbers", []any{333333333.33333329, 1e30, 4.50, 2e-3, 0.000000000000000000000000001}, `[333333333.3333333,1e+30,4.5,0.002,1e-27]`},
		{"escapes", "\u20ac$\u000f\nA'B\"\\\\\"/", `"€$\u000f\nA'B\"\\\\\"/"`},
		{"literals", []any{nil, true, false}, `[null,true,false]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Canonical(c.in)
			if err != nil || string(got) != c.want {
				t.Fatalf("got %q, %v\nwant %q", got, err, c.want)
			}
		})
	}
}

func FuzzDecodeNeverAcceptsWhatCanonicalRejects(f *testing.F) {
	f.Add([]byte(`{"id":"x","n":7}`))
	f.Add([]byte(`{"id":"\ud800"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var v sample
		if Decode(data, &v) == nil {
			if _, err := Canonical(v); err != nil {
				t.Fatalf("accepted %q but cannot canonicalize: %v", data, err)
			}
		}
	})
}
