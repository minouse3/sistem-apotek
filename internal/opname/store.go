package opname

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/minouse3/sistem-apotek/internal/auth"
)

var wibLocation = time.FixedZone("WIB", 7*60*60)

const maxPostgresInt = int64(math.MaxInt32)

var (
	ErrSessionNotFound  = errors.New("sesi stock opname tidak ditemukan")
	ErrSessionNotDraft  = errors.New("sesi stock opname tidak lagi berstatus draft")
	ErrSessionPending   = errors.New("sesi stock opname belum diajukan atau sudah diproses")
	ErrEmptySession     = errors.New("hitung minimal satu batch sebelum mengajukan sesi")
	ErrBatchNotFound    = errors.New("batch tidak ditemukan")
	ErrInvalidCount     = errors.New("jumlah stok fisik tidak valid")
	ErrBatchMoved       = errors.New("stok batch berubah selama penghitungan")
	ErrReasonRequired   = errors.New("alasan selisih wajib diisi")
	ErrNoteRequired     = errors.New("catatan penolakan wajib diisi")
	ErrNegativeResult   = errors.New("penyesuaian menyebabkan stok menjadi negatif")
)

type SessionSummary struct {
	IDStockOpname int
	NomorSesi     string
	TanggalLabel  string
	NamaPembuat   string
	Status        string
	StatusLabel   string
	BadgeClass    string
	JumlahBatch   int
}

// BlindBatchItem deliberately omits stok_tersisa, stok_sistem, and selisih_stok.
type BlindBatchItem struct {
	IDBatch          int
	KodeObat         string
	NamaObat         string
	LokasiRak        string
	SatuanDasar      string
	NomorBatch       string
	ExpiryDate       string
	CheckpointMutasi int64
	SudahDihitung    bool
	StokFisikTerakhir int
	UrutanTerakhir   int
	AlasanTerakhir   string
}

// BlindCountRow holds submitted count history without revealing system stock or variance.
type BlindCountRow struct {
	IDBatch            int
	KodeObat           string
	NamaObat           string
	LokasiRak          string
	SatuanDasar        string
	NomorBatch         string
	ExpiryDate         string
	StokFisik          int
	AlasanSelisih      string
	UrutanPenghitungan int
	NamaPenghitung     string
	WaktuHitungLabel   string
}

// OwnerReviewRow is populated strictly for pemilik after a session leaves DRAFT.
type OwnerReviewRow struct {
	IDBatch            int
	KodeObat           string
	NamaObat           string
	LokasiRak          string
	SatuanDasar        string
	NomorBatch         string
	ExpiryDate         string
	StokSistem         int
	StokFisik          int
	SelisihStok        int
	StokSaatIni        int
	ProyeksiStok       int
	AlasanSelisih      string
	UrutanPenghitungan int
	NamaPenghitung     string
	WaktuHitungLabel   string
	StatusHasil        string
}

type SessionDetail struct {
	IDStockOpname       int
	NomorSesi           string
	TanggalLabel        string
	NamaPembuat         string
	NamaPenyetuju       string
	Status              string
	StatusLabel         string
	BadgeClass          string
	CatatanPenyetuju    string
	WaktuPersetujuanLbl string
	BlindRows           []BlindCountRow
	OwnerRows           []OwnerReviewRow
	ShowOwnerReview     bool
}

type RecordCountInput struct {
	IDBatch          int
	StokFisik        int
	AlasanSelisih    string
	CheckpointMutasi int64
}

type Store interface {
	ListSessions(ctx context.Context, status string) ([]SessionSummary, error)
	CreateSession(ctx context.Context, user auth.User) (int, error)
	LoadCountWorkspace(ctx context.Context, sessionID int, keyword string) (SessionSummary, []BlindBatchItem, error)
	RecordCount(ctx context.Context, sessionID int, user auth.User, input RecordCountInput) error
	SubmitSession(ctx context.Context, sessionID int) error
	GetSession(ctx context.Context, sessionID int, isOwner bool) (SessionDetail, error)
	ApproveSession(ctx context.Context, sessionID int, owner auth.User, note string) error
	RejectSession(ctx context.Context, sessionID int, owner auth.User, note string) error
}

type PostgresStore struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool, now: time.Now}
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func sessionStatusMeta(status string) (string, string) {
	switch status {
	case "DRAFT":
		return "Draft", "sw-badge-neutral"
	case "MENUNGGU_PERSETUJUAN":
		return "Menunggu Persetujuan", "sw-badge-amber"
	case "SELESAI":
		return "Selesai", "sw-badge-sage"
	case "DITOLAK":
		return "Ditolak", "sw-badge-rose"
	default:
		return status, "sw-badge-neutral"
	}
}

// applyVariance computes resulting stock from current stock + latest saved variance.
func applyVariance(currentStock, variance int) (int, error) {
	next := int64(currentStock) + int64(variance)
	if next < 0 {
		return 0, ErrNegativeResult
	}
	if next > maxPostgresInt {
		return 0, ErrInvalidCount
	}
	return int(next), nil
}

func (s *PostgresStore) ListSessions(ctx context.Context, status string) ([]SessionSummary, error) {
	status = strings.TrimSpace(status)
	rows, err := s.pool.Query(ctx, `
		SELECT
			so.id_stock_opname,
			so.nomor_sesi,
			TO_CHAR(so.tanggal_opname, 'DD-MM-YYYY'),
			u.nama_pengguna,
			so.status,
			(SELECT COUNT(DISTINCT d.id_batch)::INT FROM detail_stock_opname d WHERE d.id_stock_opname = so.id_stock_opname)
		FROM stock_opname so
		JOIN pengguna u ON u.id_pengguna = so.id_pengguna
		WHERE ($1 = '' OR so.status = $1)
		ORDER BY so.id_stock_opname DESC
		LIMIT 100
	`, status)
	if err != nil {
		return nil, fmt.Errorf("list opname sessions: %w", err)
	}
	defer rows.Close()

	var list []SessionSummary
	for rows.Next() {
		var item SessionSummary
		if err := rows.Scan(
			&item.IDStockOpname, &item.NomorSesi, &item.TanggalLabel,
			&item.NamaPembuat, &item.Status, &item.JumlahBatch,
		); err != nil {
			return nil, fmt.Errorf("scan opname session: %w", err)
		}
		item.StatusLabel, item.BadgeClass = sessionStatusMeta(item.Status)
		list = append(list, item)
	}
	return list, rows.Err()
}

func (s *PostgresStore) CreateSession(ctx context.Context, user auth.User) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin create opname: %w", err)
	}
	defer tx.Rollback(ctx)

	var id int
	if err := tx.QueryRow(ctx, `SELECT nextval('stock_opname_id_stock_opname_seq')`).Scan(&id); err != nil {
		return 0, fmt.Errorf("next opname id: %w", err)
	}
	nowWIB := s.now().In(wibLocation)
	nomorSesi := fmt.Sprintf("SO-%s-%05d", nowWIB.Format("20060102"), id)

	_, err = tx.Exec(ctx, `
		INSERT INTO stock_opname (id_stock_opname, nomor_sesi, tanggal_opname, id_pengguna, status)
		VALUES ($1, $2, $3::date, $4, 'DRAFT')
	`, id, nomorSesi, nowWIB.Format("2006-01-02"), user.ID)
	if err != nil {
		return 0, fmt.Errorf("insert stock_opname: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit opname session: %w", err)
	}
	return id, nil
}

func (s *PostgresStore) LoadCountWorkspace(ctx context.Context, sessionID int, keyword string) (SessionSummary, []BlindBatchItem, error) {
	var sess SessionSummary
	err := s.pool.QueryRow(ctx, `
		SELECT
			so.id_stock_opname,
			so.nomor_sesi,
			TO_CHAR(so.tanggal_opname, 'DD-MM-YYYY'),
			u.nama_pengguna,
			so.status,
			(SELECT COUNT(DISTINCT d.id_batch)::INT FROM detail_stock_opname d WHERE d.id_stock_opname = so.id_stock_opname)
		FROM stock_opname so
		JOIN pengguna u ON u.id_pengguna = so.id_pengguna
		WHERE so.id_stock_opname = $1
	`, sessionID).Scan(
		&sess.IDStockOpname, &sess.NomorSesi, &sess.TanggalLabel,
		&sess.NamaPembuat, &sess.Status, &sess.JumlahBatch,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionSummary{}, nil, ErrSessionNotFound
	}
	if err != nil {
		return SessionSummary{}, nil, fmt.Errorf("load opname workspace header: %w", err)
	}
	sess.StatusLabel, sess.BadgeClass = sessionStatusMeta(sess.Status)

	keyword = escapeLike(strings.TrimSpace(keyword))
	// Blind query: intentionally omits b.stok_tersisa, d.stok_sistem, and d.selisih_stok.
	rows, err := s.pool.Query(ctx, `
		SELECT
			b.id_batch,
			o.kode_obat,
			o.nama_obat,
			o.lokasi_rak,
			sd.nama_satuan,
			b.nomor_batch,
			TO_CHAR(b.tanggal_kedaluwarsa, 'DD-MM-YYYY'),
			COALESCE((SELECT MAX(m.id_mutasi) FROM mutasi_stok m WHERE m.id_batch = b.id_batch), 0)::BIGINT AS checkpoint_mutasi,
			latest.stok_fisik,
			latest.urutan_penghitungan,
			latest.alasan_selisih
		FROM batch b
		JOIN obat o ON o.id_obat = b.id_obat
		JOIN satuan sd ON sd.id_satuan = o.satuan_dasar_id
		LEFT JOIN LATERAL (
			SELECT d.stok_fisik, d.urutan_penghitungan, d.alasan_selisih
			FROM detail_stock_opname d
			WHERE d.id_stock_opname = $1 AND d.id_batch = b.id_batch
			ORDER BY d.urutan_penghitungan DESC
			LIMIT 1
		) latest ON TRUE
		WHERE ($2 = '' OR o.kode_obat ILIKE '%' || $2 || '%' ESCAPE '\' OR o.nama_obat ILIKE '%' || $2 || '%' ESCAPE '\' OR b.nomor_batch ILIKE '%' || $2 || '%' ESCAPE '\' OR o.lokasi_rak ILIKE '%' || $2 || '%' ESCAPE '\')
		ORDER BY o.lokasi_rak ASC, o.nama_obat ASC, b.tanggal_kedaluwarsa ASC, b.id_batch ASC
		LIMIT 200
	`, sessionID, keyword)
	if err != nil {
		return SessionSummary{}, nil, fmt.Errorf("load blind opname batches: %w", err)
	}
	defer rows.Close()

	var items []BlindBatchItem
	for rows.Next() {
		var it BlindBatchItem
		var stokFisik, urutan *int
		var alasan *string
		if err := rows.Scan(
			&it.IDBatch, &it.KodeObat, &it.NamaObat, &it.LokasiRak, &it.SatuanDasar,
			&it.NomorBatch, &it.ExpiryDate, &it.CheckpointMutasi,
			&stokFisik, &urutan, &alasan,
		); err != nil {
			return SessionSummary{}, nil, fmt.Errorf("scan blind batch: %w", err)
		}
		if urutan != nil {
			it.SudahDihitung = true
			it.UrutanTerakhir = *urutan
			if stokFisik != nil {
				it.StokFisikTerakhir = *stokFisik
			}
			if alasan != nil {
				it.AlasanTerakhir = *alasan
			}
		}
		items = append(items, it)
	}
	return sess, items, rows.Err()
}

func (s *PostgresStore) RecordCount(ctx context.Context, sessionID int, user auth.User, input RecordCountInput) error {
	if input.IDBatch <= 0 || input.StokFisik < 0 || int64(input.StokFisik) > maxPostgresInt || input.CheckpointMutasi < 0 {
		return ErrInvalidCount
	}
	alasan := strings.TrimSpace(input.AlasanSelisih)
	if !utf8.ValidString(alasan) || utf8.RuneCountInString(alasan) > 1000 || strings.ContainsRune(alasan, 0) {
		return ErrInvalidCount
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin record opname count: %w", err)
	}
	defer tx.Rollback(ctx)

	var sessStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM stock_opname WHERE id_stock_opname = $1 FOR SHARE`, sessionID).Scan(&sessStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSessionNotFound
	}
	if err != nil {
		return fmt.Errorf("lock opname session: %w", err)
	}
	if sessStatus != "DRAFT" {
		return ErrSessionNotDraft
	}

	var stokSistem int
	err = tx.QueryRow(ctx, `SELECT stok_tersisa FROM batch WHERE id_batch = $1 FOR UPDATE`, input.IDBatch).Scan(&stokSistem)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBatchNotFound
	}
	if err != nil {
		return fmt.Errorf("lock batch for opname: %w", err)
	}

	var currentCheckpoint int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(id_mutasi), 0)::BIGINT FROM mutasi_stok WHERE id_batch = $1`, input.IDBatch).Scan(&currentCheckpoint); err != nil {
		return fmt.Errorf("check batch ledger checkpoint: %w", err)
	}
	if currentCheckpoint != input.CheckpointMutasi {
		return ErrBatchMoved
	}

	selisih := input.StokFisik - stokSistem
	if selisih != 0 && alasan == "" {
		// Intentionally do not reveal stokSistem or selisih.
		return ErrReasonRequired
	}

	var nextSeq int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(urutan_penghitungan), 0)::INT + 1
		FROM detail_stock_opname
		WHERE id_stock_opname = $1 AND id_batch = $2
	`, sessionID, input.IDBatch).Scan(&nextSeq); err != nil {
		return fmt.Errorf("next opname revision: %w", err)
	}

	var alasanArg any
	if alasan != "" {
		alasanArg = alasan
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO detail_stock_opname (
			id_stock_opname, id_batch, stok_sistem, stok_fisik, selisih_stok,
			alasan_selisih, urutan_penghitungan, id_pengguna, waktu_hitung, status_hasil
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW(), 'PENDING')
	`, sessionID, input.IDBatch, stokSistem, input.StokFisik, selisih, alasanArg, nextSeq, user.ID)
	if err != nil {
		return fmt.Errorf("insert detail_stock_opname: %w", err)
	}

	return tx.Commit(ctx)
}

func (s *PostgresStore) SubmitSession(ctx context.Context, sessionID int) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin submit opname: %w", err)
	}
	defer tx.Rollback(ctx)

	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM stock_opname WHERE id_stock_opname = $1 FOR UPDATE`, sessionID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSessionNotFound
	}
	if err != nil {
		return fmt.Errorf("lock opname for submit: %w", err)
	}
	if status != "DRAFT" {
		return ErrSessionNotDraft
	}

	var counted int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM detail_stock_opname WHERE id_stock_opname = $1`, sessionID).Scan(&counted); err != nil {
		return fmt.Errorf("count opname details: %w", err)
	}
	if counted == 0 {
		return ErrEmptySession
	}

	if _, err := tx.Exec(ctx, `UPDATE stock_opname SET status = 'MENUNGGU_PERSETUJUAN' WHERE id_stock_opname = $1`, sessionID); err != nil {
		return fmt.Errorf("submit opname session: %w", err)
	}

	return tx.Commit(ctx)
}

func (s *PostgresStore) GetSession(ctx context.Context, sessionID int, isOwner bool) (SessionDetail, error) {
	var d SessionDetail
	var namaPenyetuju, catatan *string
	var waktuPersetujuan *time.Time

	err := s.pool.QueryRow(ctx, `
		SELECT
			so.id_stock_opname,
			so.nomor_sesi,
			TO_CHAR(so.tanggal_opname, 'DD-MM-YYYY'),
			up.nama_pengguna,
			ua.nama_pengguna,
			so.status,
			so.catatan_penyetuju,
			so.waktu_persetujuan
		FROM stock_opname so
		JOIN pengguna up ON up.id_pengguna = so.id_pengguna
		LEFT JOIN pengguna ua ON ua.id_pengguna = so.id_pengguna_penyetuju
		WHERE so.id_stock_opname = $1
	`, sessionID).Scan(
		&d.IDStockOpname, &d.NomorSesi, &d.TanggalLabel,
		&d.NamaPembuat, &namaPenyetuju, &d.Status, &catatan, &waktuPersetujuan,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionDetail{}, ErrSessionNotFound
	}
	if err != nil {
		return SessionDetail{}, fmt.Errorf("get opname session: %w", err)
	}
	d.StatusLabel, d.BadgeClass = sessionStatusMeta(d.Status)
	if namaPenyetuju != nil {
		d.NamaPenyetuju = *namaPenyetuju
	}
	if catatan != nil {
		d.CatatanPenyetuju = *catatan
	}
	if waktuPersetujuan != nil {
		d.WaktuPersetujuanLbl = waktuPersetujuan.In(wibLocation).Format("02-01-2006 15:04")
	}

	// Only pemilik viewing a submitted (non-DRAFT) session may read stok_sistem and selisih_stok.
	d.ShowOwnerReview = isOwner && d.Status != "DRAFT"

	if d.ShowOwnerReview {
		rows, err := s.pool.Query(ctx, `
			SELECT DISTINCT ON (d.id_batch)
				d.id_batch,
				o.kode_obat,
				o.nama_obat,
				o.lokasi_rak,
				sd.nama_satuan,
				b.nomor_batch,
				TO_CHAR(b.tanggal_kedaluwarsa, 'DD-MM-YYYY'),
				d.stok_sistem,
				d.stok_fisik,
				d.selisih_stok,
				b.stok_tersisa,
				COALESCE(d.alasan_selisih, ''),
				d.urutan_penghitungan,
				u.nama_pengguna,
				d.waktu_hitung,
				d.status_hasil
			FROM detail_stock_opname d
			JOIN batch b ON b.id_batch = d.id_batch
			JOIN obat o ON o.id_obat = b.id_obat
			JOIN satuan sd ON sd.id_satuan = o.satuan_dasar_id
			JOIN pengguna u ON u.id_pengguna = d.id_pengguna
			WHERE d.id_stock_opname = $1
			ORDER BY d.id_batch ASC, d.urutan_penghitungan DESC
		`, sessionID)
		if err != nil {
			return SessionDetail{}, fmt.Errorf("get owner opname review rows: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var r OwnerReviewRow
			var ts time.Time
			if err := rows.Scan(
				&r.IDBatch, &r.KodeObat, &r.NamaObat, &r.LokasiRak, &r.SatuanDasar,
				&r.NomorBatch, &r.ExpiryDate, &r.StokSistem, &r.StokFisik,
				&r.SelisihStok, &r.StokSaatIni, &r.AlasanSelisih, &r.UrutanPenghitungan,
				&r.NamaPenghitung, &ts, &r.StatusHasil,
			); err != nil {
				return SessionDetail{}, fmt.Errorf("scan owner opname row: %w", err)
			}
			r.ProyeksiStok = r.StokSaatIni + r.SelisihStok
			r.WaktuHitungLabel = ts.In(wibLocation).Format("02-01-2006 15:04")
			d.OwnerRows = append(d.OwnerRows, r)
		}
		return d, rows.Err()
	}

	// Blind view: omits stok_sistem, selisih_stok, and batch.stok_tersisa completely.
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (d.id_batch)
			d.id_batch,
			o.kode_obat,
			o.nama_obat,
			o.lokasi_rak,
			sd.nama_satuan,
			b.nomor_batch,
			TO_CHAR(b.tanggal_kedaluwarsa, 'DD-MM-YYYY'),
			d.stok_fisik,
			COALESCE(d.alasan_selisih, ''),
			d.urutan_penghitungan,
			u.nama_pengguna,
			d.waktu_hitung
		FROM detail_stock_opname d
		JOIN batch b ON b.id_batch = d.id_batch
		JOIN obat o ON o.id_obat = b.id_obat
		JOIN satuan sd ON sd.id_satuan = o.satuan_dasar_id
		JOIN pengguna u ON u.id_pengguna = d.id_pengguna
		WHERE d.id_stock_opname = $1
		ORDER BY d.id_batch ASC, d.urutan_penghitungan DESC
	`, sessionID)
	if err != nil {
		return SessionDetail{}, fmt.Errorf("get blind opname rows: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var r BlindCountRow
		var ts time.Time
		if err := rows.Scan(
			&r.IDBatch, &r.KodeObat, &r.NamaObat, &r.LokasiRak, &r.SatuanDasar,
			&r.NomorBatch, &r.ExpiryDate, &r.StokFisik, &r.AlasanSelisih,
			&r.UrutanPenghitungan, &r.NamaPenghitung, &ts,
		); err != nil {
			return SessionDetail{}, fmt.Errorf("scan blind opname row: %w", err)
		}
		r.WaktuHitungLabel = ts.In(wibLocation).Format("02-01-2006 15:04")
		d.BlindRows = append(d.BlindRows, r)
	}
	return d, rows.Err()
}

func (s *PostgresStore) ApproveSession(ctx context.Context, sessionID int, owner auth.User, note string) error {
	note = strings.TrimSpace(note)
	if !utf8.ValidString(note) || utf8.RuneCountInString(note) > 1000 || strings.ContainsRune(note, 0) {
		return ErrInvalidCount
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin approve opname: %w", err)
	}
	defer tx.Rollback(ctx)

	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM stock_opname WHERE id_stock_opname = $1 FOR UPDATE`, sessionID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSessionNotFound
	}
	if err != nil {
		return fmt.Errorf("lock opname for approve: %w", err)
	}
	if status != "MENUNGGU_PERSETUJUAN" {
		return ErrSessionPending
	}

	type latestAdjustment struct {
		idBatch int
		selisih int
	}
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT ON (id_batch) id_batch, selisih_stok
		FROM detail_stock_opname
		WHERE id_stock_opname = $1
		ORDER BY id_batch ASC, urutan_penghitungan DESC
	`, sessionID)
	if err != nil {
		return fmt.Errorf("load latest opname variances: %w", err)
	}
	var adjustments []latestAdjustment
	for rows.Next() {
		var adj latestAdjustment
		if err := rows.Scan(&adj.idBatch, &adj.selisih); err != nil {
			rows.Close()
			return fmt.Errorf("scan opname variance: %w", err)
		}
		adjustments = append(adjustments, adj)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(adjustments) == 0 {
		return ErrEmptySession
	}

	for _, adj := range adjustments {
		var currentStock int
		var nomorBatch string
		if err := tx.QueryRow(ctx, `SELECT stok_tersisa, nomor_batch FROM batch WHERE id_batch = $1 FOR UPDATE`, adj.idBatch).Scan(&currentStock, &nomorBatch); err != nil {
			return fmt.Errorf("lock batch %d for opname approval: %w", adj.idBatch, err)
		}
		resulting, err := applyVariance(currentStock, adj.selisih)
		if err != nil {
			return fmt.Errorf("%w: batch %s", err, nomorBatch)
		}
		if adj.selisih != 0 {
			if _, err := tx.Exec(ctx, `
				UPDATE batch
				SET stok_tersisa = $1,
				    status_batch = CASE
				        WHEN $1 = 0 THEN 'HABIS'
				        WHEN tanggal_kedaluwarsa < (NOW() AT TIME ZONE 'Asia/Jakarta')::date THEN 'KEDALUWARSA'
				        WHEN tanggal_kedaluwarsa <= (NOW() AT TIME ZONE 'Asia/Jakarta')::date + 30 THEN 'HAMPIR_ED'
				        ELSE 'AKTIF'
				    END
				WHERE id_batch = $2
			`, resulting, adj.idBatch); err != nil {
				return fmt.Errorf("apply opname adjustment to batch %d: %w", adj.idBatch, err)
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO mutasi_stok (
					id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna
				) VALUES ($1, 'PENYESUAIAN_OPNAME', $2, 'stock_opname', $3, $4)
			`, adj.idBatch, adj.selisih, sessionID, owner.ID); err != nil {
				return fmt.Errorf("insert opname ledger: %w", err)
			}
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE detail_stock_opname SET status_hasil = 'SELESAI' WHERE id_stock_opname = $1`, sessionID); err != nil {
		return fmt.Errorf("mark opname details selesai: %w", err)
	}

	var noteArg any
	if note != "" {
		noteArg = note
	}
	if _, err := tx.Exec(ctx, `
		UPDATE stock_opname
		SET status = 'SELESAI',
		    id_pengguna_penyetuju = $1,
		    catatan_penyetuju = $2,
		    waktu_persetujuan = NOW()
		WHERE id_stock_opname = $3
	`, owner.ID, noteArg, sessionID); err != nil {
		return fmt.Errorf("mark opname selesai: %w", err)
	}

	return tx.Commit(ctx)
}

func (s *PostgresStore) RejectSession(ctx context.Context, sessionID int, owner auth.User, note string) error {
	note = strings.TrimSpace(note)
	if note == "" || !utf8.ValidString(note) || utf8.RuneCountInString(note) > 1000 || strings.ContainsRune(note, 0) {
		return ErrNoteRequired
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reject opname: %w", err)
	}
	defer tx.Rollback(ctx)

	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM stock_opname WHERE id_stock_opname = $1 FOR UPDATE`, sessionID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSessionNotFound
	}
	if err != nil {
		return fmt.Errorf("lock opname for reject: %w", err)
	}
	if status != "MENUNGGU_PERSETUJUAN" {
		return ErrSessionPending
	}

	if _, err := tx.Exec(ctx, `
		UPDATE stock_opname
		SET status = 'DITOLAK',
		    id_pengguna_penyetuju = $1,
		    catatan_penyetuju = $2,
		    waktu_persetujuan = NOW()
		WHERE id_stock_opname = $3
	`, owner.ID, note, sessionID); err != nil {
		return fmt.Errorf("reject opname session: %w", err)
	}

	return tx.Commit(ctx)
}
