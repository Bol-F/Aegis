package postgres

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"testing/fstest"
)

func files(statements ...string) fstest.MapFS {
	out := fstest.MapFS{}
	for i, s := range statements {
		out[fmt.Sprintf("%04d_step.sql", i+1)] = &fstest.MapFile{Data: []byte(s)}
	}
	return out
}

func TestCompatibleFrom(t *testing.T) {
	for sql, want := range map[string]int{
		"SELECT 1;":                                              2, // states nothing
		"-- aegis:compatible-from 1\nSELECT 1;":                  1,
		"-- aegis:compatible-from 2\r\nSELECT 1;":                2,
		"SELECT 1;\n-- aegis:compatible-from 1\n":                1,
		"-- a comment\n--  aegis:compatible-from 1\n":            2, // not the statement
		"-- aegis:compatible-from 0":                             0,
		"-- aegis:compatible-from 3":                             0,
		"-- aegis:compatible-from":                               0,
		"-- aegis:compatible-from one":                           0,
		"-- aegis:compatible 1":                                  0,
		"-- aegis:compatible-from 1\n-- aegis:compatible-from 1": 0,
	} {
		all, err := LoadMigrations(files("SELECT 1;", sql))
		if want == 0 {
			if err == nil {
				t.Errorf("%q was accepted", sql)
			}
			continue
		}
		if err != nil || all[1].CompatibleFrom != want {
			t.Errorf("%q: %v %v", sql, all, err)
		}
	}
}

// A binary may use a database exactly if it knows a version that every
// migration it does not know accepts, and if no migration of its own is missing.
func TestSupports(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 5000 {
		have, known := 1+r.IntN(8), 1+r.IntN(8)
		from := make([]int, have+1)
		needs, allowed := 0, have >= known
		for v := 1; v <= have; v++ {
			from[v] = 1 + r.IntN(v)
			if v > known {
				needs = max(needs, from[v])
				allowed = allowed && from[v] <= known
			}
		}
		if err := Supports(known, have, needs); (err == nil) != allowed {
			t.Fatalf("known %d, have %d, statements %v: %v", known, have, from[1:], err)
		}
	}
}
