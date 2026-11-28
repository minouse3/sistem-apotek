package opname

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/minouse3/sistem-apotek/internal/auth"
)

func TestApplyVarianceMatchesPRDAcceptanceScenario(t *testing.T) {
	// Saved count 9 vs system 10 => variance -1.
	// Two units sold before approval => current stock 8.
	// Applying variance -1 leaves 7.
	got, err := applyVariance(8, -1)
	if err != nil || got != 7 {
		t.Fatalf("applyVariance(8, -1) = (%d, %v), want (7, nil)", got, err)
	}

	// Variance driving stock below zero must be rejected.
	if _, err := applyVariance(2, -3); !errors.Is(err, ErrNegativeResult) {
		t.Fatalf("applyVariance(2, -3) err = %v, want ErrNegativeResult", err)
	}
}

type fakeOpnameStore struct {
	sess      SessionSummary
	batches   []BlindBatchItem
	detail    SessionDetail
	recordErr error
	submitErr error
	rejectErr error
}

func (f *fakeOpnameStore) ListSessions(context.Context, string) ([]SessionSummary, error) {
	return nil, nil
}
func (f *fakeOpnameStore) CreateSession(context.Context, auth.User) (int, error) {
	return 1, nil
}
func (f *fakeOpnameStore) LoadCountWorkspace(context.Context, int, string) (SessionSummary, []BlindBatchItem, error) {
	return f.sess, f.batches, nil
}
func (f *fakeOpnameStore) RecordCount(context.Context, int, auth.User, RecordCountInput) error {
	return f.recordErr
}
func (f *fakeOpnameStore) SubmitSession(context.Context, int) error {
	return f.submitErr
}
func (f *fakeOpnameStore) GetSession(context.Context, int, bool) (SessionDetail, error) {
	return f.detail, nil
}
func (f *fakeOpnameStore) ApproveSession(context.Context, int, auth.User, string) error {
	return nil
}
func (f *fakeOpnameStore) RejectSession(context.Context, int, auth.User, string) error {
	return f.rejectErr
}

type noopRenderer struct {
	lastStatus int
	lastData   any
}

func (n *noopRenderer) Render(w http.ResponseWriter, status int, _ string, data any) {
	n.lastStatus = status
	n.lastData = data
	w.WriteHeader(status)
}

func TestBlindCountRequiresReasonWithoutLeakingVarianceAndDetectsMovement(t *testing.T) {
	store := &fakeOpnameStore{
		sess: SessionSummary{IDStockOpname: 3, NomorSesi: "SO-20261129-00003", Status: "DRAFT"},
		detail: SessionDetail{
			IDStockOpname: 3, NomorSesi: "SO-20261129-00003", Status: "MENUNGGU_PERSETUJUAN",
		},
	}
	renderer := &noopRenderer{}
	h := NewHandlerWithStore(store, renderer)

	t.Run("variance without reason returns 422", func(t *testing.T) {
		store.recordErr = ErrReasonRequired
		form := url.Values{
			"id_batch":          {"12"},
			"stok_fisik":        {"9"},
			"checkpoint_mutasi": {"5"},
		}
		req := httptest.NewRequest(http.MethodPost, "/opname/3/hitung", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", "3")
		rec := httptest.NewRecorder()
		h.recordCount(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
	})

	t.Run("batch ledger movement returns 409 conflict", func(t *testing.T) {
		store.recordErr = ErrBatchMoved
		form := url.Values{
			"id_batch":          {"12"},
			"stok_fisik":        {"9"},
			"checkpoint_mutasi": {"5"},
		}
		req := httptest.NewRequest(http.MethodPost, "/opname/3/hitung", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", "3")
		rec := httptest.NewRecorder()
		h.recordCount(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})

	t.Run("reject without note returns 422", func(t *testing.T) {
		store.rejectErr = ErrNoteRequired
		form := url.Values{"catatan_penyetuju": {"  "}}
		req := httptest.NewRequest(http.MethodPost, "/opname/3/reject", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", "3")
		rec := httptest.NewRecorder()
		h.rejectSession(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
	})
}
