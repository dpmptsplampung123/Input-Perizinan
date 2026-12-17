# Perizinan DPMPTSP (versi Go)

Pengganti aplikasi Streamlit di folder induk. Keduanya memakai database yang sama dan skema tabel tidak diubah, jadi keduanya bisa jalan berdampingan selama masa peralihan.

## Halaman

| Alamat | Isi |
|---|---|
| `/` | Input pendaftaran dengan saran instan dan isi otomatis data perusahaan |
| `/data` | Cari, ubah, hapus, dan export Excel |
| `/import` | Import Excel format PKL dengan pratinjau |
| `/dashboard` | Ringkasan per tahun, triwulan, bulan, atau semua waktu |
| `/masa-berlaku` | Izin yang kritis, perlu perhatian, habis, aman, dan seumur hidup |
| `/sla` | Lama proses dari permohonan sampai izin terbit |
| `/pengguna` | Kelola akun, khusus administrator |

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

`sektor.txt` adalah salinan `../a.txt`. Ubah keduanya bila daftar sektor berubah.

## Beda dengan aplikasi lama

- Filter periode di dashboard sekarang benar-benar dipakai. Di aplikasi lama filternya tidak berpengaruh (`get_analytics_metrics` menyusun klausa `WHERE` tetapi tidak memakainya), jadi angkanya bisa berbeda.
- Data diubah lewat form lengkap, bukan langsung di sel tabel.
- Import hanya menerima `.xlsx`. Berkas `.xls` disimpan ulang dulu dari Excel.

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
