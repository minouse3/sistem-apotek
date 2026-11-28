-- Demo sample dataset for Sistem Apotek Sumber Waras.
-- All demo accounts use the public demo password documented in README.MD: SumberWaras-Demo-2026!
-- Safe to run on an initialized database; skips sample transactions if already seeded.

BEGIN;

-- 1. Demo employee accounts (staf and two kasir alongside pemilik from 001_init_schema.sql)
INSERT INTO pengguna (id_role, nama_pengguna, username, password_hash)
SELECT r.id_role, v.nama, v.username, '$2a$10$KL1PbMRsYCcKB/GKIvZKiOoQyzqQb5s9KfCO87SMKoC34C4.13fqa'
FROM (
    VALUES
        ('staf',  'Budi Santoso (Staf Demo)',   'staf'),
        ('kasir', 'Siti Rahma (Kasir Demo 1)',  'kasir1'),
        ('kasir', 'Rina Putri (Kasir Demo 2)',  'kasir2')
) AS v(role_name, nama, username)
JOIN role r ON r.nama_role = v.role_name
ON CONFLICT (username) DO NOTHING;

-- 2. Demo PBF distributors
INSERT INTO pbf (nama_pbf)
VALUES
    ('PT Kimia Farma Trading & Distribution (Demo)'),
    ('PT Anugrah Argon Medica (Demo)'),
    ('PT Enseval Putera Megatrading (Demo)')
ON CONFLICT (nama_pbf) DO NOTHING;

-- 3. Demo medicines and multi-unit packaging conversions
INSERT INTO obat (kode_obat, nama_obat, kandungan, satuan_dasar_id, lokasi_rak)
SELECT v.kode, v.nama, v.kandungan, s.id_satuan, v.rak
FROM (
    VALUES
        ('PCT-500',  'Paracetamol 500 mg',       'Paracetamol 500 mg',                                    'tablet', 'RAK-A1'),
        ('AMX-500',  'Amoxicillin 500 mg',       'Amoxicillin trihydrate 500 mg',                         'kaplet', 'RAK-A2'),
        ('CTM-004',  'CTM 4 mg',                 'Chlorpheniramine maleate 4 mg',                         'tablet', 'RAK-B1'),
        ('ANT-DOEN', 'Antasida DOEN',            'Aluminium hidroksida 200 mg, Magnesium hidroksida 200 mg', 'kaplet', 'RAK-B2'),
        ('OBH-100',  'OBH Combi Batuk 100 ml',   'Succus liquiritiae, Paracetamol, Ammonium klorida',     'botol',  'RAK-C1'),
        ('BTD-015',  'Betadine Salep 15 g',      'Povidone-iodine 10%',                                   'tube',   'RAK-C2')
) AS v(kode, nama, kandungan, satuan_dasar, rak)
JOIN satuan s ON s.nama_satuan = v.satuan_dasar
ON CONFLICT (kode_obat) DO NOTHING;

INSERT INTO obat_satuan (id_obat, id_satuan, faktor_konversi, harga_jual, boleh_dijual, aktif)
SELECT o.id_obat, s.id_satuan, v.faktor, v.harga, v.boleh_dijual, TRUE
FROM (
    VALUES
        ('PCT-500',  'tablet', 1,   500,   TRUE),
        ('PCT-500',  'strip',  10,  4500,  TRUE),
        ('PCT-500',  'box',    100, 42000, TRUE),
        ('AMX-500',  'kaplet', 1,   1000,  TRUE),
        ('AMX-500',  'strip',  10,  9000,  TRUE),
        ('AMX-500',  'box',    100, 85000, FALSE),
        ('CTM-004',  'tablet', 1,   300,   TRUE),
        ('CTM-004',  'strip',  10,  2500,  TRUE),
        ('ANT-DOEN', 'kaplet', 1,   400,   TRUE),
        ('ANT-DOEN', 'strip',  4,   1500,  TRUE),
        ('OBH-100',  'botol',  1,   18500, TRUE),
        ('BTD-015',  'tube',   1,   24000, TRUE)
) AS v(kode, nama_satuan, faktor, harga, boleh_dijual)
JOIN obat o ON o.kode_obat = v.kode
JOIN satuan s ON s.nama_satuan = v.nama_satuan
ON CONFLICT (id_obat, id_satuan) DO NOTHING;

-- 4. Demo PBF invoices, batches (Merah/Kuning/Hijau), POS sales, shift, pending return, and pending opname
DO $$
DECLARE
    v_pemilik INT;
    v_staf    INT;
    v_kasir1  INT;
    v_kasir2  INT;

    v_pbf_kf  INT;
    v_pbf_aam INT;

    v_pct_id  INT;
    v_amx_id  INT;
    v_ctm_id  INT;
    v_ant_id  INT;
    v_obh_id  INT;
    v_btd_id  INT;

    v_pct_box   INT;
    v_pct_strip INT;
    v_amx_box   INT;
    v_amx_strip INT;
    v_ctm_strip INT;
    v_ant_strip INT;
    v_obh_botol INT;
    v_btd_tube  INT;

    v_pn1 INT;
    v_pn2 INT;

    v_b_pcm_a INT;
    v_b_pcm_b INT;
    v_b_amx_a INT;
    v_b_ctm_a INT;
    v_b_ant_a INT;
    v_b_ant_b INT;
    v_b_obh_a INT;
    v_b_btd_a INT;

    v_shift1 INT;
    v_sale1  INT;
    v_sale2  INT;
    v_sale3  INT;

    v_item1_pct INT;
    v_item1_obh INT;
    v_item2_amx INT;
    v_item2_ant INT;
    v_item3_ctm INT;

    v_det1_pct INT;
    v_retur1   INT;
    v_opname1  INT;
BEGIN
    IF EXISTS (SELECT 1 FROM penerimaan WHERE no_faktur = 'FKT-DEMO-001') THEN
        RETURN;
    END IF;

    SELECT id_pengguna INTO v_pemilik FROM pengguna WHERE username = 'pemilik';
    SELECT id_pengguna INTO v_staf    FROM pengguna WHERE username = 'staf';
    SELECT id_pengguna INTO v_kasir1  FROM pengguna WHERE username = 'kasir1';
    SELECT id_pengguna INTO v_kasir2  FROM pengguna WHERE username = 'kasir2';

    SELECT id_pbf INTO v_pbf_kf  FROM pbf WHERE nama_pbf = 'PT Kimia Farma Trading & Distribution (Demo)';
    SELECT id_pbf INTO v_pbf_aam FROM pbf WHERE nama_pbf = 'PT Anugrah Argon Medica (Demo)';

    SELECT id_obat INTO v_pct_id FROM obat WHERE kode_obat = 'PCT-500';
    SELECT id_obat INTO v_amx_id FROM obat WHERE kode_obat = 'AMX-500';
    SELECT id_obat INTO v_ctm_id FROM obat WHERE kode_obat = 'CTM-004';
    SELECT id_obat INTO v_ant_id FROM obat WHERE kode_obat = 'ANT-DOEN';
    SELECT id_obat INTO v_obh_id FROM obat WHERE kode_obat = 'OBH-100';
    SELECT id_obat INTO v_btd_id FROM obat WHERE kode_obat = 'BTD-015';

    SELECT os.id_obat_satuan INTO v_pct_box   FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_pct_id AND s.nama_satuan = 'box';
    SELECT os.id_obat_satuan INTO v_pct_strip FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_pct_id AND s.nama_satuan = 'strip';
    SELECT os.id_obat_satuan INTO v_amx_box   FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_amx_id AND s.nama_satuan = 'box';
    SELECT os.id_obat_satuan INTO v_amx_strip FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_amx_id AND s.nama_satuan = 'strip';
    SELECT os.id_obat_satuan INTO v_ctm_strip FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_ctm_id AND s.nama_satuan = 'strip';
    SELECT os.id_obat_satuan INTO v_ant_strip FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_ant_id AND s.nama_satuan = 'strip';
    SELECT os.id_obat_satuan INTO v_obh_botol FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_obh_id AND s.nama_satuan = 'botol';
    SELECT os.id_obat_satuan INTO v_btd_tube  FROM obat_satuan os JOIN satuan s USING (id_satuan) WHERE os.id_obat = v_btd_id AND s.nama_satuan = 'tube';

    -- Invoice 1: FKT-DEMO-001 (total = 60000 + 60000 + 15000 = 135000)
    INSERT INTO penerimaan (id_pbf, no_faktur, tanggal_faktur, tanggal_terima, id_pengguna, total_faktur, status)
    VALUES (v_pbf_kf, 'FKT-DEMO-001', CURRENT_DATE - 11, CURRENT_DATE - 10, v_staf, 135000, 'DITERIMA')
    RETURNING id_penerimaan INTO v_pn1;

    -- PCM-26A: Kuning (45 days), 200 tablet received, 30 sold -> 170 remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_pct_id, 'PCM-26A', CURRENT_DATE + 45, 300.0000, 170, 'AKTIF')
    RETURNING id_batch INTO v_b_pcm_a;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn1, v_b_pcm_a, v_pct_box, 2, 30000, 100, 200, 60000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_pcm_a, 'PENERIMAAN', 200, 'penerimaan', v_pn1, v_staf, NOW() - INTERVAL '10 days');

    -- AMX-26A: Hijau (210 days), 100 kaplet received, 10 sold -> 90 remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_amx_id, 'AMX-26A', CURRENT_DATE + 210, 600.0000, 90, 'AKTIF')
    RETURNING id_batch INTO v_b_amx_a;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn1, v_b_amx_a, v_amx_box, 1, 60000, 100, 100, 60000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_amx_a, 'PENERIMAAN', 100, 'penerimaan', v_pn1, v_staf, NOW() - INTERVAL '10 days');

    -- ANT-26A: Merah (18 days -> HAMPIR_ED, blocked from POS), 60 kaplet remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_ant_id, 'ANT-26A', CURRENT_DATE + 18, 250.0000, 60, 'HAMPIR_ED')
    RETURNING id_batch INTO v_b_ant_a;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn1, v_b_ant_a, v_ant_strip, 15, 1000, 4, 60, 15000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_ant_a, 'PENERIMAAN', 60, 'penerimaan', v_pn1, v_staf, NOW() - INTERVAL '10 days');

    -- Invoice 2: FKT-DEMO-002 (total = 96000 + 15000 + 162000 + 180000 + 21000 = 474000)
    INSERT INTO penerimaan (id_pbf, no_faktur, tanggal_faktur, tanggal_terima, id_pengguna, total_faktur, status)
    VALUES (v_pbf_aam, 'FKT-DEMO-002', CURRENT_DATE - 4, CURRENT_DATE - 3, v_staf, 474000, 'DITERIMA')
    RETURNING id_penerimaan INTO v_pn2;

    -- PCM-26B: Hijau (240 days), higher unit cost (320.0000), 300 tablet remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_pct_id, 'PCM-26B', CURRENT_DATE + 240, 320.0000, 300, 'AKTIF')
    RETURNING id_batch INTO v_b_pcm_b;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn2, v_b_pcm_b, v_pct_box, 3, 32000, 100, 300, 96000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_pcm_b, 'PENERIMAAN', 300, 'penerimaan', v_pn2, v_staf, NOW() - INTERVAL '3 days');

    -- CTM-26A: Kuning (50 days), 100 tablet received, 20 sold -> 80 remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_ctm_id, 'CTM-26A', CURRENT_DATE + 50, 150.0000, 80, 'AKTIF')
    RETURNING id_batch INTO v_b_ctm_a;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn2, v_b_ctm_a, v_ctm_strip, 10, 1500, 10, 100, 15000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_ctm_a, 'PENERIMAAN', 100, 'penerimaan', v_pn2, v_staf, NOW() - INTERVAL '3 days');

    -- OBH-26A: Hijau (300 days), 12 botol received, 1 sold -> 11 remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_obh_id, 'OBH-26A', CURRENT_DATE + 300, 13500.0000, 11, 'AKTIF')
    RETURNING id_batch INTO v_b_obh_a;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn2, v_b_obh_a, v_obh_botol, 12, 13500, 1, 12, 162000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_obh_a, 'PENERIMAAN', 12, 'penerimaan', v_pn2, v_staf, NOW() - INTERVAL '3 days');

    -- BTD-26A: Merah (25 days -> HAMPIR_ED), 10 tube remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_btd_id, 'BTD-26A', CURRENT_DATE + 25, 18000.0000, 10, 'HAMPIR_ED')
    RETURNING id_batch INTO v_b_btd_a;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn2, v_b_btd_a, v_btd_tube, 10, 18000, 1, 10, 180000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_btd_a, 'PENERIMAAN', 10, 'penerimaan', v_pn2, v_staf, NOW() - INTERVAL '3 days');

    -- ANT-26B: Hijau (190 days), 80 kaplet received, 16 sold -> 64 remaining
    INSERT INTO batch (id_obat, nomor_batch, tanggal_kedaluwarsa, harga_beli_dasar, stok_tersisa, status_batch)
    VALUES (v_ant_id, 'ANT-26B', CURRENT_DATE + 190, 262.5000, 64, 'AKTIF')
    RETURNING id_batch INTO v_b_ant_b;
    INSERT INTO detail_penerimaan (id_penerimaan, id_batch, id_obat_satuan, jumlah_faktur, harga_faktur, faktor_konversi, jumlah_dasar, subtotal)
    VALUES (v_pn2, v_b_ant_b, v_ant_strip, 20, 1050, 4, 80, 21000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_ant_b, 'PENERIMAAN', 80, 'penerimaan', v_pn2, v_staf, NOW() - INTERVAL '3 days');

    -- Sample closed shift for kasir1 (saldo_awal 200000 + tunai 32000 + 15000 = 247000)
    INSERT INTO shift_kasir (id_pengguna, saldo_awal, kas_fisik_akhir, status_shift, waktu_buka, waktu_tutup)
    VALUES (v_kasir1, 200000, 247000, 'TUTUP', NOW() - INTERVAL '1 day' - INTERVAL '6 hours', NOW() - INTERVAL '1 hour')
    RETURNING id_shift INTO v_shift1;

    -- Sale 1: TRX-DEMO-00001 (yesterday, TUNAI, Rp32.000, HPP Rp22.500)
    INSERT INTO penjualan (
        nomor_transaksi, tanggal_penjualan, id_pengguna, id_shift,
        total_penjualan, total_hpp, metode_pembayaran, jumlah_bayar, kembalian, status
    ) VALUES (
        'TRX-DEMO-00001', NOW() - INTERVAL '1 day', v_kasir1, v_shift1,
        32000, 22500, 'TUNAI', 50000, 18000, 'SELESAI'
    ) RETURNING id_penjualan INTO v_sale1;

    INSERT INTO item_penjualan (id_penjualan, id_obat_satuan, jumlah, faktor_konversi, jumlah_dasar, harga_jual_saat_jual, subtotal)
    VALUES (v_sale1, v_pct_strip, 3, 10, 30, 4500, 13500)
    RETURNING id_item INTO v_item1_pct;
    INSERT INTO detail_penjualan (id_item, id_batch, urutan_fefo, jumlah_dasar, harga_beli_saat_jual, hpp)
    VALUES (v_item1_pct, v_b_pcm_a, 1, 30, 300.0000, 9000)
    RETURNING id_detail INTO v_det1_pct;
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_pcm_a, 'PENJUALAN', -30, 'penjualan', v_sale1, v_kasir1, NOW() - INTERVAL '1 day');

    INSERT INTO item_penjualan (id_penjualan, id_obat_satuan, jumlah, faktor_konversi, jumlah_dasar, harga_jual_saat_jual, subtotal)
    VALUES (v_sale1, v_obh_botol, 1, 1, 1, 18500, 18500)
    RETURNING id_item INTO v_item1_obh;
    INSERT INTO detail_penjualan (id_item, id_batch, urutan_fefo, jumlah_dasar, harga_beli_saat_jual, hpp)
    VALUES (v_item1_obh, v_b_obh_a, 1, 1, 13500.0000, 13500);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_obh_a, 'PENJUALAN', -1, 'penjualan', v_sale1, v_kasir1, NOW() - INTERVAL '1 day');

    -- Sale 2: TRX-DEMO-00002 (today, TUNAI, Rp15.000, HPP Rp10.200)
    INSERT INTO penjualan (
        nomor_transaksi, tanggal_penjualan, id_pengguna, id_shift,
        total_penjualan, total_hpp, metode_pembayaran, jumlah_bayar, kembalian, status
    ) VALUES (
        'TRX-DEMO-00002', NOW() - INTERVAL '2 hours', v_kasir1, v_shift1,
        15000, 10200, 'TUNAI', 20000, 5000, 'SELESAI'
    ) RETURNING id_penjualan INTO v_sale2;

    INSERT INTO item_penjualan (id_penjualan, id_obat_satuan, jumlah, faktor_konversi, jumlah_dasar, harga_jual_saat_jual, subtotal)
    VALUES (v_sale2, v_amx_strip, 1, 10, 10, 9000, 9000)
    RETURNING id_item INTO v_item2_amx;
    INSERT INTO detail_penjualan (id_item, id_batch, urutan_fefo, jumlah_dasar, harga_beli_saat_jual, hpp)
    VALUES (v_item2_amx, v_b_amx_a, 1, 10, 600.0000, 6000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_amx_a, 'PENJUALAN', -10, 'penjualan', v_sale2, v_kasir1, NOW() - INTERVAL '2 hours');

    INSERT INTO item_penjualan (id_penjualan, id_obat_satuan, jumlah, faktor_konversi, jumlah_dasar, harga_jual_saat_jual, subtotal)
    VALUES (v_sale2, v_ant_strip, 4, 4, 16, 1500, 6000)
    RETURNING id_item INTO v_item2_ant;
    INSERT INTO detail_penjualan (id_item, id_batch, urutan_fefo, jumlah_dasar, harga_beli_saat_jual, hpp)
    VALUES (v_item2_ant, v_b_ant_b, 1, 16, 262.5000, 4200);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_ant_b, 'PENJUALAN', -16, 'penjualan', v_sale2, v_kasir1, NOW() - INTERVAL '2 hours');

    -- Sale 3: TRX-DEMO-00003 (today, QRIS, Rp5.000, HPP Rp3.000)
    INSERT INTO penjualan (
        nomor_transaksi, tanggal_penjualan, id_pengguna, id_shift,
        total_penjualan, total_hpp, metode_pembayaran, jumlah_bayar, kembalian, status
    ) VALUES (
        'TRX-DEMO-00003', NOW() - INTERVAL '45 minutes', v_kasir2, NULL,
        5000, 3000, 'QRIS', 5000, 0, 'SELESAI'
    ) RETURNING id_penjualan INTO v_sale3;

    INSERT INTO item_penjualan (id_penjualan, id_obat_satuan, jumlah, faktor_konversi, jumlah_dasar, harga_jual_saat_jual, subtotal)
    VALUES (v_sale3, v_ctm_strip, 2, 10, 20, 2500, 5000)
    RETURNING id_item INTO v_item3_ctm;
    INSERT INTO detail_penjualan (id_item, id_batch, urutan_fefo, jumlah_dasar, harga_beli_saat_jual, hpp)
    VALUES (v_item3_ctm, v_b_ctm_a, 1, 20, 150.0000, 3000);
    INSERT INTO mutasi_stok (id_batch, jenis_mutasi, jumlah_dasar, jenis_referensi, id_referensi, id_pengguna, waktu_mutasi)
    VALUES (v_b_ctm_a, 'PENJUALAN', -20, 'penjualan', v_sale3, v_kasir2, NOW() - INTERVAL '45 minutes');

    -- Pending sales return (ready for owner approval/rejection demo)
    INSERT INTO retur_penjualan (nomor_retur, id_penjualan, id_pengguna, tanggal_retur, total_pengembalian, status)
    VALUES ('RTR-DEMO-00001', v_sale1, v_kasir1, NOW() - INTERVAL '30 minutes', 4500, 'MENUNGGU_PERSETUJUAN')
    RETURNING id_retur INTO v_retur1;

    INSERT INTO detail_retur (id_retur, id_detail, jumlah_dasar, alasan_retur, kondisi_obat, status_stok, subtotal_pengembalian)
    VALUES (v_retur1, v_det1_pct, 10, 'Pasien ganti obat sesuai resep dokter (data demo)', 'SEGEL_UTUH', 'MASUK_STOK', 4500);

    -- Pending blind stock opname (ready for owner variance review demo)
    INSERT INTO stock_opname (nomor_sesi, tanggal_opname, id_pengguna, status)
    VALUES ('SO-DEMO-00001', CURRENT_DATE, v_staf, 'MENUNGGU_PERSETUJUAN')
    RETURNING id_stock_opname INTO v_opname1;

    INSERT INTO detail_stock_opname (
        id_stock_opname, id_batch, stok_sistem, stok_fisik, selisih_stok,
        alasan_selisih, urutan_penghitungan, id_pengguna, waktu_hitung, status_hasil
    ) VALUES (
        v_opname1, v_b_ctm_a, 80, 78, -2,
        '2 tablet kemasan sobek saat pemeriksaan rak (data demo)', 1, v_staf, NOW() - INTERVAL '20 minutes', 'PENDING'
    );
END $$;

COMMIT;
