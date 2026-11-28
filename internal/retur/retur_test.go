package retur

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/minouse3/sistem-apotek/internal/auth"
)

func TestWithinReturnWindow(t *testing.T) {
	sale := time.Date(2026, 11, 25, 22, 30, 0, 0, wibLocation)

	if !withinReturnWindow(sale, time.Date(2026, 11, 25, 23, 0, 0, 0, wibLocation)) {
		t.Fatal("same calendar day must be allowed")
	}
	if !withinReturnWindow(sale, time.Date(2026, 11, 28, 23, 59, 0, 0, wibLocation)) {
		t.Fatal("3 calendar days after sale must be allowed")
	}
	if withinReturnWindow(sale, time.Date(2026, 11, 29, 0, 1, 0, 0, wibLocation)) {
		t.Fatal("4 calendar days after sale must be rejected")
	}
}

func TestNormalizeConditionAndStockBlocksDamagedRestock(t *testing.T) {
	k, s, err := normalizeConditionAndStock("RUSAK", "MASUK_STOK")
	if err != nil || k != "RUSAK" || s != "TIDAK_MASUK_STOK" {
		t.Fatalf("got (%q, %q, %v), want (RUSAK, TIDAK_MASUK_STOK, nil)", k, s, err)
	}
	k, s, err = normalizeConditionAndStock("KEDALUWARSA", "MASUK_STOK")
	if err != nil || k != "KEDALUWARSA" || s != "TIDAK_MASUK_STOK" {
		t.Fatalf("got (%q, %q, %v), want (KEDALUWARSA, TIDAK_MASUK_STOK, nil)", k, s, err)
	}
	k, s, err = normalizeConditionAndStock("SEGEL_UTUH", "MASUK_STOK")
	if err != nil || k != "SEGEL_UTUH" || s != "MASUK_STOK" {
		t.Fatalf("got (%q, %q, %v), want (SEGEL_UTUH, MASUK_STOK, nil)", k, s, err)
	}
}

func TestComputeProportionalRefund(t *testing.T) {
	got, err := computeProportionalRefund(3, 10000, 10)
	if err != nil || got != 3000 {
		t.Fatalf("got (%d, %v), want (3000, nil)", got, err)
	}
	got, err = computeProportionalRefund(1, 1000, 3)
	if err != nil || got != 333 {
		t.Fatalf("got (%d, %v), want (333, nil)", got, err)
	}
}

type fakeReturnStore struct {
	sale       SaleForReturn
	detail     ReturnDetail
	createID   int
	createErr  error
	approveErr error
	rejectErr  error
}

func (f *fakeReturnStore) ListReturns(context.Context, ReturnFilter) ([]ReturnSummary, error) {
	return nil, nil
}
func (f *fakeReturnStore) SearchEligibleSales(context.Context, string) ([]EligibleSale, error) {
	return nil, nil
}
func (f *fakeReturnStore) LoadSaleForReturn(context.Context, int) (SaleForReturn, error) {
	return f.sale, nil
}
func (f *fakeReturnStore) CreateReturn(context.Context, auth.User, int, []CreateLineInput) (int, error) {
	return f.createID, f.createErr
}
func (f *fakeReturnStore) GetReturn(context.Context, int) (ReturnDetail, error) {
	return f.detail, nil
}
func (f *fakeReturnStore) ApproveReturn(context.Context, int, auth.User, string) error {
	return f.approveErr
}
func (f *fakeReturnStore) RejectReturn(context.Context, int, auth.User, string) error {
	return f.rejectErr
}

type noopRenderer struct {
	status int
}

func (n *noopRenderer) Render(w http.ResponseWriter, status int, _ string, _ any) {
	n.status = status
	w.WriteHeader(status)
}

func TestHandlerReturnCreateAndRejectValidation(t *testing.T) {
	store := &fakeReturnStore{
		createID: 7,
		detail:   ReturnDetail{IDRetur: 7, NomorRetur: "RTR-20261129-00007", Status: "MENUNGGU_PERSETUJUAN"},
	}
	renderer := &noopRenderer{}
	h := NewHandlerWithStore(store, renderer)

	t.Run("create redirects on valid submission", func(t *testing.T) {
		form := url.Values{
			"id_penjualan":  {"1"},
			"detail_id":     {"10"},
			"qty_10":        {"2"},
			"kondisi_10":    {"SEGEL_UTUH"},
			"status_stok_10": {"MASUK_STOK"},
			"alasan_10":     {"Salah dosis"},
		}
		req := httptest.NewRequest(http.MethodPost, "/retur", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.create(rec, req)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/retur/7?pesan=dibuat" {
			t.Fatalf("got %d (%q)", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("create returns 409 when exceeding returnable quantity", func(t *testing.T) {
		store.createErr = ErrExceedsReturnable
		form := url.Values{
			"id_penjualan": {"1"},
			"detail_id":    {"10"},
			"qty_10":       {"5"},
			"kondisi_10":   {"SEGEL_UTUH"},
			"alasan_10":    {"Berlebih"},
		}
		req := httptest.NewRequest(http.MethodPost, "/retur", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.create(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})

	t.Run("reject returns 422 when note is empty", func(t *testing.T) {
		store.rejectErr = ErrNoteRequired
		form := url.Values{"catatan_penyetuju": {"   "}}
		req := httptest.NewRequest(http.MethodPost, "/retur/7/reject", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", "7")
		rec := httptest.NewRecorder()
		h.reject(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
	})
}
