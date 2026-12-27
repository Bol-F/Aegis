package manage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"net/http"
	"strconv"

	"github.com/Bol-F/Aegis/internal/evidence"
	"github.com/Bol-F/Aegis/internal/model"
	"github.com/Bol-F/Aegis/internal/ports"
	"github.com/Bol-F/Aegis/internal/strict"
	"github.com/Bol-F/Aegis/internal/wire"
)

const (
	// evidencePage bounds one answer to the verifier.
	evidencePage = 1000
	reportLimit  = 4 << 10
	// LedgerEndHeader tells the verifier how far the ledger reached.
	LedgerEndHeader = "Aegis-Ledger-End"
	// ledgerMismatch is the recorded cause of a freeze.
	ledgerMismatch = "ledger_mismatch"
)

// EvidenceRoutes serves the independent verifier. It must run on its own
// listener that requires a client certificate. No browser session works here.
func (s *Server) EvidenceRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/evidence", s.evidencePage)
	mux.HandleFunc("POST /api/v1/checkpoints", s.checkpoint)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { wire.Fail(w, http.StatusNotFound, model.ReasonNotFound) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The TLS layer has verified the chain. Only the named verifier may
		// continue, even if the same authority issued other certificates.
		if s.cfg.Verifier == "" || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || r.TLS.PeerCertificates[0].Subject.CommonName != s.cfg.Verifier {
			wire.Fail(w, http.StatusForbidden, model.ReasonForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Deadline)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

// evidencePage streams a range in the export format, so the verifier uses the
// same offline check.
func (s *Server) evidencePage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	after, err := strconv.ParseInt(q.Get("after_seq"), 10, 64)
	if err != nil || after < 0 || len(q) != 1 || len(q["after_seq"]) != 1 {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	page, err := s.store.LedgerPage(r.Context(), after, evidencePage)
	if errors.Is(err, ports.ErrRemoved) {
		wire.Fail(w, http.StatusGone, model.ReasonNotFound)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	after = page.After
	last := page.Head
	if after < last {
		last = after + int64(len(page.Records))
	}
	var body bytes.Buffer
	manifest, err := json.Marshal(evidence.ManifestFor(s.cfg.TenantID, after+1, last, page.Previous, page.Now))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	body.Write(append(manifest, '\n'))
	for _, record := range page.Records {
		if err := evidence.WriteLine(&body, record); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	w.Header().Set(LedgerEndHeader, strconv.FormatInt(page.Head, 10))
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	out := bufio.NewWriter(w)
	_, _ = body.WriteTo(out)
	_ = out.Flush()
}

// CheckpointReport is what the verifier sends.
type CheckpointReport struct {
	Status string `json:"status"` // verified or mismatch
	Seq    string `json:"seq"`
	Tag    string `json:"tag"`
}

func (c CheckpointReport) parse() (ports.Checkpoint, bool) {
	seq, errSeq := strconv.ParseInt(c.Seq, 10, 64)
	tag, errTag := hex.DecodeString(c.Tag)
	return ports.Checkpoint{Seq: seq, Tag: tag, Verified: c.Status == "verified"},
		errSeq == nil && seq >= 0 && errTag == nil && len(tag) == evidence.TagSize && (c.Status == "verified" || c.Status == "mismatch")
}

// checkpoint records a report. A mismatch closes dispatch at once. A confirmed
// position never opens it after a freeze.
func (s *Server) checkpoint(w http.ResponseWriter, r *http.Request) {
	body, err := wire.ReadJSON(w, r, reportLimit)
	var in CheckpointReport
	if err == nil {
		err = strict.Decode(body, &in)
	}
	report, ok := in.parse()
	if err != nil || !ok {
		wire.Fail(w, http.StatusBadRequest, model.ReasonInvalidRequest)
		return
	}
	report.Verifier = s.cfg.Verifier
	conflict := false
	err = s.store.InReviewTx(r.Context(), func(ctx context.Context, tx ports.ReviewTx) error {
		if report.Verified {
			cfg, err := tx.LockConfig(ctx)
			if err != nil {
				return err
			}
			s.cfg.Gate.Observe(cfg.Assurance)
			if cfg.CheckpointAt != nil && report.Seq < cfg.CheckpointSeq {
				return &refused{http.StatusConflict, "backward_report"}
			}
			recorded, err := tx.InsertCheckpoint(ctx, report)
			if err == nil && !recorded {
				// The verifier confirmed something else than what is stored now.
				err = &refused{http.StatusConflict, ledgerMismatch}
			}
			return err
		}
		return s.freeze(ctx, tx, report)
	})
	if v, ok := errors.AsType[*refused](err); ok && v.reason == ledgerMismatch {
		// The shared lock is gone, so the freeze can take the exclusive one.
		conflict, report.Verified = true, false
		err = s.store.InReviewTx(r.Context(), func(ctx context.Context, tx ports.ReviewTx) error { return s.freeze(ctx, tx, report) })
	}
	switch {
	case err != nil:
		s.answerError(w, r, err)
	case conflict:
		wire.Fail(w, http.StatusConflict, ledgerMismatch)
	default:
		wire.JSON(w, http.StatusOK, map[string]any{"recorded": true})
	}
}

func (s *Server) freeze(ctx context.Context, tx ports.ReviewTx, report ports.Checkpoint) error {
	changed, err := tx.Freeze(ctx, ledgerMismatch)
	if err != nil {
		return err
	}
	if _, err := tx.InsertCheckpoint(ctx, report); err != nil || !changed {
		return err
	}
	request := wire.RequestID(ctx)
	return s.ledger.Append(ctx, tx, model.Event{RequestID: &request, ActorType: model.ActorVerifier, ActorID: &report.Verifier, Kind: model.KindDispatchFrozen,
		SafeSummary: map[string]any{"cause": ledgerMismatch, "confirmed_seq": strconv.FormatInt(report.Seq, 10)}})
}
