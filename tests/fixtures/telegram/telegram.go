// Package telegram is a synthetic Bot API for tests. It keeps the messages of one
// bot and can fail in the ways of the real service.
package telegram

import (
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"sync"
	"unicode/utf16"
)

// Message is one message that arrived.
type Message struct {
	Chat     int64  `json:"chat_id"`
	Text     string `json:"text"`
	Entities []struct {
		Type   string `json:"type"`
		Offset int    `json:"offset"`
		Length int    `json:"length"`
	} `json:"entities"`
	Preview struct {
		Disabled bool `json:"is_disabled"`
	} `json:"link_preview_options"`
}

// Marked returns the parts of the text that an entity covers.
func (m Message) Marked() []string {
	units := utf16.Encode([]rune(m.Text))
	var out []string
	for _, e := range m.Entities {
		out = append(out, e.Type+" "+string(utf16.Decode(units[e.Offset:e.Offset+e.Length])))
	}
	return out
}

// Service is an http.Handler.
type Service struct {
	token string

	mu       sync.Mutex
	messages []Message
	tries    int
	fault    func(http.ResponseWriter) (arrives bool)
}

// New returns a service that knows one bot.
func New(token string) *Service { return &Service{token: token} }

// Fail answers every request with the function until it is nil. If it returns
// true, the message arrives all the same.
func (s *Service) Fail(f func(http.ResponseWriter) (arrives bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fault = f
}

// Refuse answers with an error of the Bot API.
func (s *Service) Refuse(code int, parameters string) {
	s.Fail(func(w http.ResponseWriter) bool {
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":%d,"description":"Synthetic: text of the service","parameters":%s}`, code, parameters)
		return false
	})
}

// Messages lists what arrived.
func (s *Service) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.messages...)
}

// Tries counts the requests.
func (s *Service) Tries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tries
}

// ServeHTTP implements http.Handler.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tries++
	w.Header().Set("Content-Type", "application/json")
	var m Message
	if err != nil || r.Method != http.MethodPost || r.URL.Path != "/bot"+s.token+"/sendMessage" || r.Header.Get("Authorization") != "" {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":404,"description":"Not Found"}`)
		return
	}
	if json.Unmarshal(data, &m, json.RejectUnknownMembers(true)) != nil || m.Text == "" || len(m.Text) > 4096 {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request"}`)
		return
	}
	if s.fault != nil && !s.fault(w) {
		return
	}
	s.messages = append(s.messages, m)
	if s.fault == nil {
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
	}
}
