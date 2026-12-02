package laporan

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestClassifyExpiryBoundaries(t *testing.T) {
	tests := []struct {
		name       string
		days       int
		stok       int
		wantStatus string
		wantZona   string
	}{
		{"zero stock overrides expiry", 90, 0, "HABIS", ZoneHabis},
		{"expired yesterday", -1, 10, "KEDALUWARSA", ZoneMerah},
		{"expires today", 0, 5, "HAMPIR_ED", ZoneMerah},
		{"exactly 30 days blocked", 30, 12, "HAMPIR_ED", ZoneMerah},
		{"31 days enters kuning", 31, 12, "AKTIF", ZoneKuning},
		{"60 days stays kuning", 60, 12, "AKTIF", ZoneKuning},
		{"61 days enters hijau", 61, 12, "AKTIF", ZoneHijau},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyExpiry(tc.days, tc.stok)
			if got.StatusEfektif != tc.wantStatus || got.ZonaED != tc.wantZona {
				t.Fatalf("ClassifyExpiry(%d, %d) = (%s, %s), want (%s, %s)",
					tc.days, tc.stok, got.StatusEfektif, got.ZonaED, tc.wantStatus, tc.wantZona)
			}
		})
	}
}

func TestSafeCSVCellNeutralizesFormulas(t *testing.T) {
	if got := safeCSVCell("=CMD()"); got != "'=CMD()" {
		t.Errorf("got %q, want '=CMD()", got)
	}
	if got := safeCSVCell(" +1+1"); got != "' +1+1" {
		t.Errorf("got %q, want ' +1+1", got)
	}
	if got := safeCSVCell("\t123"); got != "'\t123" {
		t.Errorf("got %q, want leading tab neutralized", got)
	}
	if got := safeCSVCell("\n=1+1"); got != "'\n=1+1" {
		t.Errorf("got %q, want leading newline neutralized", got)
	}
	if got := safeCSVCell("Paracetamol 500 mg"); got != "Paracetamol 500 mg" {
		t.Errorf("got %q, want unchanged", got)
	}
}

func TestParseDateRange(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)

	reqDefault := httptest.NewRequest("GET", "/laporan/laba-kotor", nil)
	mulai, akhir, q, errMsg := parseDateRange(reqDefault, now)
	if errMsg != "" || mulai != "2026-11-01" || akhir != "2026-11-27" || q != "" {
		t.Fatalf("default range = (%s, %s, %s, %q)", mulai, akhir, q, errMsg)
	}

	reqInverted := httptest.NewRequest("GET", "/laporan/laba-kotor?mulai=2026-11-20&akhir=2026-11-10", nil)
	_, _, _, errMsg = parseDateRange(reqInverted, now)
	if errMsg == "" {
		t.Fatal("expected validation error when mulai > akhir")
	}

	reqBad := httptest.NewRequest("GET", "/laporan/laba-kotor?mulai=2026-13-45", nil)
	_, _, _, errMsg = parseDateRange(reqBad, now)
	if errMsg == "" {
		t.Fatal("expected validation error for invalid date format")
	}
}

func TestParseStockFilter(t *testing.T) {
	reqValid := httptest.NewRequest("GET", "/laporan/stok?q=PCM&zona=MERAH&status=HAMPIR_ED&rak=RAK-A1", nil)
	filter, errMsg := parseStockFilter(reqValid)
	if errMsg != "" || filter.Keyword != "PCM" || filter.Zona != "MERAH" || filter.Status != "HAMPIR_ED" || filter.Rak != "RAK-A1" {
		t.Fatalf("unexpected valid filter: %+v, err=%q", filter, errMsg)
	}

	reqPerhatian := httptest.NewRequest("GET", "/laporan/stok?zona=PERHATIAN", nil)
	filter, errMsg = parseStockFilter(reqPerhatian)
	if errMsg != "" || filter.Zona != ZonePerhatian {
		t.Fatalf("expected PERHATIAN filter to pass, got %+v err=%q", filter, errMsg)
	}

	reqInvalidZone := httptest.NewRequest("GET", "/laporan/stok?zona=UNGU", nil)
	_, errMsg = parseStockFilter(reqInvalidZone)
	if errMsg == "" {
		t.Fatal("expected error for unsupported zone")
	}

	summary := ZoneSummary{Merah: 2, Kuning: 3, Hijau: 5, Habis: 1}
	if summary.Perhatian() != 5 {
		t.Fatalf("ZoneSummary.Perhatian() = %d, want 5", summary.Perhatian())
	}
}

func TestExpiringBatchesRedirectsToStokFilter(t *testing.T) {
	h := &Handler{}
	cases := []struct {
		target string
		want   string
	}{
		{"/laporan/hampir-ed", "/laporan/stok?zona=PERHATIAN"},
		{"/laporan/hampir-ed?zona=MERAH", "/laporan/stok?zona=MERAH"},
		{"/laporan/hampir-ed?zona=KUNING", "/laporan/stok?zona=KUNING"},
		{"/laporan/hampir-ed?zona=SEMUA", "/laporan/stok"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", tc.target, nil)
		h.ExpiringBatches(rec, req)
		if rec.Code != 302 || rec.Header().Get("Location") != tc.want {
			t.Fatalf("GET %s = %d Location %q, want 302 %q", tc.target, rec.Code, rec.Header().Get("Location"), tc.want)
		}
	}
}

func TestEscapeLike(t *testing.T) {
	if got := escapeLike(`50%_a\b`); got != `50\%\_a\\b` {
		t.Fatalf("escapeLike = %q, want %q", got, `50\%\_a\\b`)
	}
}
