package auth

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var wibZone = time.FixedZone("WIB", 7*60*60)

const maxShiftAmount = int64(math.MaxInt32)

var (
	ErrActiveShiftExists = errors.New("pengguna masih memiliki shift kasir aktif")
	ErrOwnerDutyRequired = errors.New("pemilik harus mengonfirmasi bertugas sebagai kasir")
	ErrShiftNotFound     = errors.New("shift kasir tidak ditemukan")
	ErrShiftClosed       = errors.New("shift kasir sudah ditutup")
	ErrShiftOwnership    = errors.New("hanya kasir yang membuka shift yang dapat menutupnya")
	ErrInvalidCashAmount = errors.New("nominal kas tidak valid")
)

type ShiftSummary struct {
	IDShift        int
	IDPengguna     int
	NamaPengguna   string
	SaldoAwal      int
	KasFisikAkhir  *int
	HasKasAkhir    bool
	KasAkhirVal    int
	StatusShift    string
	StatusLabel    string
	BadgeClass     string
	WaktuBukaLabel string
	WaktuTutupLbl  string
	JumlahTrx      int
	TotalTunai     int
	TotalNonTunai  int
	KasDiharapkan  int
	SelisihKas     *int
	SelisihKasVal  int
}

type ShiftService struct {
	pool *pgxpool.Pool
}

func NewShiftService(pool *pgxpool.Pool) *ShiftService {
	return &ShiftService{pool: pool}
}

func shiftStatusMeta(status string) (string, string) {
	switch status {
	case "AKTIF":
		return "Aktif", "sw-badge-sage"
	case "TERKUNCI":
		return "Terkunci", "sw-badge-amber"
	case "TUTUP":
		return "Tutup", "sw-badge-neutral"
	default:
		return status, "sw-badge-neutral"
	}
}

func ValidateOpenShift(user User, saldoAwal int, actingAsCashier bool) error {
	if user.Role != RoleKasir && user.Role != RolePemilik {
		return ErrShiftOwnership
	}
	if user.Role == RolePemilik && !actingAsCashier {
		return ErrOwnerDutyRequired
	}
	if saldoAwal < 0 || int64(saldoAwal) > maxShiftAmount {
		return ErrInvalidCashAmount
	}
	return nil
}

func (s *ShiftService) GetActiveShift(ctx context.Context, userID int) (*ShiftSummary, error) {
	var sh ShiftSummary
	var waktuBuka time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT
			sk.id_shift,
			sk.id_pengguna,
			u.nama_pengguna,
			sk.saldo_awal,
			sk.status_shift,
			sk.waktu_buka,
			COALESCE((
				SELECT COUNT(*)::INT FROM penjualan p
				WHERE p.id_shift = sk.id_shift AND p.status = 'SELESAI'
			), 0),
			COALESCE((
				SELECT SUM(p.total_penjualan)::INT FROM penjualan p
				WHERE p.id_shift = sk.id_shift AND p.status = 'SELESAI' AND p.metode_pembayaran = 'TUNAI'
			), 0),
			COALESCE((
				SELECT SUM(p.total_penjualan)::INT FROM penjualan p
				WHERE p.id_shift = sk.id_shift AND p.status = 'SELESAI' AND p.metode_pembayaran <> 'TUNAI'
			), 0)
		FROM shift_kasir sk
		JOIN pengguna u ON u.id_pengguna = sk.id_pengguna
		WHERE sk.id_pengguna = $1 AND sk.status_shift = 'AKTIF'
		ORDER BY sk.waktu_buka DESC
		LIMIT 1
	`, userID).Scan(
		&sh.IDShift, &sh.IDPengguna, &sh.NamaPengguna, &sh.SaldoAwal,
		&sh.StatusShift, &waktuBuka, &sh.JumlahTrx, &sh.TotalTunai, &sh.TotalNonTunai,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get active shift: %w", err)
	}
	sh.WaktuBukaLabel = waktuBuka.In(wibZone).Format("02-01-2006 15:04")
	sh.StatusLabel, sh.BadgeClass = shiftStatusMeta(sh.StatusShift)
	sh.KasDiharapkan = sh.SaldoAwal + sh.TotalTunai
	return &sh, nil
}

func (s *ShiftService) ListShifts(ctx context.Context, user User) ([]ShiftSummary, error) {
	allUsers := user.Role == RolePemilik
	rows, err := s.pool.Query(ctx, `
		SELECT
			sk.id_shift,
			sk.id_pengguna,
			u.nama_pengguna,
			sk.saldo_awal,
			sk.kas_fisik_akhir,
			sk.status_shift,
			sk.waktu_buka,
			sk.waktu_tutup,
			COALESCE((
				SELECT COUNT(*)::INT FROM penjualan p
				WHERE p.id_shift = sk.id_shift AND p.status = 'SELESAI'
			), 0),
			COALESCE((
				SELECT SUM(p.total_penjualan)::INT FROM penjualan p
				WHERE p.id_shift = sk.id_shift AND p.status = 'SELESAI' AND p.metode_pembayaran = 'TUNAI'
			), 0),
			COALESCE((
				SELECT SUM(p.total_penjualan)::INT FROM penjualan p
				WHERE p.id_shift = sk.id_shift AND p.status = 'SELESAI' AND p.metode_pembayaran <> 'TUNAI'
			), 0)
		FROM shift_kasir sk
		JOIN pengguna u ON u.id_pengguna = sk.id_pengguna
		WHERE ($1 OR sk.id_pengguna = $2)
		ORDER BY sk.waktu_buka DESC, sk.id_shift DESC
		LIMIT 50
	`, allUsers, user.ID)
	if err != nil {
		return nil, fmt.Errorf("list shifts: %w", err)
	}
	defer rows.Close()

	var list []ShiftSummary
	for rows.Next() {
		var sh ShiftSummary
		var waktuBuka time.Time
		var waktuTutup *time.Time
		if err := rows.Scan(
			&sh.IDShift, &sh.IDPengguna, &sh.NamaPengguna, &sh.SaldoAwal, &sh.KasFisikAkhir,
			&sh.StatusShift, &waktuBuka, &waktuTutup, &sh.JumlahTrx, &sh.TotalTunai, &sh.TotalNonTunai,
		); err != nil {
			return nil, fmt.Errorf("scan shift: %w", err)
		}
		sh.WaktuBukaLabel = waktuBuka.In(wibZone).Format("02-01-2006 15:04")
		if waktuTutup != nil {
			sh.WaktuTutupLbl = waktuTutup.In(wibZone).Format("02-01-2006 15:04")
		}
		sh.StatusLabel, sh.BadgeClass = shiftStatusMeta(sh.StatusShift)
		sh.KasDiharapkan = sh.SaldoAwal + sh.TotalTunai
		if sh.KasFisikAkhir != nil {
			sh.HasKasAkhir = true
			sh.KasAkhirVal = *sh.KasFisikAkhir
			diff := sh.KasAkhirVal - sh.KasDiharapkan
			sh.SelisihKas = &diff
			sh.SelisihKasVal = diff
		}
		list = append(list, sh)
	}
	return list, rows.Err()
}

func (s *ShiftService) OpenShift(ctx context.Context, user User, saldoAwal int, actingAsCashier bool) (int, error) {
	if err := ValidateOpenShift(user, saldoAwal, actingAsCashier); err != nil {
		return 0, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin open shift: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT id_pengguna FROM pengguna WHERE id_pengguna = $1 FOR UPDATE`, user.ID); err != nil {
		return 0, fmt.Errorf("lock user for shift: %w", err)
	}

	var hasActive bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM shift_kasir WHERE id_pengguna = $1 AND status_shift = 'AKTIF')
	`, user.ID).Scan(&hasActive); err != nil {
		return 0, fmt.Errorf("check active shift: %w", err)
	}
	if hasActive {
		return 0, ErrActiveShiftExists
	}

	var shiftID int
	if err := tx.QueryRow(ctx, `
		INSERT INTO shift_kasir (id_pengguna, saldo_awal, status_shift, waktu_buka)
		VALUES ($1, $2, 'AKTIF', NOW())
		RETURNING id_shift
	`, user.ID, saldoAwal).Scan(&shiftID); err != nil {
		return 0, fmt.Errorf("insert shift_kasir: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit open shift: %w", err)
	}
	return shiftID, nil
}

func (s *ShiftService) CloseShift(ctx context.Context, shiftID int, user User, kasFisikAkhir int) error {
	if kasFisikAkhir < 0 || int64(kasFisikAkhir) > maxShiftAmount {
		return ErrInvalidCashAmount
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin close shift: %w", err)
	}
	defer tx.Rollback(ctx)

	var ownerID int
	var status string
	err = tx.QueryRow(ctx, `
		SELECT id_pengguna, status_shift
		FROM shift_kasir
		WHERE id_shift = $1
		FOR UPDATE
	`, shiftID).Scan(&ownerID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrShiftNotFound
	}
	if err != nil {
		return fmt.Errorf("lock shift for close: %w", err)
	}
	if ownerID != user.ID {
		return ErrShiftOwnership
	}
	if status != "AKTIF" {
		return ErrShiftClosed
	}

	if _, err := tx.Exec(ctx, `
		UPDATE shift_kasir
		SET kas_fisik_akhir = $1,
		    status_shift = 'TUTUP',
		    waktu_tutup = NOW()
		WHERE id_shift = $2
	`, kasFisikAkhir, shiftID); err != nil {
		return fmt.Errorf("close shift_kasir: %w", err)
	}

	return tx.Commit(ctx)
}
