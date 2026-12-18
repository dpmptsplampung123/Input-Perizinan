# Perizinan DPMPTSP (versi Go)

Pengganti aplikasi Streamlit di folder induk. Keduanya memakai database yang sama dan skema tabel tidak diubah, jadi keduanya bisa jalan berdampingan selama masa peralihan.

## Halaman

| Alamat | Isi |
|---|---|
| `/beranda` | Sapaan, ringkasan angka, dan pintasan. Halaman pertama setelah masuk |
| `/` | Input pendaftaran dengan saran instan dan isi otomatis data perusahaan |
| `/data` | Cari (nama, NIB, nomor izin, sektor, kategori), ubah, hapus, dan export Excel. Tombol "Tampilan lengkap" menampilkan semua kolom, dan sel bisa diubah langsung dengan klik dua kali |
| `/import` | Import `.xlsx` atau `.xls` format PKL dengan pratinjau. Baris yang gagal dilaporkan, baris lain tetap tersimpan |
| `/dashboard` | Ringkasan per tahun, triwulan, bulan, atau semua waktu, dengan grafik garis dan donat |
| `/masa-berlaku` | Izin yang kritis, perlu perhatian, habis, aman, dan seumur hidup |
| `/sla` | Lama proses dari permohonan sampai izin terbit |
| `/pengguna` | Kelola akun, khusus administrator |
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

Aplikasi juga memeriksa database sendiri tiap 6 jam supaya proyek Supabase gratis tidak dijeda, jadi `keep_alive.py` tidak diperlukan lagi.

`sektor.txt` adalah salinan `../a.txt`. Ubah keduanya bila daftar sektor berubah.

## Beda dengan aplikasi lama

- Filter periode di dashboard sekarang benar-benar dipakai. Di aplikasi lama filternya tidak berpengaruh (`get_analytics_metrics` menyusun klausa `WHERE` tetapi tidak memakainya), jadi angkanya bisa berbeda.
- Admin pertama dibuat lewat halaman `/setup` dengan kode dari log, bukan akun `admin/admin123` yang sandinya bisa ditebak.
- Edit cepat di tabel memakai klik dua kali pada sel, lalu Enter untuk menyimpan dan Esc untuk batal. Sel tanggal, pilihan, dan masa berlaku divalidasi seperti di form.
- Berkas `.xls` lama dibaca langsung. Berkas yang diberi sandi atau berformat sebelum Excel 97 ditolak dengan pesan yang jelas.

## Tes

```powershell
go test ./...
```

Uji alur penuh lewat HTTP perlu Postgres lokal berisi `testdata/seed.sql`. Jangan arahkan ke database asli.

```powershell
docker run -d --name perizinan-uji -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=uji -p 127.0.0.1:55432:5432 postgres:17-alpine
```

```powershell
docker cp testdata/seed.sql perizinan-uji:/seed.sql
```

```powershell
docker exec perizinan-uji psql -U postgres -d uji -f /seed.sql
```

```powershell
$env:TEST_DATABASE_URL = "postgres://postgres@127.0.0.1:55432/uji?sslmode=disable"; go test ./...
```

Akun uji dari seed: `petugas_uji` dan `admin_uji`. Sandinya tertulis di `testdata/seed.sql`.
