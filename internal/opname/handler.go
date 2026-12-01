package opname

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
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
		return middleware.Require(accounts, fn, auth.RoleStaf, auth.RolePemilik)
	}
	ownerOnly := func(fn http.HandlerFunc) http.Handler {
		return middleware.Require(accounts, fn, auth.RolePemilik)
	}

	mux.Handle("GET /opname", access(h.listPage))
	mux.Handle("POST /opname", access(h.createSession))
	mux.Handle("GET /opname/{id}/hitung", access(h.countPage))
	mux.Handle("POST /opname/{id}/hitung", access(h.recordCount))
	mux.Handle("POST /opname/{id}/submit", access(h.submitSession))
	mux.Handle("GET /opname/{id}", access(h.detailPage))
	mux.Handle("POST /opname/{id}/approve", ownerOnly(h.approveSession))
	mux.Handle("POST /opname/{id}/reject", ownerOnly(h.rejectSession))
}

var opnameNotices = map[string]string{
	"dibuat":    "Sesi stock opname dibuka. Masukkan hasil hitung fisik per batch.",
	"tersimpan": "Hasil hitung fisik batch berhasil disimpan.",
	"diajukan":  "Sesi stock opname berhasil diajukan untuk peninjauan pemilik.",
	"disetujui": "Penyesuaian stock opname disetujui dan stok batch diperbarui.",
	"ditolak":   "Sesi stock opname ditolak. Stok sistem tidak berubah.",
}

func (h *Handler) listPage(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	filterError := ""
	if statusFilter != "" && statusFilter != "DRAFT" && statusFilter != "MENUNGGU_PERSETUJUAN" && statusFilter != "SELESAI" && statusFilter != "DITOLAK" {
		filterError = "Filter status tidak dikenal."
		statusFilter = ""
	}

	sessions, err := h.store.ListSessions(r.Context(), statusFilter)
	if err != nil {
		log.Printf("list opname sessions: %v", err)
		filterError = "Gagal memuat daftar sesi stock opname. Muat ulang halaman."
	}

	h.renderer.Render(w, http.StatusOK, "templates/opname/daftar.html", struct {
		view.PageMeta
		StatusFilter string
		Sessions     []SessionSummary
		FilterError  string
		Notice       string
	}{
		PageMeta:     view.NewPageMeta(user, "Stock Opname", "opname"),
		StatusFilter: statusFilter,
		Sessions:     sessions,
		FilterError:  filterError,
		Notice:       opnameNotices[r.URL.Query().Get("pesan")],
	})
}

func (h *Handler) createSession(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, err := h.store.CreateSession(r.Context(), user)
	if err != nil {
		log.Printf("create opname session: %v", err)
		http.Error(w, "Gagal membuka sesi stock opname baru.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/opname/%d/hitung?pesan=dibuat", id), http.StatusSeeOther)
}

type countFormError struct {
	BatchID        int
	StokFisik      string
	Alasan         string
	Message        string
	KeepCheckpoint bool
	Checkpoint     int64
}

func parseOpnameID(r *http.Request) (int, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	return int(id), err == nil && id > 0
}

func (h *Handler) countPage(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseOpnameID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	h.renderCountWorkspace(w, r, http.StatusOK, user, id, keyword, opnameNotices[r.URL.Query().Get("pesan")], "", countFormError{})
}

func (h *Handler) recordCount(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseOpnameID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formulir tidak dapat dibaca.", http.StatusBadRequest)
		return
	}

	keyword := strings.TrimSpace(r.PostForm.Get("q"))
	batchID64, errBatch := strconv.ParseInt(strings.TrimSpace(r.PostForm.Get("id_batch")), 10, 32)
	batchID := int(batchID64)
	stokStr := strings.TrimSpace(r.PostForm.Get("stok_fisik"))
	stokFisik64, errStok := strconv.ParseInt(stokStr, 10, 32)
	stokFisik := int(stokFisik64)
	checkpoint, errCP := strconv.ParseInt(strings.TrimSpace(r.PostForm.Get("checkpoint_mutasi")), 10, 64)
	alasan := strings.TrimSpace(r.PostForm.Get("alasan_selisih"))

	if errBatch != nil || batchID <= 0 || errCP != nil || checkpoint < 0 {
		h.renderCountWorkspace(w, r, http.StatusBadRequest, user, id, keyword, "", "Data batch tidak valid.", countFormError{})
		return
	}
	if errStok != nil || stokFisik < 0 || int64(stokFisik) > maxPostgresInt {
		h.renderCountWorkspace(w, r, http.StatusUnprocessableEntity, user, id, keyword, "", "", countFormError{
			BatchID:        batchID,
			StokFisik:      stokStr,
			Alasan:         alasan,
			Message:        "Isi stok fisik berupa bilangan bulat 0 atau lebih.",
			KeepCheckpoint: true,
			Checkpoint:     checkpoint,
		})
		return
	}

	err := h.store.RecordCount(r.Context(), id, user, RecordCountInput{
		IDBatch:          batchID,
		StokFisik:        stokFisik,
		AlasanSelisih:    alasan,
		CheckpointMutasi: checkpoint,
	})
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			http.NotFound(w, r)
			return
		}
		status, msg := mapOpnameError(err)
		if status == http.StatusInternalServerError {
			log.Printf("record opname count session=%d batch=%d: %v", id, batchID, err)
		}
		rowErr := countFormError{
			BatchID:   batchID,
			StokFisik: stokStr,
			Alasan:    alasan,
			Message:   msg,
		}
		if errors.Is(err, ErrReasonRequired) {
			rowErr.KeepCheckpoint = true
			rowErr.Checkpoint = checkpoint
		} else if errors.Is(err, ErrBatchMoved) {
			rowErr.StokFisik = ""
		}
		h.renderCountWorkspace(w, r, status, user, id, keyword, "", "", rowErr)
		return
	}

	target := fmt.Sprintf("/opname/%d/hitung?pesan=tersimpan", id)
	if keyword != "" {
		target += "&q=" + url.QueryEscape(keyword)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (h *Handler) submitSession(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseOpnameID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := h.store.SubmitSession(r.Context(), id); err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			http.NotFound(w, r)
			return
		}
		status, msg := mapOpnameError(err)
		if status == http.StatusInternalServerError {
			log.Printf("submit opname %d: %v", id, err)
		}
		h.renderCountWorkspace(w, r, status, user, id, "", "", msg, countFormError{})
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/opname/%d?pesan=diajukan", id), http.StatusSeeOther)
}

func (h *Handler) renderCountWorkspace(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	user auth.User,
	sessionID int,
	keyword string,
	notice string,
	pageError string,
	rowErr countFormError,
) {
	sess, items, err := h.store.LoadCountWorkspace(r.Context(), sessionID, keyword)
	if errors.Is(err, ErrSessionNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("load opname count workspace %d: %v", sessionID, err)
		http.Error(w, "Gagal memuat halaman penghitungan stock opname.", http.StatusInternalServerError)
		return
	}
	if sess.Status != "DRAFT" {
		http.Redirect(w, r, fmt.Sprintf("/opname/%d", sessionID), http.StatusSeeOther)
		return
	}

	if rowErr.KeepCheckpoint && rowErr.BatchID > 0 {
		for i := range items {
			if items[i].IDBatch == rowErr.BatchID {
				items[i].CheckpointMutasi = rowErr.Checkpoint
				break
			}
		}
	}

	h.renderer.Render(w, status, "templates/opname/hitung.html", struct {
		view.PageMeta
		Session   SessionSummary
		Keyword   string
		Batches   []BlindBatchItem
		Notice    string
		PageError string
		RowError  countFormError
	}{
		PageMeta:  view.NewPageMeta(user, "Hitung Fisik "+sess.NomorSesi, "opname"),
		Session:   sess,
		Keyword:   keyword,
		Batches:   items,
		Notice:    notice,
		PageError: pageError,
		RowError:  rowErr,
	})
}

func (h *Handler) detailPage(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseOpnameID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}

	detail, err := h.store.GetSession(r.Context(), id, user.Role == auth.RolePemilik)
	if errors.Is(err, ErrSessionNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("get opname detail %d: %v", id, err)
		http.Error(w, "Gagal memuat detail stock opname.", http.StatusInternalServerError)
		return
	}

	h.renderDetail(w, http.StatusOK, user, detail, opnameNotices[r.URL.Query().Get("pesan")], "", "")
}

func (h *Handler) approveSession(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseOpnameID(r)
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

	if err := h.store.ApproveSession(r.Context(), id, user, note); err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			http.NotFound(w, r)
			return
		}
		status, msg := mapOpnameError(err)
		if status == http.StatusInternalServerError {
			log.Printf("approve opname %d: %v", id, err)
		}
		detail, loadErr := h.store.GetSession(r.Context(), id, true)
		if loadErr != nil {
			http.Error(w, msg, status)
			return
		}
		h.renderDetail(w, status, user, detail, "", msg, note)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/opname/%d?pesan=disetujui", id), http.StatusSeeOther)
}

func (h *Handler) rejectSession(w http.ResponseWriter, r *http.Request) {
	user, _ := middleware.CurrentUser(r.Context())
	id, ok := parseOpnameID(r)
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

	if err := h.store.RejectSession(r.Context(), id, user, note); err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			http.NotFound(w, r)
			return
		}
		status, msg := mapOpnameError(err)
		if status == http.StatusInternalServerError {
			log.Printf("reject opname %d: %v", id, err)
		}
		detail, loadErr := h.store.GetSession(r.Context(), id, true)
		if loadErr != nil {
			http.Error(w, msg, status)
			return
		}
		h.renderDetail(w, status, user, detail, "", msg, note)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/opname/%d?pesan=ditolak", id), http.StatusSeeOther)
}

func (h *Handler) renderDetail(
	w http.ResponseWriter,
	status int,
	user auth.User,
	detail SessionDetail,
	notice string,
	actionError string,
	noteValue string,
) {
	h.renderer.Render(w, status, "templates/opname/detail.html", struct {
		view.PageMeta
		Session     SessionDetail
		IsOwner     bool
		Notice      string
		ActionError string
		NoteValue   string
	}{
		PageMeta:    view.NewPageMeta(user, "Opname "+detail.NomorSesi, "opname"),
		Session:     detail,
		IsOwner:     user.Role == auth.RolePemilik,
		Notice:      notice,
		ActionError: actionError,
		NoteValue:   noteValue,
	})
}

func mapOpnameError(err error) (int, string) {
	switch {
	case errors.Is(err, ErrSessionNotDraft):
		return http.StatusConflict, "Sesi stock opname sudah diajukan dan tidak dapat diubah lagi."
	case errors.Is(err, ErrSessionPending):
		return http.StatusConflict, "Sesi stock opname ini tidak berada dalam status menunggu persetujuan."
	case errors.Is(err, ErrEmptySession):
		return http.StatusUnprocessableEntity, "Hitung minimal satu batch sebelum mengajukan sesi opname."
	case errors.Is(err, ErrBatchNotFound):
		return http.StatusNotFound, "Batch tidak ditemukan."
	case errors.Is(err, ErrBatchMoved):
		return http.StatusConflict, "Stok batch ini berubah selama penghitungan. Hitung ulang batch ini lalu simpan kembali."
	case errors.Is(err, ErrReasonRequired):
		return http.StatusUnprocessableEntity, "Hasil hitung berbeda dari catatan sistem. Isi alasan selisih untuk menyimpan."
	case errors.Is(err, ErrNoteRequired):
		return http.StatusUnprocessableEntity, "Catatan penolakan wajib diisi maksimal 1.000 karakter."
	case errors.Is(err, ErrNegativeResult):
		return http.StatusConflict, "Penyesuaian dibatalkan karena akan menghasilkan stok negatif. Tolak sesi ini untuk penghitungan ulang."
	case errors.Is(err, ErrInvalidCount):
		return http.StatusUnprocessableEntity, "Data penghitungan tidak valid."
	default:
		return http.StatusInternalServerError, "Terjadi kesalahan pada server. Coba lagi."
	}
}
