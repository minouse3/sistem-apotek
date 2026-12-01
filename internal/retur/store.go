package retur

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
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
	ErrReturnNotFound     = errors.New("retur tidak ditemukan")
	ErrSaleNotFound       = errors.New("transaksi penjualan tidak ditemukan")
	ErrSaleCanceled       = errors.New("transaksi penjualan sudah dibatalkan")
	ErrReturnWindowClosed = errors.New("batas waktu retur 3 hari kalender sudah lewat")
	ErrNoReturnLines      = errors.New("pilih minimal satu baris obat untuk diretur")
	ErrExceedsReturnable  = errors.New("jumlah retur melebihi sisa yang dapat diretur")
	ErrInvalidLine        = errors.New("data baris retur tidak valid")
	ErrReasonRequired     = errors.New("alasan retur wajib diisi")
	ErrNoteRequired       = errors.New("catatan penolakan wajib diisi")
	ErrAlreadyProcessed   = errors.New("retur ini sudah diproses")
)

type ReturnFilter struct {
	Keyword string
	Status  string
}

type ReturnSummary struct {
	IDRetur           int
	NomorRetur        string
	IDPenjualan       int
	NomorTransaksi    string
	TanggalLabel      string
	NamaPengaju       string
	TotalPengembalian int
	Status            string
	StatusLabel       string
	BadgeClass        string
}

type EligibleSale struct {
	IDPenjualan      int
	NomorTransaksi   string
	TanggalLabel     string
	NamaKasir        string
	MetodePembayaran string
	TotalPenjualan   int
}

type ReturnableDetail struct {
	IDDetail        int
	IDItem          int
	IDBatch         int
	KodeObat        string
	NamaObat        string
	NamaSatuan      string
	SatuanDasar     string
	NomorBatch      string
	ExpiryDate      string
	JumlahTerjual   int
	JumlahTerkunci  int
	SisaRetur       int
	ItemSubtotal    int
	ItemJumlahDasar int
}

type SaleForReturn struct {
	IDPenjualan      int
	NomorTransaksi   string
	TanggalLabel     string
	NamaKasir        string
	MetodePembayaran string
	TotalPenjualan   int
	Lines            []ReturnableDetail
}

type CreateLineInput struct {
	IDDetail    int
	JumlahDasar int
	AlasanRetur string
	KondisiObat string
	StatusStok  string
}

type ReturnDetailLine struct {
	IDDetailRetur        int
	IDDetail             int
	IDBatch              int
	KodeObat             string
	NamaObat             string
	SatuanDasar          string
	NomorBatch           string
	ExpiryDate           string
	JumlahDasar          int
	AlasanRetur          string
	KondisiObat          string
	KondisiLabel         string
	StatusStok           string
	StatusStokLabel      string
	SubtotalPengembalian int
}

type ReturnDetail struct {
	IDRetur           int
	NomorRetur        string
	IDPenjualan       int
	NomorTransaksi    string
	TanggalReturLabel string
	TanggalJualLabel  string
	NamaPengaju       string
	NamaPenyetuju     string
	TotalPengembalian int
	Status            string
	StatusLabel       string
	BadgeClass        string
	CatatanPenyetuju  string
	WaktuSelesaiLabel string
	Lines             []ReturnDetailLine
}

type Store interface {
	ListReturns(ctx context.Context, filter ReturnFilter) ([]ReturnSummary, error)
	SearchEligibleSales(ctx context.Context, keyword string) ([]EligibleSale, error)
	LoadSaleForReturn(ctx context.Context, saleID int) (SaleForReturn, error)
	CreateReturn(ctx context.Context, user auth.User, saleID int, lines []CreateLineInput) (int, error)
	GetReturn(ctx context.Context, id int) (ReturnDetail, error)
	ApproveReturn(ctx context.Context, id int, owner auth.User, note string) error
	RejectReturn(ctx context.Context, id int, owner auth.User, note string) error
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

func withinReturnWindow(saleTime, now time.Time) bool {
	saleWIB := saleTime.In(wibLocation)
	nowWIB := now.In(wibLocation)
	saleDay := time.Date(saleWIB.Year(), saleWIB.Month(), saleWIB.Day(), 0, 0, 0, 0, wibLocation)
	nowDay := time.Date(nowWIB.Year(), nowWIB.Month(), nowWIB.Day(), 0, 0, 0, 0, wibLocation)
	days := int(nowDay.Sub(saleDay) / (24 * time.Hour))
	return days >= 0 && days <= 3
}

func computeProportionalRefund(qty, itemSubtotal, itemBaseQty int) (int, error) {
	if qty <= 0 || itemBaseQty <= 0 || itemSubtotal < 0 {
		return 0, ErrInvalidLine
	}
	num := int64(qty)*int64(itemSubtotal) + int64(itemBaseQty)/2
	res := num / int64(itemBaseQty)
	if res > maxPostgresInt {
		return 0, ErrInvalidLine
	}
	return int(res), nil
}

func normalizeConditionAndStock(kondisi, statusStok string) (string, string, error) {
	kondisi = strings.ToUpper(strings.TrimSpace(kondisi))
	statusStok = strings.ToUpper(strings.TrimSpace(statusStok))
	switch kondisi {
	case "SEGEL_UTUH":
		if statusStok == "" {
			statusStok = "MASUK_STOK"
		}
		if statusStok != "MASUK_STOK" && statusStok != "TIDAK_MASUK_STOK" {
			return "", "", ErrInvalidLine
		}
		return kondisi, statusStok, nil
	case "RUSAK", "KEDALUWARSA":
		// Damaged or expired returned items must never re-enter sellable stock.
		return kondisi, "TIDAK_MASUK_STOK", nil
	default:
		return "", "", ErrInvalidLine
	}
}

func returnStatusMeta(status string) (string, string) {
	switch status {
	case "MENUNGGU_PERSETUJUAN":
		return "Menunggu Persetujuan", "sw-badge-amber"
	case "DISETUJUI":
		return "Disetujui", "sw-badge-sage"
	case "DITOLAK":
		return "Ditolak", "sw-badge-rose"
	default:
		return status, "sw-badge-neutral"
	}
}

func kondisiLabel(kondisi string) string {
	switch kondisi {
	case "SEGEL_UTUH":
		return "Segel utuh"
	case "RUSAK":
		return "Kemasan rusak"
	case "KEDALUWARSA":
		return "Kedaluwarsa / hampir ED"
	default:
		return kondisi
	}
}

func statusStokLabel(status string) string {
	switch status {
	case "MASUK_STOK":
		return "Masuk stok"
	case "TIDAK_MASUK_STOK":
		return "Tidak masuk stok"
	default:
		return status
	}
}

func (s *PostgresStore) ListReturns(ctx context.Context, filter ReturnFilter) ([]ReturnSummary, error) {
	keyword := escapeLike(strings.TrimSpace(filter.Keyword))
	status := strings.TrimSpace(filter.Status)

	rows, err := s.pool.Query(ctx, `
		SELECT
			rp.id_retur,
			rp.nomor_retur,
			rp.id_penjualan,
			p.nomor_transaksi,
			rp.tanggal_retur,
			u.nama_pengguna,
			rp.total_pengembalian,
			rp.status
		FROM retur_penjualan rp
		JOIN penjualan p ON p.id_penjualan = rp.id_penjualan
		JOIN pengguna u ON u.id_pengguna = rp.id_pengguna
		WHERE ($1 = '' OR rp.nomor_retur ILIKE '%' || $1 || '%' ESCAPE '\' OR p.nomor_transaksi ILIKE '%' || $1 || '%' ESCAPE '\' OR u.nama_pengguna ILIKE '%' || $1 || '%' ESCAPE '\')
		  AND ($2 = '' OR rp.status = $2)
		ORDER BY rp.tanggal_retur DESC, rp.id_retur DESC
		LIMIT 100
	`, keyword, status)
	if err != nil {
		return nil, fmt.Errorf("list returns: %w", err)
	}
	defer rows.Close()

	var list []ReturnSummary
	for rows.Next() {
		var r ReturnSummary
		var ts time.Time
		if err := rows.Scan(
			&r.IDRetur, &r.NomorRetur, &r.IDPenjualan, &r.NomorTransaksi,
			&ts, &r.NamaPengaju, &r.TotalPengembalian, &r.Status,
		); err != nil {
			return nil, fmt.Errorf("scan return summary: %w", err)
		}
		r.TanggalLabel = ts.In(wibLocation).Format("02-01-2006 15:04")
		r.StatusLabel, r.BadgeClass = returnStatusMeta(r.Status)
		list = append(list, r)
	}
	return list, rows.Err()
}

func (s *PostgresStore) SearchEligibleSales(ctx context.Context, keyword string) ([]EligibleSale, error) {
	keyword = escapeLike(strings.TrimSpace(keyword))
	rows, err := s.pool.Query(ctx, `
		SELECT
			p.id_penjualan,
			p.nomor_transaksi,
			p.tanggal_penjualan,
			u.nama_pengguna,
			p.metode_pembayaran,
			p.total_penjualan
		FROM penjualan p
		JOIN pengguna u ON u.id_pengguna = p.id_pengguna
		WHERE p.status = 'SELESAI'
		  AND (p.tanggal_penjualan AT TIME ZONE 'Asia/Jakarta')::date >= ((NOW() AT TIME ZONE 'Asia/Jakarta')::date - 3)
		  AND ($1 = '' OR p.nomor_transaksi ILIKE '%' || $1 || '%' ESCAPE '\' OR u.nama_pengguna ILIKE '%' || $1 || '%' ESCAPE '\')
		ORDER BY p.tanggal_penjualan DESC, p.id_penjualan DESC
		LIMIT 50
	`, keyword)
	if err != nil {
		return nil, fmt.Errorf("search eligible sales: %w", err)
	}
	defer rows.Close()

	var sales []EligibleSale
	for rows.Next() {
		var item EligibleSale
		var ts time.Time
		if err := rows.Scan(
			&item.IDPenjualan, &item.NomorTransaksi, &ts,
			&item.NamaKasir, &item.MetodePembayaran, &item.TotalPenjualan,
		); err != nil {
			return nil, fmt.Errorf("scan eligible sale: %w", err)
		}
		item.TanggalLabel = ts.In(wibLocation).Format("02-01-2006 15:04")
		sales = append(sales, item)
	}
	return sales, rows.Err()
}

func (s *PostgresStore) LoadSaleForReturn(ctx context.Context, saleID int) (SaleForReturn, error) {
	var sale SaleForReturn
	var ts time.Time
	var status string
	err := s.pool.QueryRow(ctx, `
		SELECT
			p.id_penjualan,
			p.nomor_transaksi,
			p.tanggal_penjualan,
			u.nama_pengguna,
			p.metode_pembayaran,
			p.total_penjualan,
			p.status
		FROM penjualan p
		JOIN pengguna u ON u.id_pengguna = p.id_pengguna
		WHERE p.id_penjualan = $1
	`, saleID).Scan(
		&sale.IDPenjualan, &sale.NomorTransaksi, &ts,
		&sale.NamaKasir, &sale.MetodePembayaran, &sale.TotalPenjualan, &status,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SaleForReturn{}, ErrSaleNotFound
	}
	if err != nil {
		return SaleForReturn{}, fmt.Errorf("load sale for return: %w", err)
	}
	if status != "SELESAI" {
		return SaleForReturn{}, ErrSaleCanceled
	}
	if !withinReturnWindow(ts, s.now()) {
		return SaleForReturn{}, ErrReturnWindowClosed
	}
	sale.TanggalLabel = ts.In(wibLocation).Format("02-01-2006 15:04")

	rows, err := s.pool.Query(ctx, `
		SELECT
			dp.id_detail,
			ip.id_item,
			dp.id_batch,
			o.kode_obat,
			o.nama_obat,
			st.nama_satuan,
			sd.nama_satuan,
			b.nomor_batch,
			TO_CHAR(b.tanggal_kedaluwarsa, 'DD-MM-YYYY'),
			dp.jumlah_dasar,
			COALESCE((
				SELECT SUM(dr.jumlah_dasar)::INT
				FROM detail_retur dr
				JOIN retur_penjualan rp ON rp.id_retur = dr.id_retur
				WHERE dr.id_detail = dp.id_detail
				  AND rp.status IN ('MENUNGGU_PERSETUJUAN', 'DISETUJUI')
			), 0) AS reserved_qty,
			ip.subtotal,
			ip.jumlah_dasar
		FROM detail_penjualan dp
		JOIN item_penjualan ip ON ip.id_item = dp.id_item
		JOIN obat_satuan os ON os.id_obat_satuan = ip.id_obat_satuan
		JOIN obat o ON o.id_obat = os.id_obat
		JOIN satuan st ON st.id_satuan = os.id_satuan
		JOIN satuan sd ON sd.id_satuan = o.satuan_dasar_id
		JOIN batch b ON b.id_batch = dp.id_batch
		WHERE ip.id_penjualan = $1
		ORDER BY ip.id_item ASC, dp.urutan_fefo ASC
	`, saleID)
	if err != nil {
		return SaleForReturn{}, fmt.Errorf("load returnable lines: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var l ReturnableDetail
		if err := rows.Scan(
			&l.IDDetail, &l.IDItem, &l.IDBatch, &l.KodeObat, &l.NamaObat,
			&l.NamaSatuan, &l.SatuanDasar, &l.NomorBatch, &l.ExpiryDate,
			&l.JumlahTerjual, &l.JumlahTerkunci, &l.ItemSubtotal, &l.ItemJumlahDasar,
		); err != nil {
			return SaleForReturn{}, fmt.Errorf("scan returnable line: %w", err)
		}
		l.SisaRetur = l.JumlahTerjual - l.JumlahTerkunci
		if l.SisaRetur < 0 {
			l.SisaRetur = 0
		}
		sale.Lines = append(sale.Lines, l)
	}
	return sale, rows.Err()
}

func (s *PostgresStore) CreateReturn(ctx context.Context, user auth.User, saleID int, lines []CreateLineInput) (int, error) {
	if len(lines) == 0 {
		return 0, ErrNoReturnLines
	}

	seen := make(map[int]struct{}, len(lines))
	preparedInput := make([]CreateLineInput, 0, len(lines))
	for _, l := range lines {
		if l.IDDetail <= 0 || l.JumlahDasar <= 0 || int64(l.JumlahDasar) > maxPostgresInt {
			return 0, ErrInvalidLine
		}
		if _, dup := seen[l.IDDetail]; dup {
			return 0, ErrInvalidLine
		}
		seen[l.IDDetail] = struct{}{}

		reason := strings.TrimSpace(l.AlasanRetur)
		if reason == "" || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 1000 || strings.ContainsRune(reason, 0) {
			return 0, ErrReasonRequired
		}
		kondisi, statusStok, err := normalizeConditionAndStock(l.KondisiObat, l.StatusStok)
		if err != nil {
			return 0, err
		}
		preparedInput = append(preparedInput, CreateLineInput{
			IDDetail:    l.IDDetail,
			JumlahDasar: l.JumlahDasar,
			AlasanRetur: reason,
			KondisiObat: kondisi,
			StatusStok:  statusStok,
		})
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin create return tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// Serialize return creation against concurrent returns and voids on the same sale.
	var saleTime time.Time
	var saleStatus string
	err = tx.QueryRow(ctx, `
		SELECT tanggal_penjualan, status
		FROM penjualan
		WHERE id_penjualan = $1
		FOR UPDATE
	`, saleID).Scan(&saleTime, &saleStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrSaleNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("lock penjualan for return: %w", err)
	}
	if saleStatus != "SELESAI" {
		return 0, ErrSaleCanceled
	}
	if !withinReturnWindow(saleTime, s.now()) {
		return 0, ErrReturnWindowClosed
	}

	type soldLineInfo struct {
		idItem       int
		soldQty      int
		reservedQty  int
		itemSubtotal int
		itemBaseQty  int
		itemRefunded int
		itemReserved int
	}
	lineRows, err := tx.Query(ctx, `
		SELECT
			dp.id_detail,
			dp.id_item,
			dp.jumlah_dasar,
			COALESCE((
				SELECT SUM(dr.jumlah_dasar)::INT
				FROM detail_retur dr
				JOIN retur_penjualan rp ON rp.id_retur = dr.id_retur
				WHERE dr.id_detail = dp.id_detail
				  AND rp.status IN ('MENUNGGU_PERSETUJUAN', 'DISETUJUI')
			), 0),
			ip.subtotal,
			ip.jumlah_dasar,
			COALESCE((
				SELECT SUM(dr.subtotal_pengembalian)::INT
				FROM detail_retur dr
				JOIN detail_penjualan dp2 ON dp2.id_detail = dr.id_detail
				JOIN retur_penjualan rp ON rp.id_retur = dr.id_retur
				WHERE dp2.id_item = ip.id_item
				  AND rp.status IN ('MENUNGGU_PERSETUJUAN', 'DISETUJUI')
			), 0),
			COALESCE((
				SELECT SUM(dr.jumlah_dasar)::INT
				FROM detail_retur dr
				JOIN detail_penjualan dp2 ON dp2.id_detail = dr.id_detail
				JOIN retur_penjualan rp ON rp.id_retur = dr.id_retur
				WHERE dp2.id_item = ip.id_item
				  AND rp.status IN ('MENUNGGU_PERSETUJUAN', 'DISETUJUI')
			), 0)
		FROM detail_penjualan dp
		JOIN item_penjualan ip ON ip.id_item = dp.id_item
		WHERE ip.id_penjualan = $1
	`, saleID)
	if err != nil {
		return 0, fmt.Errorf("load locked sale details: %w", err)
	}
	soldMap := make(map[int]soldLineInfo)
	for lineRows.Next() {
		var idDetail int
		var info soldLineInfo
		if err := lineRows.Scan(&idDetail, &info.idItem, &info.soldQty, &info.reservedQty, &info.itemSubtotal, &info.itemBaseQty, &info.itemRefunded, &info.itemReserved); err != nil {
			lineRows.Close()
			return 0, fmt.Errorf("scan locked sale detail: %w", err)
		}
		soldMap[idDetail] = info
	}
	lineRows.Close()
	if err := lineRows.Err(); err != nil {
		return 0, err
	}

	type readyLine struct {
		CreateLineInput
		subtotal int
	}
	ready := make([]readyLine, 0, len(preparedInput))
	itemAddedQty := make(map[int]int)
	itemAddedRefund := make(map[int]int)
	var totalRefund int64
	for _, in := range preparedInput {
		info, ok := soldMap[in.IDDetail]
		if !ok {
			return 0, ErrInvalidLine
		}
		if in.JumlahDasar > info.soldQty-info.reservedQty {
			return 0, ErrExceedsReturnable
		}
		remRefund := info.itemSubtotal - info.itemRefunded - itemAddedRefund[info.idItem]
		if remRefund < 0 {
			remRefund = 0
		}
		remItemQty := info.itemBaseQty - info.itemReserved - itemAddedQty[info.idItem]
		var sub int
		if in.JumlahDasar == remItemQty {
			sub = remRefund
		} else {
			sub, err = computeProportionalRefund(in.JumlahDasar, info.itemSubtotal, info.itemBaseQty)
			if err != nil {
				return 0, err
			}
			if sub > remRefund {
				sub = remRefund
			}
		}
		itemAddedQty[info.idItem] += in.JumlahDasar
		itemAddedRefund[info.idItem] += sub
		totalRefund += int64(sub)
		if totalRefund > maxPostgresInt {
			return 0, ErrInvalidLine
		}
		ready = append(ready, readyLine{CreateLineInput: in, subtotal: sub})
	}

	var returID int
	if err := tx.QueryRow(ctx, `SELECT nextval('retur_penjualan_id_retur_seq')`).Scan(&returID); err != nil {
		return 0, fmt.Errorf("next retur id: %w", err)
	}
	nomorRetur := fmt.Sprintf("RTR-%s-%05d", s.now().In(wibLocation).Format("20060102"), returID)

	_, err = tx.Exec(ctx, `
		INSERT INTO retur_penjualan (
			id_retur, nomor_retur, id_penjualan, id_pengguna,
			tanggal_retur, total_pengembalian, status
		) VALUES ($1, $2, $3, $4, NOW(), $5, 'MENUNGGU_PERSETUJUAN')
	`, returID, nomorRetur, saleID, user.ID, int(totalRefund))
	if err != nil {
		return 0, fmt.Errorf("insert retur_penjualan: %w", err)
	}

	for _, r := range ready {
		_, err = tx.Exec(ctx, `
			INSERT INTO detail_retur (
				id_retur, id_detail, jumlah_dasar, alasan_retur,
				kondisi_obat, status_stok, subtotal_pengembalian
			) VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, returID, r.IDDetail, r.JumlahDasar, r.AlasanRetur, r.KondisiObat, r.StatusStok, r.subtotal)
		if err != nil {
			return 0, fmt.Errorf("insert detail_retur: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit return: %w", err)
	}
	return returID, nil
}

func (s *PostgresStore) GetReturn(ctx context.Context, id int) (ReturnDetail, error) {
	var d ReturnDetail
	var tsRetur, tsJual time.Time
	var waktuSelesai *time.Time
	var namaPenyetuju, catatan *string

	err := s.pool.QueryRow(ctx, `
		SELECT
			rp.id_retur,
			rp.nomor_retur,
			rp.id_penjualan,
			p.nomor_transaksi,
			rp.tanggal_retur,
			p.tanggal_penjualan,
			up.nama_pengguna,
			ua.nama_pengguna,
			rp.total_pengembalian,
			rp.status,
			rp.catatan_penyetuju,
			rp.waktu_selesai
		FROM retur_penjualan rp
		JOIN penjualan p ON p.id_penjualan = rp.id_penjualan
		JOIN pengguna up ON up.id_pengguna = rp.id_pengguna
		LEFT JOIN pengguna ua ON ua.id_pengguna = rp.id_pengguna_penyetuju
		WHERE rp.id_retur = $1
	`, id).Scan(
		&d.IDRetur, &d.NomorRetur, &d.IDPenjualan, &d.NomorTransaksi,
		&tsRetur, &tsJual, &d.NamaPengaju, &namaPenyetuju,
		&d.TotalPengembalian, &d.Status, &catatan, &waktuSelesai,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReturnDetail{}, ErrReturnNotFound
	}
	if err != nil {
		return ReturnDetail{}, fmt.Errorf("get return header: %w", err)
	}

	d.TanggalReturLabel = tsRetur.In(wibLocation).Format("02-01-2006 15:04")
	d.TanggalJualLabel = tsJual.In(wibLocation).Format("02-01-2006 15:04")
	d.StatusLabel, d.BadgeClass = returnStatusMeta(d.Status)
	if namaPenyetuju != nil {
		d.NamaPenyetuju = *namaPenyetuju
	}
	if catatan != nil {
		d.CatatanPenyetuju = *catatan
	}
	if waktuSelesai != nil {
		d.WaktuSelesaiLabel = waktuSelesai.In(wibLocation).Format("02-01-2006 15:04")
	}

	rows, err := s.pool.Query(ctx, `
		SELECT
			dr.id_detail_retur,
			dr.id_detail,
			dp.id_batch,
			o.kode_obat,
			o.nama_obat,
			sd.nama_satuan,
			b.nomor_batch,
			TO_CHAR(b.tanggal_kedaluwarsa, 'DD-MM-YYYY'),
			dr.jumlah_dasar,
			dr.alasan_retur,
			dr.kondisi_obat,
			dr.status_stok,
			dr.subtotal_pengembalian
		FROM detail_retur dr
		JOIN detail_penjualan dp ON dp.id_detail = dr.id_detail
		JOIN item_penjualan ip ON ip.id_item = dp.id_item
		JOIN obat_satuan os ON os.id_obat_satuan = ip.id_obat_satuan
		JOIN obat o ON o.id_obat = os.id_obat
		JOIN satuan sd ON sd.id_satuan = o.satuan_dasar_id
		JOIN batch b ON b.id_batch = dp.id_batch
		WHERE dr.id_retur = $1
		ORDER BY dr.id_detail_retur ASC
	`, id)
	if err != nil {
		return ReturnDetail{}, fmt.Errorf("get return lines: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var l ReturnDetailLine
		if err := rows.Scan(
			&l.IDDetailRetur, &l.IDDetail, &l.IDBatch, &l.KodeObat, &l.NamaObat,
			&l.SatuanDasar, &l.NomorBatch, &l.ExpiryDate, &l.JumlahDasar,
			&l.AlasanRetur, &l.KondisiObat, &l.StatusStok, &l.SubtotalPengembalian,
		); err != nil {
			return ReturnDetail{}, fmt.Errorf("scan return line: %w", err)
		}
		l.KondisiLabel = kondisiLabel(l.KondisiObat)
		l.StatusStokLabel = statusStokLabel(l.StatusStok)
		d.Lines = append(d.Lines, l)
	}
	return d, rows.Err()
}

func (s *PostgresStore) ApproveReturn(ctx context.Context, id int, owner auth.User, note string) error {
	note = strings.TrimSpace(note)
	if !utf8.ValidString(note) || utf8.RuneCountInString(note) > 1000 || strings.ContainsRune(note, 0) {
		return ErrInvalidLine
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin approve return tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var saleID int
	err = tx.QueryRow(ctx, `SELECT id_penjualan FROM retur_penjualan WHERE id_retur = $1`, id).Scan(&saleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrReturnNotFound
	}
	if err != nil {
		return fmt.Errorf("lookup return sale: %w", err)
	}

	// Lock parent penjualan first to match void/create lock order.
	var saleStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM penjualan WHERE id_penjualan = $1 FOR UPDATE`, saleID).Scan(&saleStatus)
	if err != nil {
		return fmt.Errorf("lock penjualan for approve: %w", err)
	}
	if saleStatus != "SELESAI" {
		return ErrSaleCanceled
	}

	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM retur_penjualan WHERE id_retur = $1 FOR UPDATE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrReturnNotFound
	}
	if err != nil {
		return fmt.Errorf("lock retur_penjualan: %w", err)
	}
	if status != "MENUNGGU_PERSETUJUAN" {
		return ErrAlreadyProcessed
	}

	// Revalidate total reserved quantities (including this return once) against sold base units.
	lineRows, err := tx.Query(ctx, `
		SELECT
			dr.id_detail,
			dp.id_batch,
			dr.jumlah_dasar,
			dr.status_stok,
			dp.jumlah_dasar AS sold_qty,
			(
				SELECT COALESCE(SUM(dr2.jumlah_dasar), 0)::INT
				FROM detail_retur dr2
				JOIN retur_penjualan rp2 ON rp2.id_retur = dr2.id_retur
				WHERE dr2.id_detail = dr.id_detail
				  AND rp2.status IN ('MENUNGGU_PERSETUJUAN', 'DISETUJUI')
			) AS total_reserved
		FROM detail_retur dr
		JOIN detail_penjualan dp ON dp.id_detail = dr.id_detail
		WHERE dr.id_retur = $1
		ORDER BY dr.id_detail_retur ASC
	`, id)
	if err != nil {
		return fmt.Errorf("load approve return lines: %w", err)
	}
	batchAdditions := make(map[int]int)
	for lineRows.Next() {
		var idDetail, idBatch, qty, soldQty, totalReserved int
		var statusStok string
		if err := lineRows.Scan(&idDetail, &idBatch, &qty, &statusStok, &soldQty, &totalReserved); err != nil {
			lineRows.Close()
			return fmt.Errorf("scan approve return line: %w", err)
		}
		if totalReserved > soldQty {
			lineRows.Close()
			return ErrExceedsReturnable
		}
		if statusStok == "MASUK_STOK" {
			batchAdditions[idBatch] += qty
		}
	}
	lineRows.Close()
	if err := lineRows.Err(); err != nil {
		return err
	}

	batchIDs := make([]int, 0, len(batchAdditions))
	for batchID := range batchAdditions {
		batchIDs = append(batchIDs, batchID)
	}
	sort.Ints(batchIDs)

	for _, batchID := range batchIDs {
		qty := batchAdditions[batchID]
		if _, err := tx.Exec(ctx, `SELECT id_batch FROM batch WHERE id_batch = $1 FOR UPDATE`, batchID); err != nil {
			return fmt.Errorf("lock batch %d: %w", batchID, err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE batch
			SET stok_tersisa = stok_tersisa + $1,
			    status_batch = CASE
			        WHEN tanggal_kedaluwarsa < (NOW() AT TIME ZONE 'Asia/Jakarta')::date THEN 'KEDALUWARSA'
			        WHEN tanggal_kedaluwarsa <= (NOW() AT TIME ZONE 'Asia/Jakarta')::date + 30 THEN 'HAMPIR_ED'
			        ELSE 'AKTIF'
			    END
			WHERE id_batch = $2
		`, qty, batchID); err != nil {
			return fmt.Errorf("restore batch %d on return: %w", batchID, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO mutasi_stok (
				id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna
			) VALUES ($1, 'RETUR_MASUK', $2, 'retur_penjualan', $3, $4)
		`, batchID, qty, id, owner.ID); err != nil {
			return fmt.Errorf("insert retur_masuk ledger: %w", err)
		}
	}

	var noteArg any
	if note != "" {
		noteArg = note
	}
	_, err = tx.Exec(ctx, `
		UPDATE retur_penjualan
		SET status = 'DISETUJUI',
		    id_pengguna_penyetuju = $1,
		    catatan_penyetuju = $2,
		    waktu_selesai = NOW()
		WHERE id_retur = $3
	`, owner.ID, noteArg, id)
	if err != nil {
		return fmt.Errorf("update retur approved: %w", err)
	}

	return tx.Commit(ctx)
}

func (s *PostgresStore) RejectReturn(ctx context.Context, id int, owner auth.User, note string) error {
	note = strings.TrimSpace(note)
	if note == "" || !utf8.ValidString(note) || utf8.RuneCountInString(note) > 1000 || strings.ContainsRune(note, 0) {
		return ErrNoteRequired
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reject return tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var saleID int
	err = tx.QueryRow(ctx, `SELECT id_penjualan FROM retur_penjualan WHERE id_retur = $1`, id).Scan(&saleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrReturnNotFound
	}
	if err != nil {
		return fmt.Errorf("lookup return sale for reject: %w", err)
	}

	var saleStatus string
	if err := tx.QueryRow(ctx, `SELECT status FROM penjualan WHERE id_penjualan = $1 FOR UPDATE`, saleID).Scan(&saleStatus); err != nil {
		return fmt.Errorf("lock penjualan for reject: %w", err)
	}
	if saleStatus != "SELESAI" {
		return ErrSaleCanceled
	}

	var status string
	err = tx.QueryRow(ctx, `SELECT status FROM retur_penjualan WHERE id_retur = $1 FOR UPDATE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrReturnNotFound
	}
	if err != nil {
		return fmt.Errorf("lock retur for reject: %w", err)
	}
	if status != "MENUNGGU_PERSETUJUAN" {
		return ErrAlreadyProcessed
	}

	_, err = tx.Exec(ctx, `
		UPDATE retur_penjualan
		SET status = 'DITOLAK',
		    id_pengguna_penyetuju = $1,
		    catatan_penyetuju = $2,
		    waktu_selesai = NOW()
		WHERE id_retur = $3
	`, owner.ID, note, id)
	if err != nil {
		return fmt.Errorf("update retur rejected: %w", err)
	}

	return tx.Commit(ctx)
}
