package main

import (
	"bytes"
	"log"
	"log/slog"
	"strings"
	"testing"
)

// The HTTP client of Go logs what a target sends before it is asked. No text
// of a target may reach the log of the process.
func TestStandardLoggerIsQuiet(t *testing.T) {
	before := log.Writer()
	if _, ok := before.(quiet); !ok {
		t.Fatalf("the process writes messages of the standard logger to %T", before)
	}
	defer log.SetOutput(before)
	var out bytes.Buffer
	log.SetOutput(quiet{slog.New(slog.NewJSONHandler(&out, nil))})
	log.Printf("Unsolicited response received on idle HTTP channel starting with %q", "canary-4711")
	if got := out.String(); strings.Contains(got, "4711") || strings.Contains(got, "Unsolicited") || !strings.Contains(got, "standard library") {
		t.Errorf("logged %s", got)
	}
}
