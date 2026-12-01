package retur

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/minouse3/sistem-apotek/internal/auth"
	"github.com/minouse3/sistem-apotek/internal/middleware"
	"github.com/minouse3/sistem-apotek/internal/view"
)

type pageRenderer interface {
	Render(w http.ResponseWriter, status int, page string, data any)
}

type Handler struct {
	store    Store
	renderer pageRenderer
}

func NewHandler(pool *pgxpool.Pool, renderer *view.Renderer) *Handler {
	return NewHandlerWithStore(NewPostgresStore(pool), renderer)
}

func NewHandlerWithStore(store Store, renderer pageRenderer) *Handler {
	return &Handler{store: store, renderer: renderer}
}

func (h *Handler) Register(mux *http.ServeMux, accounts *auth.Service) {
	access := func(fn http.HandlerFunc) http.Handler {
		return middleware.Require(accounts, fn, auth.RoleKasir, auth.RolePemilik)
	}
	ownerOnly := func(fn http.HandlerFunc) http.Handler {
		return middleware.Require(accounts, fn, auth.RolePemilik)
	}

	mux.Handle("GET /retur", access(h.listPage))
	mux.Handle("GET /retur/baru", access(h.newPage))
	mux.Handle("POST /retur", access(h.create))
	mux.Handle("GET /retur/{id}", access(h.detailPage))
	mux.Handle("POST /retur/{id}/approve", ownerOnly(h.approve))
	mux.Handle("POST /retur/{id}/reject", ownerOnly(h.reject))
}

var returNotices = map[string]string{
	"dibuat":    "Pengajuan retur berhasil disimpan dan menunggu persetujuan pemilik.",
	"disetujui": "Retur disetujui dan penyesuaian stok telah diproses.",
	"ditolak":   "Pengajuan retur ditolak. Stok tidak berubah.",
}

func (h *Handler) listPage(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	filter := ReturnFilter{
		Keyword: strings.TrimSpace(r.URL.Query().Get("q")),
		Status:  strings.TrimSpace(r.URL.Query().Get("status")),
	}
	filterError := ""
	if filter.Status != "" && filter.Status != "MENUNGGU_PERSETUJUAN" && filter.Status != "DISETUJUI" && filter.Status != "DITOLAK" {
		filterError = "Filter status tidak dikenal."
		filter.Status = ""
	}

	returns, err := h.store.ListReturns(r.Context(), filter)
	if err != nil {
		log.Printf("list returns: %v", err)
		filterError = "Gagal memuat daftar retur penjualan. Muat ulang halaman."
	}

	h.renderer.Render(w, http.StatusOK, "templates/retur/daftar.html", struct {
		view.PageMeta
		Filter      ReturnFilter
		Returns     []ReturnSummary
		IsOwner     bool
		FilterError string
		Notice      string
	}{
		PageMeta:    view.NewPageMeta(user, "Retur Penjualan", "retur"),
		Filter:      filter,
		Returns:     returns,
		IsOwner:     user.Role == auth.RolePemilik,
		FilterError: filterError,
		Notice:      returNotices[r.URL.Query().Get("pesan")],
	})
}

type newReturnLineForm struct {
	Qty       string
	Kondisi   string
	Status    string
	Alasan    string
	QtyErr    string
	AlasanErr string
}

func (h *Handler) newPage(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	saleIDStr := strings.TrimSpace(r.URL.Query().Get("penjualan"))

	var selectedSale *SaleForReturn
	var formError string
	if saleIDStr != "" {
		saleID, err := strconv.Atoi(saleIDStr)
		if err != nil || saleID <= 0 {
			formError = "ID transaksi tidak valid."
		} else {
			sale, err := h.store.LoadSaleForReturn(r.Context(), saleID)
			if err != nil {
				_, formError = mapReturnError(err)
			} else {
				selectedSale = &sale
			}
		}
	}

	var sales []EligibleSale
	var listError string
	if selectedSale == nil {
		var err error
		sales, err = h.store.SearchEligibleSales(r.Context(), q)
		if err != nil {
			log.Printf("search eligible sales for return: %v", err)
			listError = "Gagal memuat daftar transaksi yang memenuhi syarat retur."
		}
	}

	h.renderer.Render(w, http.StatusOK, "templates/retur/baru.html", struct {
		view.PageMeta
		Keyword      string
		Sales        []EligibleSale
		SelectedSale *SaleForReturn
		LineValues   map[int]newReturnLineForm
		FormError    string
		ListError    string
	}{
		PageMeta:     view.NewPageMeta(user, "Ajukan Retur Penjualan", "retur"),
		Keyword:      q,
		Sales:        sales,
		SelectedSale: selectedSale,
		LineValues:   map[int]newReturnLineForm{},
		FormError:    formError,
		ListError:    listError,
	})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}

	saleID64, err := strconv.ParseInt(strings.TrimSpace(r.PostForm.Get("id_penjualan")), 10, 32)
	if err != nil || saleID64 <= 0 {
		http.Error(w, "ID transaksi tidak valid.", http.StatusBadRequest)
		return
	}
	saleID := int(saleID64)

	detailIDs := r.PostForm["detail_id"]
	lineValues := make(map[int]newReturnLineForm, len(detailIDs))
	var lines []CreateLineInput
	var validationErr string

	for _, idStr := range detailIDs {
		id64, err := strconv.ParseInt(strings.TrimSpace(idStr), 10, 32)
		if err != nil || id64 <= 0 {
			continue
		}
		id := int(id64)
		qtyStr := strings.TrimSpace(r.PostForm.Get(fmt.Sprintf("qty_%d", id)))
		kondisi := strings.TrimSpace(r.PostForm.Get(fmt.Sprintf("kondisi_%d", id)))
		statusStok := strings.TrimSpace(r.PostForm.Get(fmt.Sprintf("status_stok_%d", id)))
		alasan := strings.TrimSpace(r.PostForm.Get(fmt.Sprintf("alasan_%d", id)))
		entry := newReturnLineForm{
			Qty:     qtyStr,
			Kondisi: kondisi,
			Status:  statusStok,
			Alasan:  alasan,
		}
		if qtyStr == "" || qtyStr == "0" {
			lineValues[id] = entry
			continue
		}
		qty64, err := strconv.ParseInt(qtyStr, 10, 32)
		if err != nil || qty64 <= 0 {
			entry.QtyErr = "Isi bilangan bulat positif."
			if validationErr == "" {
				validationErr = "Periksa jumlah retur yang ditandai."
			}
			lineValues[id] = entry
			continue
		}
		if alasan == "" {
			entry.AlasanErr = "Alasan retur wajib diisi."
			if validationErr == "" {
				validationErr = "Isi alasan retur untuk setiap baris yang diretur."
			}
			lineValues[id] = entry
			continue
		}
		lineValues[id] = entry
		lines = append(lines, CreateLineInput{
			IDDetail:    id,
			JumlahDasar: int(qty64),
			AlasanRetur: alasan,
			KondisiObat: kondisi,
			StatusStok:  statusStok,
		})
	}

	if validationErr == "" && len(lines) == 0 {
		validationErr = "Isi jumlah retur pada minimal satu baris obat."
	}

	if validationErr != "" {
		h.renderCreateError(w, r, user, saleID, lineValues, http.StatusUnprocessableEntity, validationErr)
		return
	}

	returID, err := h.store.CreateReturn(r.Context(), user, saleID, lines)
	if err != nil {
		status, msg := mapReturnError(err)
		if status == http.StatusInternalServerError {
			log.Printf("create return for sale %d: %v", saleID, err)
		}
		h.renderCreateError(w, r, user, saleID, lineValues, status, msg)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/retur/%d?pesan=dibuat", returID), http.StatusSeeOther)
}

func (h *Handler) renderCreateError(
	w http.ResponseWriter,
	r *http.Request,
	user auth.User,
	saleID int,
	lineValues map[int]newReturnLineForm,
	status int,
	formError string,
) {
	var selectedSale *SaleForReturn
	var sales []EligibleSale
	sale, err := h.store.LoadSaleForReturn(r.Context(), saleID)
	if err == nil {
		selectedSale = &sale
	} else {
		sales, _ = h.store.SearchEligibleSales(r.Context(), "")
	}
	h.renderer.Render(w, status, "templates/retur/baru.html", struct {
		view.PageMeta
		Keyword      string
		Sales        []EligibleSale
		SelectedSale *SaleForReturn
		LineValues   map[int]newReturnLineForm
		FormError    string
		ListError    string
	}{
		PageMeta:     view.NewPageMeta(user, "Ajukan Retur Penjualan", "retur"),
		Sales:        sales,
		SelectedSale: selectedSale,
		LineValues:   lineValues,
		FormError:    formError,
	})
}

func parseReturnID(r *http.Request) (int, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	return int(id), err == nil && id > 0
}

func (h *Handler) detailPage(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseReturnID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}

	detail, err := h.store.GetReturn(r.Context(), id)
	if errors.Is(err, ErrReturnNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("get return %d: %v", id, err)
		http.Error(w, "Gagal memuat detail retur.", http.StatusInternalServerError)
		return
	}

	h.renderDetail(w, http.StatusOK, user, detail, returNotices[r.URL.Query().Get("pesan")], "", "")
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseReturnID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}
	note := strings.TrimSpace(r.PostForm.Get("catatan_penyetuju"))

	if err := h.store.ApproveReturn(r.Context(), id, user, note); err != nil {
		if errors.Is(err, ErrReturnNotFound) {
			http.NotFound(w, r)
			return
		}
		status, msg := mapReturnError(err)
		if status == http.StatusInternalServerError {
			log.Printf("approve return %d: %v", id, err)
		}
		detail, loadErr := h.store.GetReturn(r.Context(), id)
		if loadErr != nil {
			http.Error(w, msg, status)
			return
		}
		h.renderDetail(w, status, user, detail, "", msg, note)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/retur/%d?pesan=disetujui", id), http.StatusSeeOther)
}

func (h *Handler) reject(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseReturnID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}
	note := strings.TrimSpace(r.PostForm.Get("catatan_penyetuju"))

	if err := h.store.RejectReturn(r.Context(), id, user, note); err != nil {
		if errors.Is(err, ErrReturnNotFound) {
			http.NotFound(w, r)
			return
		}
		status, msg := mapReturnError(err)
		if status == http.StatusInternalServerError {
			log.Printf("reject return %d: %v", id, err)
		}
		detail, loadErr := h.store.GetReturn(r.Context(), id)
		if loadErr != nil {
			http.Error(w, msg, status)
			return
		}
		h.renderDetail(w, status, user, detail, "", msg, note)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/retur/%d?pesan=ditolak", id), http.StatusSeeOther)
}

func (h *Handler) renderDetail(
	w http.ResponseWriter,
	status int,
	user auth.User,
	detail ReturnDetail,
	notice string,
	actionError string,
	noteValue string,
) {
	h.renderer.Render(w, status, "templates/retur/detail.html", struct {
		view.PageMeta
		Return      ReturnDetail
		IsOwner     bool
		Notice      string
		ActionError string
		NoteValue   string
	}{
		PageMeta:    view.NewPageMeta(user, "Retur "+detail.NomorRetur, "retur"),
		Return:      detail,
		IsOwner:     user.Role == auth.RolePemilik,
		Notice:      notice,
		ActionError: actionError,
		NoteValue:   noteValue,
	})
}

func mapReturnError(err error) (int, string) {
	switch {
	case errors.Is(err, ErrSaleNotFound):
		return http.StatusNotFound, "Transaksi penjualan tidak ditemukan."
	case errors.Is(err, ErrSaleCanceled):
		return http.StatusConflict, "Transaksi penjualan ini sudah dibatalkan sehingga tidak dapat diretur."
	case errors.Is(err, ErrReturnWindowClosed):
		return http.StatusUnprocessableEntity, "Retur hanya diperbolehkan dalam 3 hari kalender sejak transaksi."
	case errors.Is(err, ErrNoReturnLines):
		return http.StatusUnprocessableEntity, "Pilih minimal satu baris obat untuk diretur."
	case errors.Is(err, ErrExceedsReturnable):
		return http.StatusConflict, "Jumlah retur melebihi sisa unit yang dapat diretur pada baris tersebut."
	case errors.Is(err, ErrReasonRequired):
		return http.StatusUnprocessableEntity, "Alasan retur wajib diisi maksimal 1.000 karakter."
	case errors.Is(err, ErrNoteRequired):
		return http.StatusUnprocessableEntity, "Catatan penolakan wajib diisi maksimal 1.000 karakter."
	case errors.Is(err, ErrAlreadyProcessed):
		return http.StatusConflict, "Pengajuan retur ini sudah diproses sebelumnya."
	case errors.Is(err, ErrInvalidLine):
		return http.StatusUnprocessableEntity, "Data retur tidak valid. Periksa kembali isian Anda."
	default:
		return http.StatusInternalServerError, "Terjadi kesalahan pada server. Coba lagi."
	}
}
