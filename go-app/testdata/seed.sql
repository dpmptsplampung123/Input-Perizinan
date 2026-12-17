-- Hanya untuk database uji lokal. JANGAN dijalankan di Supabase.
-- Skema disalin dari init_database() di ../database.py.
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE users (
    id SERIAL PRIMARY KEY,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    nama_lengkap TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'petugas',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE perizinan (
    id SERIAL PRIMARY KEY,
    sektor TEXT NOT NULL,
    kategori_perizinan TEXT NOT NULL,
    nama_pengguna_layanan TEXT, nib TEXT, alamat TEXT, pemilik_pengurus TEXT,
    lokasi_usaha TEXT, luas_lahan_usaha TEXT, kbli TEXT, jenis_usaha TEXT,
    resiko TEXT, kapasitas TEXT, jenis_permohonan TEXT, nomor_permohonan TEXT,
    tanggal_permohonan TEXT, nomor_tanggal_permohonan_rekomendasi TEXT,
    nomor_tanggal_rekomendasi TEXT, nomor_izin TEXT, tanggal_izin TEXT,
    masa_berlaku TEXT, npwp TEXT, telepon TEXT, email TEXT, keterangan TEXT,
    jenis_dokumen TEXT, rencana_investasi TEXT,
    created_by TEXT DEFAULT '', updated_by TEXT DEFAULT '',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

-- Akun uji untuk localhost.
INSERT INTO users (username, password_hash, nama_lengkap)
VALUES ('petugas_uji', crypt('uji-lokal-123', gen_salt('bf', 12)), 'Petugas Uji');

-- 5.000 baris rekaan untuk mengukur kecepatan.
INSERT INTO perizinan (sektor, kategori_perizinan, nama_pengguna_layanan, nib, alamat,
    pemilik_pengurus, lokasi_usaha, kbli, jenis_usaha, npwp, telepon, email)
SELECT 'DINAS PERHUBUNGAN PROVINSI LAMPUNG', 'Perizinan',
    'PT Contoh ' || (ARRAY['Maju','Sejahtera','Lampung','Bahari','Sentosa'])[1 + n % 5] || ' ' || (n % 1500),
    lpad((9100000000000 + n % 1500)::text, 13, '0'),
    'Jalan Contoh No. ' || (n % 1500) || ', Bandar Lampung',
    'Pemilik Contoh ' || (n % 900),
    (ARRAY['Bandar Lampung','Metro','Lampung Selatan','Lampung Tengah','Pesawaran'])[1 + n % 5],
    (49000 + n % 200)::text,
    (ARRAY['Angkutan barang','Perdagangan','Perkebunan','Perikanan'])[1 + n % 4],
    'NPWP-UJI-' || (n % 1500), '0000-' || (n % 1500), 'uji' || (n % 1500) || '@contoh.test'
FROM generate_series(1, 5000) AS n;

-- Akun admin uji, sandinya sama dengan petugas_uji.
INSERT INTO users (username, password_hash, nama_lengkap, role)
VALUES ('admin_uji', crypt('uji-lokal-123', gen_salt('bf', 12)), 'Admin Uji', 'admin');

-- Tanggal dan pilihan rekaan supaya masa berlaku, SLA, dan dashboard terisi.
UPDATE perizinan SET
    kategori_perizinan = (ARRAY['Perizinan','Perizinan Berusaha','Non-Perizinan'])[1 + (id / 7) % 3],
    jenis_dokumen = (ARRAY['Izin','Sertifikat Standar','Rekomendasi'])[1 + (id / 7) % 3],
    resiko = (ARRAY['RENDAH','RENDAH','MENENGAH RENDAH','MENENGAH TINGGI','TINGGI','UMKU'])[1 + id % 6],
    jenis_permohonan = (ARRAY['Baru','Baru','Baru','Perpanjangan','Perubahan'])[1 + id % 5],
    nomor_permohonan = 'I-UJI-' || id,
    nomor_izin = CASE WHEN id % 9 = 0 THEN NULL ELSE 'IZIN-UJI/' || id END,
    tanggal_permohonan = to_char(date '2025-01-01' + (id * 7 % 710), 'YYYY-MM-DD'),
    tanggal_izin = CASE WHEN id % 9 = 0 THEN NULL
        ELSE to_char(date '2025-01-01' + (id * 7 % 710) + (id % 12), 'YYYY-MM-DD') END,
    masa_berlaku = CASE WHEN id % 11 = 0 THEN 'Selama Pelaku Usaha Menjalankan Kegiatan Usaha'
        ELSE to_char(current_date - 200 + (id * 13 % 900), 'YYYY-MM-DD') END,
    created_by = 'petugas_uji',
    created_at = timestamp '2025-01-01' + make_interval(mins => id);
