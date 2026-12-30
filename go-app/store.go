package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Lama sebuah pemeriksaan akun dipakai ulang sebelum ditanyakan lagi ke database.
const userCacheTTL = 30 * time.Second

type store struct {
	pool *pgxpool.Pool

	// Data saran dan akun aktif disimpan di memori. Masa simpannya pendek karena
	// aplikasi Streamlit lama masih menulis ke database yang sama.
	mu      sync.Mutex
	cache   *suggestionData
	expires time.Time
	users   map[int]cachedUser
}

type cachedUser struct {
	user    user
	expires time.Time
}

type user struct {
	ID       int    `json:"id"`
	Username string `json:"u"`
	Name     string `json:"n"`
	Role     string `json:"r"`
}

type account struct {
	user
	CreatedAt *time.Time
}

type company struct {
	Nama        string `json:"nama_pengguna_layanan"`
	NIB         string `json:"nib"`
	Alamat      string `json:"alamat"`
	Pemilik     string `json:"pemilik_pengurus"`
	LokasiUsaha string `json:"lokasi_usaha"`
	KBLI        string `json:"kbli"`
	JenisUsaha  string `json:"jenis_usaha"`
	NPWP        string `json:"npwp"`
	Telepon     string `json:"telepon"`
	Email       string `json:"email"`
}

type suggestionData struct {
	// Nilai unik per kolom, urut dari yang paling sering dipakai.
	Fields    map[string][]string `json:"fields"`
	Companies []company           `json:"companies"`
	// Jenis usaha dan risiko yang paling sering dipakai untuk tiap KBLI.
	KBLI map[string]kbliDefault `json:"kbli"`
}

type kbliDefault struct {
	JenisUsaha string `json:"jenis_usaha"`
	Resiko     string `json:"resiko"`
}

// record adalah satu baris tabel perizinan.
type record struct {
	ID int
	permit
	CreatedBy string
	UpdatedBy string
	CreatedAt *time.Time
	UpdatedAt *time.Time
}

type listFilter struct {
	Sektor   string
	Kategori string
	Nama     string
	NIB      string
	Izin     string // nomor izin
	Cari     string // dicari di nama, NIB, nomor, pemilik, dan alamat sekaligus
	Urut     string // kunci sortOrders
}

// Urutan tabel data. Kunci kosong adalah bawaannya.
var sortOrders = map[string]string{
	"":           "created_at DESC, id DESC",
	"diubah":     "updated_at DESC NULLS LAST, id DESC",
	"nama":       "lower(btrim(nama_pengguna_layanan)) NULLS LAST, id",
	"permohonan": "nullif(tanggal_permohonan, '') DESC NULLS LAST, id DESC",
	"izin":       "nullif(tanggal_izin, '') DESC NULLS LAST, id DESC",
	"lama":       "created_at, id",
}

func (f listFilter) order() string {
	if order, ok := sortOrders[f.Urut]; ok {
		return order
	}
	return sortOrders[""]
}

var errDuplicateUsername = errors.New("username sudah dipakai")

// databaseConfig menyesuaikan alamat koneksi Supabase untuk pgx.
func databaseConfig(raw string) (*pgxpool.Config, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("DATABASE_URL tidak bisa dibaca")
	}
	q := u.Query()
	q.Del("pgbouncer") // parameter milik ORM, ditolak oleh Postgres
	if strings.Contains(u.Hostname(), "supabase") && q.Get("sslmode") == "" {
		q.Set("sslmode", "require")
	}
	u.RawQuery = q.Encode()

	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, err
	}
	// Pooler Supabase port 6543 memakai mode transaksi, yang tidak cocok
	// dengan prepared statement bernama.
	if u.Port() == "6543" {
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}
	cfg.MinConns = 2
	cfg.MaxConns = 8
	cfg.MaxConnIdleTime = 5 * time.Minute
	return cfg, nil
}

func openStore(ctx context.Context, raw string) (*store, error) {
	cfg, err := databaseConfig(raw)
	if err != nil {
		return nil, err
	}
	return newStore(ctx, cfg)
}

func newStore(ctx context.Context, cfg *pgxpool.Config) (*store, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &store{pool: pool, users: map[int]cachedUser{}}, nil
}

/* ---------- Akun ---------- */

// userByUsername mengembalikan pgx.ErrNoRows bila akun tidak ada.
func (s *store) userByUsername(ctx context.Context, username string) (u user, hash string, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT id, username, nama_lengkap, role, password_hash FROM users WHERE username = $1`,
		username).Scan(&u.ID, &u.Username, &u.Name, &u.Role, &hash)
	return u, hash, err
}

func (s *store) activeUser(ctx context.Context, id int) (user, error) {
	s.mu.Lock()
	cached, ok := s.users[id]
	s.mu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.user, nil
	}

	var u user
	err := s.pool.QueryRow(ctx,
		`SELECT id, username, nama_lengkap, role FROM users WHERE id = $1`, id).
		Scan(&u.ID, &u.Username, &u.Name, &u.Role)
	if err != nil {
		return user{}, err
	}
	s.mu.Lock()
	s.users[id] = cachedUser{u, time.Now().Add(userCacheTTL)}
	s.mu.Unlock()
	return u, nil
}

func (s *store) forgetUser(id int) {
	s.mu.Lock()
	delete(s.users, id)
	s.mu.Unlock()
}

func (s *store) accounts(ctx context.Context) ([]account, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, username, nama_lengkap, role, created_at FROM users ORDER BY role, username`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (a account, err error) {
		err = row.Scan(&a.ID, &a.Username, &a.Name, &a.Role, &a.CreatedAt)
		return a, err
	})
}

func (s *store) createUser(ctx context.Context, username, hash, name, role string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO users (username, password_hash, nama_lengkap, role) VALUES ($1, $2, $3, $4)`,
		username, hash, name, role)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return errDuplicateUsername
	}
	return err
}

func (s *store) setPassword(ctx context.Context, id int, hash string) error {
	_, err := s.pool.Exec(ctx, `UPDATE users SET password_hash = $1 WHERE id = $2`, hash, id)
	return err
}

func (s *store) deleteUser(ctx context.Context, id int) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	s.forgetUser(id)
	return err
}

/* ---------- Saran ---------- */

const fieldValuesSQL = `
SELECT f, v
FROM perizinan
CROSS JOIN LATERAL (VALUES
	('alamat', alamat),
	('pemilik_pengurus', pemilik_pengurus),
	('lokasi_usaha', lokasi_usaha),
	('luas_lahan_usaha', luas_lahan_usaha),
	('kbli', kbli),
	('jenis_usaha', jenis_usaha),
	('kapasitas', kapasitas),
	('nomor_permohonan', nomor_permohonan),
	('nomor_tanggal_permohonan_rekomendasi', nomor_tanggal_permohonan_rekomendasi),
	('nomor_tanggal_rekomendasi', nomor_tanggal_rekomendasi),
	('nomor_izin', nomor_izin),
	('npwp', npwp),
	('telepon', telepon),
	('email', email),
	('keterangan', keterangan)
) AS x(f, v)
WHERE btrim(coalesce(v, '')) <> ''
GROUP BY f, v
ORDER BY f, count(*) DESC, v`

// Satu baris per perusahaan, diambil dari input terbarunya.
const companiesSQL = `
SELECT DISTINCT ON (lower(btrim(nama_pengguna_layanan)))
	btrim(nama_pengguna_layanan), coalesce(nib, ''), coalesce(alamat, ''),
	coalesce(pemilik_pengurus, ''), coalesce(lokasi_usaha, ''), coalesce(kbli, ''),
	coalesce(jenis_usaha, ''), coalesce(npwp, ''), coalesce(telepon, ''), coalesce(email, '')
FROM perizinan
WHERE btrim(coalesce(nama_pengguna_layanan, '')) <> ''
ORDER BY lower(btrim(nama_pengguna_layanan)), created_at DESC`

const kbliSQL = `
SELECT btrim(kbli), coalesce(mode() WITHIN GROUP (ORDER BY nullif(btrim(jenis_usaha), '')), ''),
	coalesce(mode() WITHIN GROUP (ORDER BY nullif(btrim(resiko), '')), '')
FROM perizinan WHERE btrim(coalesce(kbli, '')) <> '' GROUP BY btrim(kbli)`

func (s *store) suggestions(ctx context.Context) (*suggestionData, error) {
	s.mu.Lock()
	cached, expires := s.cache, s.expires
	s.mu.Unlock()
	if cached != nil && time.Now().Before(expires) {
		return cached, nil
	}

	data := &suggestionData{Fields: map[string][]string{}, Companies: []company{}, KBLI: map[string]kbliDefault{}}

	rows, err := s.pool.Query(ctx, fieldValuesSQL)
	if err != nil {
		return nil, err
	}
	var field, value string
	if _, err := pgx.ForEachRow(rows, []any{&field, &value}, func() error {
		data.Fields[field] = append(data.Fields[field], value)
		return nil
	}); err != nil {
		return nil, err
	}

	rows, err = s.pool.Query(ctx, companiesSQL)
	if err != nil {
		return nil, err
	}
	var c company
	if _, err := pgx.ForEachRow(rows, []any{
		&c.Nama, &c.NIB, &c.Alamat, &c.Pemilik, &c.LokasiUsaha,
		&c.KBLI, &c.JenisUsaha, &c.NPWP, &c.Telepon, &c.Email,
	}, func() error {
		data.Companies = append(data.Companies, c)
		return nil
	}); err != nil {
		return nil, err
	}

	rows, err = s.pool.Query(ctx, kbliSQL)
	if err != nil {
		return nil, err
	}
	var code string
	var usual kbliDefault
	if _, err := pgx.ForEachRow(rows, []any{&code, &usual.JenisUsaha, &usual.Resiko}, func() error {
		data.KBLI[code] = usual
		return nil
	}); err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.cache, s.expires = data, time.Now().Add(time.Minute)
	s.mu.Unlock()
	return data, nil
}

func (s *store) dataChanged() {
	s.mu.Lock()
	s.expires = time.Time{}
	s.mu.Unlock()
}

/* ---------- Perizinan ---------- */

// Urutannya harus sama dengan permitArgs dan recordTargets.
const permitColumns = `sektor, kategori_perizinan, nama_pengguna_layanan, nib, alamat, pemilik_pengurus,
	lokasi_usaha, luas_lahan_usaha, kbli, jenis_usaha, resiko, kapasitas, jenis_permohonan,
	nomor_permohonan, tanggal_permohonan, nomor_tanggal_permohonan_rekomendasi,
	nomor_tanggal_rekomendasi, nomor_izin, tanggal_izin, masa_berlaku, npwp, telepon, email,
	keterangan, jenis_dokumen, rencana_investasi`

var recordSelect = func() string {
	columns := strings.Split(permitColumns, ",")
	for i, c := range columns {
		columns[i] = "coalesce(" + strings.TrimSpace(c) + ", '')"
	}
	return "id, " + strings.Join(columns, ", ") +
		", coalesce(created_by, ''), coalesce(updated_by, ''), created_at, updated_at"
}()

func permitArgs(p *permit) []any {
	return []any{
		p.Sektor, p.Kategori, p.Nama, p.NIB, p.Alamat, p.Pemilik,
		p.LokasiUsaha, p.LuasLahan, p.KBLI, p.JenisUsaha, p.Resiko, p.Kapasitas, p.JenisPermohonan,
		p.NomorPermohonan, p.TanggalPermohonan, p.NomorPermohonanRekom,
		p.NomorRekom, p.NomorIzin, p.TanggalIzin, p.MasaBerlaku, p.NPWP, p.Telepon, p.Email,
		p.Keterangan, p.JenisDokumen, p.RencanaInvestasi,
	}
}

func recordTargets(r *record) []any {
	targets := []any{&r.ID}
	p := &r.permit
	targets = append(targets,
		&p.Sektor, &p.Kategori, &p.Nama, &p.NIB, &p.Alamat, &p.Pemilik,
		&p.LokasiUsaha, &p.LuasLahan, &p.KBLI, &p.JenisUsaha, &p.Resiko, &p.Kapasitas, &p.JenisPermohonan,
		&p.NomorPermohonan, &p.TanggalPermohonan, &p.NomorPermohonanRekom,
		&p.NomorRekom, &p.NomorIzin, &p.TanggalIzin, &p.MasaBerlaku, &p.NPWP, &p.Telepon, &p.Email,
		&p.Keterangan, &p.JenisDokumen, &p.RencanaInvestasi)
	return append(targets, &r.CreatedBy, &r.UpdatedBy, &r.CreatedAt, &r.UpdatedAt)
}

func scanRecord(row pgx.CollectableRow) (r record, err error) {
	err = row.Scan(recordTargets(&r)...)
	return r, err
}

const insertSQL = `INSERT INTO perizinan (` + permitColumns + `, created_by, updated_by)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18,
		$19, $20, $21, $22, $23, $24, $25, $26, $27, $28)
	RETURNING id`

func (s *store) insertPermit(ctx context.Context, p permit, username string) (id int, err error) {
	err = s.pool.QueryRow(ctx, insertSQL, append(permitArgs(&p), username, username)...).Scan(&id)
	if err == nil {
		s.dataChanged()
	}
	return id, err
}

// insertMany menyimpan semua baris dalam satu transaksi dan satu kali kirim:
// semuanya masuk atau tidak sama sekali.
func (s *store) insertMany(ctx context.Context, permits []permit, username string) error {
	batch := &pgx.Batch{}
	for i := range permits {
		batch.Queue(insertSQL, append(permitArgs(&permits[i]), username, username)...)
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return tx.SendBatch(ctx, batch).Close()
	})
	if err == nil {
		s.dataChanged()
	}
	return err
}

var errChanged = errors.New("data sudah diubah orang lain")

// version menandai isi sebuah data; berubah setiap kali datanya disimpan.
func (r record) version() string {
	if r.UpdatedAt == nil {
		return ""
	}
	return r.UpdatedAt.Format("2006-01-02 15:04:05.000000")
}

// updatePermit menyimpan perubahan dan mencatat nilai lama serta barunya di
// riwayat, dalam satu perintah. version kosong berarti tidak diperiksa.
// Hasilnya pgx.ErrNoRows bila datanya sudah tidak ada, atau errChanged bila
// orang lain menyimpan lebih dulu.
func (s *store) updatePermit(ctx context.Context, id int, p permit, username, version string) error {
	var updated int
	err := s.pool.QueryRow(ctx, `
		WITH lama AS (
			SELECT * FROM perizinan WHERE id = $28::int
				AND ($29::text = '' OR updated_at = nullif($29::text, '')::timestamp) FOR UPDATE
		), baru AS (
			UPDATE perizinan p SET (`+permitColumns+`) =
				($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18,
				 $19, $20, $21, $22, $23, $24, $25, $26),
				updated_by = $27::text, updated_at = CURRENT_TIMESTAMP
			FROM lama WHERE p.id = lama.id RETURNING p.*
		), catat AS (
			INSERT INTO perizinan_riwayat (perizinan_id, aksi, oleh, perubahan)
			SELECT baru.id, 'ubah', $27::text, beda.isi
			FROM baru JOIN lama ON lama.id = baru.id CROSS JOIN LATERAL (
				SELECT jsonb_object_agg(a.key, jsonb_build_array(a.value, b.value)) AS isi
				FROM jsonb_each_text(to_jsonb(lama)) a JOIN jsonb_each_text(to_jsonb(baru)) b ON a.key = b.key
				WHERE coalesce(a.value, '') <> coalesce(b.value, '') AND a.key NOT IN ('updated_at', 'updated_by')
			) beda WHERE beda.isi IS NOT NULL
		)
		SELECT count(*) FROM baru`, append(permitArgs(&p), username, id, version)...).Scan(&updated)
	if err != nil {
		return err
	}
	if updated == 0 {
		var exists bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM perizinan WHERE id = $1::int)`, id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return errChanged
		}
		return pgx.ErrNoRows
	}
	s.dataChanged()
	return nil
}

func (s *store) permitByID(ctx context.Context, id int) (record, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+recordSelect+` FROM perizinan WHERE id = $1`, id)
	if err != nil {
		return record{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanRecord)
}

func (f listFilter) where() (string, []any) {
	// Tanda % dan _ dari petugas dicari apa adanya.
	escape := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	like := func(text string) string {
		if text == "" {
			return ""
		}
		return "%" + escape.Replace(text) + "%"
	}
	return ` WHERE ($1 = '' OR sektor = $1) AND ($2 = '' OR kategori_perizinan = $2)
		AND ($3 = '' OR nama_pengguna_layanan ILIKE $3) AND ($4 = '' OR nib ILIKE $4)
		AND ($5 = '' OR nomor_izin ILIKE $5)
		AND ($6 = '' OR concat_ws(E'\n', nama_pengguna_layanan, nib, nomor_izin, nomor_permohonan,
			pemilik_pengurus, alamat, lokasi_usaha, jenis_usaha) ILIKE $6)`,
		[]any{f.Sektor, f.Kategori, like(f.Nama), like(f.NIB), like(f.Izin), like(f.Cari)}
}

func (s *store) countPermits(ctx context.Context, f listFilter) (total int, err error) {
	where, args := f.where()
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM perizinan`+where, args...).Scan(&total)
	return total, err
}

// permits mengambil data sesuai filter dan urutannya. limit 0 berarti semua.
func (s *store) permits(ctx context.Context, f listFilter, limit, offset int) ([]record, error) {
	where, args := f.where()
	query := `SELECT ` + recordSelect + ` FROM perizinan` + where + ` ORDER BY ` + f.order()
	if limit > 0 {
		query += ` LIMIT $7 OFFSET $8`
		args = append(args, limit, offset)
	}
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanRecord)
}
