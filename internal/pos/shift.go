package pos

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/minouse3/sistem-apotek/internal/auth"
	"github.com/minouse3/sistem-apotek/internal/middleware"
	"github.com/minouse3/sistem-apotek/internal/view"
)

type ShiftStore interface {
	GetActiveShift(ctx context.Context, userID int) (*auth.ShiftSummary, error)
	ListShifts(ctx context.Context, user auth.User) ([]auth.ShiftSummary, error)
	OpenShift(ctx context.Context, user auth.User, saldoAwal int, actingAsCashier bool) (int, error)
	CloseShift(ctx context.Context, shiftID int, user auth.User, kasFisikAkhir int) error
}

type ShiftHandler struct {
	store    ShiftStore
	renderer pageRenderer
}

func NewShiftHandler(store ShiftStore, renderer *view.Renderer) *ShiftHandler {
	return &ShiftHandler{store: store, renderer: renderer}
}

func (h *ShiftHandler) Register(mux *http.ServeMux, accounts *auth.Service) {
	access := func(fn http.HandlerFunc) http.Handler {
		return middleware.Require(accounts, fn, auth.RoleKasir, auth.RolePemilik)
	}
	mux.Handle("GET /shift", access(h.page))
	mux.Handle("POST /shift/buka", access(h.open))
	mux.Handle("POST /shift/{id}/tutup", access(h.close))
}

var shiftNotices = map[string]string{
	"buka":  "Shift kasir berhasil dibuka. Transaksi POS Anda akan tercatat pada shift ini.",
	"tutup": "Shift kasir berhasil ditutup.",
}

func (h *ShiftHandler) page(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	h.renderPage(w, r, http.StatusOK, user, shiftNotices[r.URL.Query().Get("pesan")], "", "", "", "", "")
}

func (h *ShiftHandler) open(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}

	saldoStr := strings.TrimSpace(r.PostForm.Get("saldo_awal"))
	acting := r.PostForm.Get("bertugas_kasir") == "on"
	saldo64, err := strconv.ParseInt(saldoStr, 10, 32)
	if err != nil || saldo64 < 0 {
		h.renderPage(w, r, http.StatusUnprocessableEntity, user, "", "Isi saldo awal berupa angka bulat 0 atau lebih.", "", saldoStr, "", "")
		return
	}

	if _, err := h.store.OpenShift(r.Context(), user, int(saldo64), acting); err != nil {
		status, msg := mapShiftError(err)
		if status == http.StatusInternalServerError {
			log.Printf("open shift user=%d: %v", user.ID, err)
		}
		if errors.Is(err, auth.ErrOwnerDutyRequired) {
			h.renderPage(w, r, status, user, "", "", msg, saldoStr, "", "")
			return
		}
		h.renderPage(w, r, status, user, "", msg, "", saldoStr, "", "")
		return
	}

	http.Redirect(w, r, "/shift?pesan=buka", http.StatusSeeOther)
}

func (h *ShiftHandler) close(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id64, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil || id64 <= 0 {
		http.NotFound(w, r)
		return
	}
	id := int(id64)
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}

	kasStr := strings.TrimSpace(r.PostForm.Get("kas_fisik_akhir"))
	kas64, err := strconv.ParseInt(kasStr, 10, 32)
	if err != nil || kas64 < 0 {
		h.renderPage(w, r, http.StatusUnprocessableEntity, user, "", "", "", "", "Isi kas fisik akhir berupa angka bulat 0 atau lebih.", kasStr)
		return
	}

	if err := h.store.CloseShift(r.Context(), id, user, int(kas64)); err != nil {
		if errors.Is(err, auth.ErrShiftNotFound) {
			http.NotFound(w, r)
			return
		}
		status, msg := mapShiftError(err)
		if status == http.StatusInternalServerError {
			log.Printf("close shift id=%d user=%d: %v", id, user.ID, err)
		}
		h.renderPage(w, r, status, user, "", "", "", "", msg, kasStr)
		return
	}

	http.Redirect(w, r, "/shift?pesan=tutup", http.StatusSeeOther)
}

func (h *ShiftHandler) renderPage(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	user auth.User,
	notice string,
	openError string,
	openDutyError string,
	saldoInput string,
	closeError string,
	kasInput string,
) {
	active, err := h.store.GetActiveShift(r.Context(), user.ID)
	loadError := ""
	if err != nil {
		log.Printf("load active shift: %v", err)
		loadError = "Gagal memuat status shift aktif."
	}
	shifts, err := h.store.ListShifts(r.Context(), user)
	if err != nil {
		log.Printf("list shifts: %v", err)
		loadError = "Gagal memuat riwayat shift kasir."
	}

	h.renderer.Render(w, status, "templates/pos/shift.html", struct {
		view.PageMeta
		ActiveShift   *auth.ShiftSummary
		Shifts        []auth.ShiftSummary
		IsOwner       bool
		Notice        string
		LoadError     string
		OpenError     string
		OpenDutyError string
		SaldoInput    string
		CloseError    string
		KasInput      string
	}{
		PageMeta:      view.NewPageMeta(user, "Shift Kasir", "shift"),
		ActiveShift:   active,
		Shifts:        shifts,
		IsOwner:       user.Role == auth.RolePemilik,
		Notice:        notice,
		LoadError:     loadError,
		OpenError:     openError,
		OpenDutyError: openDutyError,
		SaldoInput:    saldoInput,
		CloseError:    closeError,
		KasInput:      kasInput,
	})
}

func mapShiftError(err error) (int, string) {
	switch {
	case errors.Is(err, auth.ErrOwnerDutyRequired):
		return http.StatusUnprocessableEntity, "Centang konfirmasi bahwa Anda sedang bertugas sebagai kasir untuk membuka shift."
	case errors.Is(err, auth.ErrActiveShiftExists):
		return http.StatusConflict, "Anda masih memiliki shift kasir aktif. Tutup shift aktif terlebih dahulu."
	case errors.Is(err, auth.ErrShiftClosed):
		return http.StatusConflict, "Shift kasir ini sudah ditutup."
	case errors.Is(err, auth.ErrShiftOwnership):
		return http.StatusForbidden, "Hanya kasir yang membuka shift yang dapat menutupnya."
	case errors.Is(err, auth.ErrInvalidCashAmount):
		return http.StatusUnprocessableEntity, "Nominal kas harus berupa angka bulat 0 sampai 2.147.483.647."
	default:
		return http.StatusInternalServerError, "Terjadi kesalahan pada server. Coba lagi."
	}
}
