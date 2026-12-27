// Package github is a synthetic GitHub for tests. It knows a few issues and
// answers like the REST API of version 2026-03-10.
package github

import (
	json "encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
)

// Answer is a fixed answer to one path.
type Answer struct {
	Status int
	Header map[string]string
	Body   string
}

// Service answers for the issues that a test adds.
type Service struct {
	token string

	mu       sync.Mutex
	answers  map[string]Answer
	requests []string
}

// New returns a service that accepts one token.
func New(token string) *Service { return &Service{token: token, answers: map[string]Answer{}} }

// Issue returns the members of an issue that the REST API sends. Changes replace
// some of them, and nil removes one.
func Issue(name string, number int, changes map[string]any) string {
	out := map[string]any{
		"url":            fmt.Sprintf("https://api.github.com/repos/%s/issues/%d", name, number),
		"repository_url": "https://api.github.com/repos/" + name,
		"html_url":       fmt.Sprintf("https://github.com/%s/issues/%d", name, number),
		"id":             1_000_000 + number, "node_id": "I_synthetic", "number": number,
		"title": "Printer on fire", "body": "It burns.", "user": map[string]any{"login": "someone", "type": "User"}, "labels": []any{map[string]any{"name": "bug"}},
		"state": "open", "state_reason": nil, "locked": false, "comments": 3, "author_association": "NONE",
		"created_at": "2026-12-01T10:00:00Z", "updated_at": "2026-12-02T11:30:00Z", "closed_at": nil,
	}
	maps.Copy(out, changes)
	for name, value := range changes {
		if value == nil {
			delete(out, name)
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// Set fixes the answer to a path such as /repos/acme/app/issues/1.
func (s *Service) Set(path string, a Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[path] = a
}

// Requests lists what arrived.
func (s *Service) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// ServeHTTP implements http.Handler.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	a, known := s.answers[strings.ToLower(r.URL.Path)]
	switch {
	case r.Header.Get("User-Agent") == "":
		a = Answer{Status: http.StatusForbidden}
	case r.Header.Get("X-GitHub-Api-Version") != "2026-03-10":
		a = Answer{Status: http.StatusBadRequest}
	case r.Header.Get("Authorization") != "Bearer "+s.token:
		a = Answer{Status: http.StatusUnauthorized, Body: `{"message":"Bad credentials"}`}
	case !known:
		a = Answer{Status: http.StatusNotFound, Body: `{"message":"Not Found"}`}
	}
	for name, value := range a.Header {
		w.Header().Set(name, value)
	}
	w.WriteHeader(a.Status)
	_, _ = w.Write([]byte(a.Body))
}
