package tickets

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/json/v2"
	"html/template"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
)

const (
	maxControlBody = 64 << 10

	// contentPolicy allows only the local stylesheet and the lookup form.
	contentPolicy = "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
)

//go:embed pages.html lab.css
var assets embed.FS

var pages = template.Must(template.ParseFS(assets, "pages.html"))

// Human returns the plain HTTP pages where a person reads a ticket at its
// source, and the lab controls under /_lab/. It needs no credential, so publish
// it on loopback only. Loopback alone does not keep other websites out: a
// person's browser can reach it, and a site can point its own name at it. The
// Host check stops such names, and the Origin check stops posts by other sites.
func (s *Server) Human() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.showList)
	mux.HandleFunc("GET /incidents/{id}", s.showIncident)
	mux.HandleFunc("GET /receipts", s.showReceipts)
	mux.HandleFunc("GET /lab.css", func(w http.ResponseWriter, _ *http.Request) {
		css, _ := assets.ReadFile("lab.css")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(css)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /_lab/stats", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.Stats())
	})
	mux.HandleFunc("POST /_lab/fault", func(w http.ResponseWriter, r *http.Request) {
		var in Fault
		if !decodeControl(w, r, &in) {
			return
		}
		if in.Mode != FaultNone && in.Count == 0 {
			writeError(w, http.StatusBadRequest, "invalid_fault") // Probably a forgotten count.
			return
		}
		acknowledge(w, s.SetFault(in.Mode, in.Count), "invalid_fault")
	})
	mux.HandleFunc("POST /_lab/reset", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Incidents []Incident `json:"incidents"`
		}
		if decodeControl(w, r, &in) {
			acknowledge(w, s.Reset(in.Incidents...), "invalid_incidents")
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !s.acceptsHost(r) {
			writeError(w, http.StatusBadRequest, "invalid_host")
			return
		}
		// Tools send no Origin. A browser always sends one with a POST.
		if origins := r.Header.Values("Origin"); r.Method == http.MethodPost && len(origins) > 0 &&
			(len(origins) > 1 || !strings.EqualFold(origins[0], "http://"+r.Host)) {
			writeError(w, http.StatusForbidden, "invalid_origin")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// acceptsHost compares the Host header with Options.HumanHosts. The listener's
// own loopback names are the default. They always work for /healthz, because a
// health check inside the container does not know the published name.
func (s *Server) acceptsHost(r *http.Request) bool {
	hosts := s.humanHosts
	if len(hosts) == 0 || r.URL.Path == "/healthz" {
		if address, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
			if _, port, err := net.SplitHostPort(address.String()); err == nil {
				hosts = append(slices.Clone(hosts), "localhost:"+port, "127.0.0.1:"+port)
			}
		}
	}
	return slices.ContainsFunc(hosts, func(host string) bool { return strings.EqualFold(host, r.Host) })
}

// decodeControl reads a strict JSON body. The media type check catches wrong
// calls. It is no defence on its own against other websites.
func decodeControl(w http.ResponseWriter, r *http.Request, into any) bool {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type")
		return false
	}
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, maxControlBody), into, json.RejectUnknownMembers(true)); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return false
	}
	return true
}

func acknowledge(w http.ResponseWriter, err error, code string) {
	if err != nil {
		writeError(w, http.StatusBadRequest, code)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type operationRow struct {
	ID        string
	Receipt   Receipt
	LookupRef string
}

func (s *Server) showList(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	incidents := slices.SortedFunc(maps.Values(s.incidents), func(a, b Incident) int {
		return cmp.Or(cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
	})
	s.mu.Unlock()
	render(w, http.StatusOK, "list", map[string]any{"Title": "Incidents", "Incidents": incidents})
}

func (s *Server) showIncident(w http.ResponseWriter, r *http.Request) {
	in, ok := s.Incident(r.PathValue("id"))
	if !ok {
		render(w, http.StatusNotFound, "missing", map[string]any{"Title": "No such incident"})
		return
	}
	render(w, http.StatusOK, "incident", map[string]any{"Title": in.ID, "Incident": in})
}

func (s *Server) showReceipts(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"Title": "Receipts"}
	if r.URL.Query().Has("operation_id") {
		key := r.URL.Query().Get("operation_id")
		data["Query"] = truncate(key)
		if operationPattern.MatchString(key) {
			receipt, ref, _ := s.lookup(key)
			data["Found"] = operationRow{ID: key, Receipt: receipt, LookupRef: ref}
		} else {
			data["Invalid"] = true
		}
	}
	s.mu.Lock()
	operations := slices.SortedFunc(maps.Values(s.operations), func(a, b operation) int { return cmp.Compare(b.order, a.order) })
	applied := make([]operationRow, 0, len(operations))
	for _, op := range operations {
		if op.refusal == nil {
			applied = append(applied, operationRow{ID: op.key, Receipt: op.receipt})
		}
	}
	var none []operationRow
	for _, key := range slices.Backward(s.noEffect) {
		if _, ok := s.applied(key); !ok {
			none = append(none, operationRow{ID: key, LookupRef: lookupRef(key)})
		}
	}
	s.mu.Unlock()
	data["Applied"], data["NoEffect"] = applied, none
	render(w, http.StatusOK, "receipts", data)
}

func render(w http.ResponseWriter, status int, name string, data map[string]any) {
	var page bytes.Buffer
	if err := pages.ExecuteTemplate(&page, name, data); err != nil {
		http.Error(w, "The page could not be rendered.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	page.WriteTo(w)
}
