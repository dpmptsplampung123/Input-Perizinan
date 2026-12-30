-- Satu database untuk dua sumber yang angkanya tidak dijumlahkan:
--   public.perizinan            data DPMPTSP, diinput petugas
--   oss.nib, oss.pbbr, oss.proyek   data OSS, dimuat dari berkas Excel
-- Nama kolom mengikuti header Excel. Semua perintah aman dijalankan berulang.

CREATE EXTENSION IF NOT EXISTS pg_trgm;

/* ---------- Data DPMPTSP ---------- */

-- Klasifikasi rekap BAPPEDA: dinas > kategori > jenis perizinan.
CREATE TABLE IF NOT EXISTS public.jenis_perizinan (
    id                 integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    urutan             integer NOT NULL,
    sektor             text NOT NULL,
    kategori_perizinan text NOT NULL CHECK (kategori_perizinan IN ('Perizinan Berusaha', 'Perizinan', 'Non-Perizinan')),
    jenis_perizinan    text NOT NULL,
    kbli               text[] NOT NULL DEFAULT '{}',
    ket                text,
    aktif              boolean NOT NULL DEFAULT true,
    UNIQUE (sektor, kategori_perizinan, jenis_perizinan)
);
ALTER TABLE public.jenis_perizinan ENABLE ROW LEVEL SECURITY;

ALTER TABLE public.perizinan ADD COLUMN IF NOT EXISTS jenis_perizinan_id integer REFERENCES public.jenis_perizinan (id);
CREATE INDEX IF NOT EXISTS perizinan_jenis_perizinan_id ON public.perizinan (jenis_perizinan_id);
CREATE INDEX IF NOT EXISTS perizinan_nib ON public.perizinan (nib);

/* ---------- Data OSS ---------- */

CREATE SCHEMA IF NOT EXISTS oss;

-- Setiap berkas Excel yang pernah dimuat.
CREATE TABLE IF NOT EXISTS oss.berkas_masuk (
    id             integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    jenis          text NOT NULL CHECK (jenis IN ('nib', 'pbbr', 'proyek')),
    nama_berkas    text NOT NULL,
    sidik_berkas   text NOT NULL UNIQUE,
    tanggal_tarik  date NOT NULL,
    periode_awal   date NOT NULL,
    periode_akhir  date NOT NULL,
    jumlah_baris   integer NOT NULL,
    baris_baru     integer NOT NULL DEFAULT 0,
    baris_berubah  integer NOT NULL DEFAULT 0,
    baris_hilang   integer NOT NULL DEFAULT 0,
    dimuat_pada    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS oss.nib (
    nib                     text PRIMARY KEY,
    tanggal_terbit_oss      date NOT NULL,
    nama_perusahaan         text,
    status_penanaman_modal  text,
    uraian_skala_usaha      text,
    uraian_jenis_perusahaan text,
    alamat_perusahaan       text,
    kab_kota                text,
    email                   text,
    nomor_telp              text,
    berkas_id               integer NOT NULL REFERENCES oss.berkas_masuk (id),
    hilang_di_berkas_id     integer REFERENCES oss.berkas_masuk (id)
);

CREATE TABLE IF NOT EXISTS oss.pbbr (
    id_permohonan_izin     text PRIMARY KEY,
    nib                    text,
    id_proyek              text,
    uraian_jenis_nib       text,
    nama_perusahaan        text,
    status_pm              text,
    propinsi               text,
    kab_kota               text,
    kbli                   text,
    kbli_versi             text,
    kd_resiko              text,
    sektor                 text,
    uraian_jenis_perizinan text,
    nama_dokumen           text,
    status_perizinan       text,
    uraian_kewenangan      text,
    kewenangan             text,
    nama_kawasan           text,
    tgl_izin               date NOT NULL,
    berkas_id              integer NOT NULL REFERENCES oss.berkas_masuk (id),
    hilang_di_berkas_id    integer REFERENCES oss.berkas_masuk (id)
);

CREATE TABLE IF NOT EXISTS oss.proyek (
    id_proyek                text PRIMARY KEY,
    nib                      text,
    tanggal_terbit_oss       date,
    nama_perusahaan          text,
    uraian_jenis_perusahaan  text,
    alamat_perusahaan        text,
    provinsi_perusahaan      text,
    status_pm                text,
    negara                   text,
    nama_proyek              text,
    uraian_jenis_proyek      text,
    uraian_skala_usaha       text,
    provinsi_usaha           text,
    kab_kota_usaha           text,
    kecamatan_usaha          text,
    kelurahan_usaha          text,
    alamat_usaha             text,
    kbli                     text,
    kbli_versi               text,
    judul_kbli               text,
    uraian_risiko_proyek     text,
    email                    text,
    tanggal_pengajuan_proyek date NOT NULL,
    jumlah_investasi         numeric,
    tki                      bigint,
    tka                      bigint,
    berkas_id                integer NOT NULL REFERENCES oss.berkas_masuk (id),
    hilang_di_berkas_id      integer REFERENCES oss.berkas_masuk (id)
);

CREATE INDEX IF NOT EXISTS nib_tanggal ON oss.nib (tanggal_terbit_oss);
CREATE INDEX IF NOT EXISTS nib_nama ON oss.nib USING gin (nama_perusahaan gin_trgm_ops);
CREATE INDEX IF NOT EXISTS pbbr_tanggal ON oss.pbbr (tgl_izin);
CREATE INDEX IF NOT EXISTS pbbr_nib ON oss.pbbr (nib);
-- Laporan provinsi hanya membaca sekitar sepersepuluh isi tabel.
CREATE INDEX IF NOT EXISTS pbbr_gubernur ON oss.pbbr (tgl_izin) WHERE kewenangan LIKE 'Gubernur Lampung%';
CREATE INDEX IF NOT EXISTS proyek_tanggal ON oss.proyek (tanggal_pengajuan_proyek);
CREATE INDEX IF NOT EXISTS proyek_nib ON oss.proyek (nib);

COMMENT ON TABLE public.perizinan IS 'Data DPMPTSP: izin yang diterbitkan DPMPTSP Provinsi Lampung, diinput petugas';
COMMENT ON TABLE public.jenis_perizinan IS 'Klasifikasi rekap BAPPEDA';
COMMENT ON SCHEMA oss IS 'Data OSS dari berkas Excel. Jangan dijumlahkan dengan public.perizinan';
COMMENT ON COLUMN oss.pbbr.hilang_di_berkas_id IS 'Terisi bila izin tidak muncul lagi di tarikan yang lebih baru; jangan dihitung di laporan';
COMMENT ON COLUMN oss.nib.hilang_di_berkas_id IS 'Terisi bila NIB tidak muncul lagi di tarikan yang lebih baru; jangan dihitung di laporan';
COMMENT ON COLUMN oss.proyek.hilang_di_berkas_id IS 'Terisi bila proyek tidak muncul lagi di tarikan yang lebih baru; jangan dihitung di laporan';

/* ---------- Deteksi anomali ---------- */

-- Syaratnya harus sama persis dengan bagian PBBR di oss.anomali, supaya indeksnya terpakai.
CREATE INDEX IF NOT EXISTS pbbr_luar_lampung ON oss.pbbr (tgl_izin)
    WHERE hilang_di_berkas_id IS NULL
      AND kewenangan !~ '(Lampung|Mesuji|Pesawaran|Pesisir Barat|Pringsewu|Tanggamus|Tulang Bawang|Way Kanan|Kota Metro|12 Mil Laut)';

-- Daftar data OSS yang perlu diperiksa admin. Hanya mendeteksi: tidak ada data yang
-- diubah atau dikeluarkan. Satu baris data bisa muncul dengan lebih dari satu temuan.
-- Batas angka berasal dari aturan dashboard OSS lama (engine.py), kecuali tiga temuan
-- terakhir pada proyek.
CREATE OR REPLACE VIEW oss.anomali AS
SELECT 'proyek' AS jenis, p.id_proyek AS id, p.nib, p.nama_perusahaan, p.tanggal_pengajuan_proyek AS tanggal,
       a.tingkat, a.temuan, a.nilai
FROM oss.proyek p
CROSS JOIN LATERAL (VALUES
    (p.tki > 50000 OR p.tka > 50000, 'Kritis', 'Tenaga kerja di atas 50.000', greatest(p.tki, p.tka)::text),
    (p.tki < 0 OR p.tka < 0, 'Kritis', 'Tenaga kerja negatif', least(p.tki, p.tka)::text),
    (p.jumlah_investasi < 0, 'Kritis', 'Investasi negatif', p.jumlah_investasi::text),
    (p.jumlah_investasi > 10000000000000, 'Tinjau', 'Investasi di atas Rp10 triliun', p.jumlah_investasi::text),
    (p.uraian_skala_usaha = 'Usaha Mikro' AND p.tki BETWEEN 51 AND 50000, 'Tinjau', 'TKI di atas 50 untuk usaha mikro', p.tki::text),
    (p.uraian_skala_usaha = 'Usaha Kecil' AND p.tki BETWEEN 201 AND 50000, 'Tinjau', 'TKI di atas 200 untuk usaha kecil', p.tki::text),
    (p.kab_kota_usaha IS NULL, 'Tinjau', 'Lokasi usaha kosong', NULL),
    (p.uraian_skala_usaha = 'Usaha Mikro' AND p.jumlah_investasi > 1000000000, 'Tinjau', 'Investasi di atas Rp1 miliar untuk usaha mikro', p.jumlah_investasi::text),
    (p.uraian_skala_usaha = 'Usaha Kecil' AND p.jumlah_investasi > 5000000000, 'Tinjau', 'Investasi di atas Rp5 miliar untuk usaha kecil', p.jumlah_investasi::text)
) AS a (kena, tingkat, temuan, nilai)
WHERE a.kena AND p.hilang_di_berkas_id IS NULL
UNION ALL
SELECT 'proyek', k.id_proyek, k.nib, k.nama_perusahaan, k.tanggal_pengajuan_proyek,
       'Tinjau', 'Proyek kembar dengan ID berbeda', k.banyak || ' proyek sama'
FROM (SELECT id_proyek, nib, nama_perusahaan, tanggal_pengajuan_proyek,
             count(*) OVER (PARTITION BY nib, kbli, jumlah_investasi, tki, kab_kota_usaha, kecamatan_usaha, kelurahan_usaha,
                                         alamat_usaha, date_part('year', tanggal_pengajuan_proyek)) AS banyak
      FROM oss.proyek WHERE jumlah_investasi > 0 AND hilang_di_berkas_id IS NULL) k
WHERE k.banyak > 1
UNION ALL
SELECT 'pbbr', b.id_permohonan_izin, b.nib, b.nama_perusahaan, b.tgl_izin, 'Tinjau', 'Kewenangan di luar Lampung', b.kewenangan
FROM oss.pbbr b
WHERE b.hilang_di_berkas_id IS NULL
  AND b.kewenangan !~ '(Lampung|Mesuji|Pesawaran|Pesisir Barat|Pringsewu|Tanggamus|Tulang Bawang|Way Kanan|Kota Metro|12 Mil Laut)';

COMMENT ON VIEW oss.anomali IS 'Data OSS yang perlu diperiksa admin; hanya mendeteksi, tidak mengubah data';
