# Perizinan DPMPTSP (versi Go)

Pengganti aplikasi Streamlit di folder induk. Keduanya memakai database yang sama dan tabel lama tidak diubah, jadi keduanya bisa jalan berdampingan selama masa peralihan. Versi Go menambah tiga tabel sendiri: `perizinan_riwayat`, `perizinan_terhapus`, dan `percobaan_login`.

## Halaman

| Alamat | Isi |
|---|---|
| `/beranda` | Sapaan, ringkasan angka, dan pintasan. Halaman pertama setelah masuk |
| `/` | Input pendaftaran. Semua dropdown bisa dicari dengan mengetik, data perusahaan dan KBLI terisi otomatis, dan data kembar diperingatkan. `/?salin=ID` dan `/?perpanjang=ID` memulai dari data lama |
| `/data` | Cari satu kotak atau per kolom, urutkan, ubah, hapus ke Sampah, dan export Excel. Tombol "Semua kolom dan edit cepat" menampilkan semua kolom, dan sel bisa diubah langsung dengan klik dua kali |
| `/import` | Import `.xlsx` atau `.xls` format PKL dengan pratinjau. Baris yang gagal dilaporkan, baris lain tetap tersimpan. Nomor izin yang sudah ada bisa dilewati |
| `/sampah` | Data yang dihapus. Semua petugas bisa mengembalikan, hanya administrator yang bisa menghapus permanen |
| `/dashboard` | Ringkasan per tahun, triwulan, bulan, atau semua waktu, dengan grafik garis dan donat, serta unduhan laporan Excel berisi rekap sektor, bulan, jenis, dan rincian |
| `/masa-berlaku` | Izin yang kritis, perlu perhatian, habis, aman, dan seumur hidup. Bisa disaring per sektor dan diunduh |
| `/sla` | Lama proses dari permohonan sampai izin terbit |
| `/akun` | Ganti password sendiri |
| `/pengguna` | Kelola akun, khusus administrator |
| `/riwayat` | Siapa mengubah apa dan kapan, khusus administrator. Riwayat satu data ada di halaman ubah data |
| `/perawatan` | Status database dan perapian tulisan "Seumur Hidup" lama, khusus administrator (pengganti `migrate_db.py`) |
| `/healthz` | Menjawab `ok` bila database hidup, untuk pemantau luar |
| `/setup` | Membuat admin pertama. Hanya terbuka selama tabel `users` kosong |

## Menjalankan

1. Pasang Go 1.27 atau lebih baru.
2. Salin `.env.example` menjadi `.env`, lalu isi `DATABASE_URL` dan `SESSION_SECRET`.
3. Jalankan:

```powershell
go mod tidy
```

```powershell
go run .
```

4. Buka http://127.0.0.1:8080.

Saat dijalankan, aplikasi membuat tabel yang belum ada (setara `init_database()` di Python). Bila belum ada akun, log menampilkan kode setup sekali pakai. Buka `/setup`, masukkan kode itu, lalu buat admin pertama. Kode tetap bisa ditentukan sendiri lewat variabel `SETUP_CODE`. Tidak ada akun bawaan seperti `admin/admin123`.

Aplikasi juga memeriksa database sendiri tiap 6 jam supaya proyek Supabase gratis tidak dijeda, jadi `keep_alive.py` tidak diperlukan lagi. Di Vercel tugas ini dijalankan jadwal harian di `vercel.json`.

`sektor.txt` adalah salinan `../a.txt`. Ubah keduanya bila daftar sektor berubah.

## Beda dengan aplikasi lama

- Filter periode di dashboard sekarang benar-benar dipakai. Di aplikasi lama filternya tidak berpengaruh (`get_analytics_metrics` menyusun klausa `WHERE` tetapi tidak memakainya), jadi angkanya bisa berbeda.
- Admin pertama dibuat lewat halaman `/setup` dengan kode dari log, bukan akun `admin/admin123` yang sandinya bisa ditebak.
- Edit cepat di tabel memakai klik dua kali pada sel, lalu Enter untuk menyimpan dan Esc untuk batal. Sel tanggal, pilihan, dan masa berlaku divalidasi seperti di form.
- Tanggal boleh diketik `17082026`, `17/08/2026`, atau `17 agu 2026`.
- Bila dua petugas mengubah data yang sama, yang menyimpan belakangan diberi tahu dan tidak menimpa.
- Login salah 5 kali untuk satu akun dari satu alamat harus menunggu paling lama 15 menit.

Pintasan di form: `Enter` pindah isian, `Ctrl+S` simpan, `Ctrl+Shift+Enter` simpan lalu lanjut izin berikutnya untuk perusahaan yang sama, `Ctrl+K` cari.
- Berkas `.xls` lama dibaca langsung. Berkas yang diberi sandi atau berformat sebelum Excel 97 ditolak dengan pesan yang jelas.

## Satu database untuk data DPMPTSP dan OSS

Susunan tabelnya ada di `skema.sql`. Aplikasi yang sedang tayang belum memakainya; tabel hanya dibuat lewat perintah di bawah, ke database yang disebut di `BASISDATA_URL`. Database di luar komputer sendiri ditolak kecuali diberi `-izinkan-server`.

```
perizinan basisdata siapkan
perizinan basisdata muat -tarik 2026-10-05 "NIB.xlsx" "PBBR.xlsx" "PROYEK.xlsx"
```

Aturan memuat berkas OSS:

- Baris dicocokkan lewat `nib`, `id_permohonan_izin`, atau `id_proyek`.
- Tarikan terbaru menang. Bila tanggal tariknya sama, periode yang lebih panjang menang.
- Baris yang tidak muncul lagi diberi `hilang_di_berkas_id`, tidak dihapus. Laporan hanya menghitung baris yang kolom itu kosong.
- Berkas ditolak bila lebih dari 20% baris lama tidak muncul lagi. `-paksa` melewati pemeriksaan ini.
- Tanpa `-tarik`, tanggal berkas disimpan dianggap sebagai tanggal tarik.

## Tes

```powershell
go test ./...
```

Uji alur penuh lewat HTTP perlu Postgres lokal berisi `testdata/seed.sql`. Jangan arahkan ke database asli.

```powershell
docker run -d --name perizinan-uji -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=uji -p 127.0.0.1:15432:5432 postgres:17-alpine
```

```powershell
docker cp testdata/seed.sql perizinan-uji:/seed.sql
```

```powershell
docker exec perizinan-uji psql -U postgres -d uji -f /seed.sql
```

```powershell
$env:TEST_DATABASE_URL = "postgres://postgres@127.0.0.1:15432/uji?sslmode=disable"; go test ./...
```

Akun uji dari seed: `petugas_uji` dan `admin_uji`. Sandinya tertulis di `testdata/seed.sql`.
