// Pembaca .xls (Excel 97 sampai 2003) secukupnya untuk import, hanya memakai
// pustaka standar. Berkas ini adalah wadah OLE2 yang berisi aliran rekaman BIFF8.
package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"
	"unicode/utf16"
)

const oleMagic = "\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1"

var le = binary.LittleEndian

const (
	oleFree     = 0xFFFFFFFA // id sektor di atas ini adalah penanda, bukan sektor
	maxXLSBytes = 40 << 20
)

/* ---------- Wadah OLE2 ---------- */

// oleStream mengambil isi aliran "Workbook" (atau "Book" pada Excel 5) dari wadah OLE2.
func oleStream(data []byte) ([]byte, error) {
	bad := fmt.Errorf("%w: .xls rusak", errBadWorkbook)
	if len(data) < 512 || string(data[:8]) != oleMagic {
		return nil, bad
	}
	shift := uint(le.Uint16(data[0x1E:]))
	miniShift := uint(le.Uint16(data[0x20:]))
	if (shift != 9 && shift != 12) || miniShift > 12 || miniShift == 0 {
		return nil, bad
	}
	sectorSize, miniSize := 1<<shift, 1<<miniShift
	dirStart := le.Uint32(data[0x30:])
	cutoff := le.Uint32(data[0x38:])
	miniFATStart := le.Uint32(data[0x3C:])
	difStart, difCount := le.Uint32(data[0x44:]), le.Uint32(data[0x48:])

	sector := func(id uint32) ([]byte, bool) {
		start := (int64(id) + 1) << shift
		if id >= oleFree || start+int64(sectorSize) > int64(len(data)) {
			return nil, false
		}
		return data[start : start+int64(sectorSize)], true
	}

	var fatIDs []uint32
	for i := range 109 {
		if id := le.Uint32(data[0x4C+4*i:]); id < oleFree {
			fatIDs = append(fatIDs, id)
		}
	}
	for next, n := difStart, uint32(0); n < difCount && next < oleFree; n++ {
		sec, ok := sector(next)
		if !ok {
			return nil, bad
		}
		for i := 0; i < sectorSize/4-1; i++ {
			if id := le.Uint32(sec[4*i:]); id < oleFree {
				fatIDs = append(fatIDs, id)
			}
		}
		next = le.Uint32(sec[sectorSize-4:])
	}
	var fat []uint32
	for _, id := range fatIDs {
		sec, ok := sector(id)
		if !ok {
			return nil, bad
		}
		for i := 0; i < sectorSize/4; i++ {
			fat = append(fat, le.Uint32(sec[4*i:]))
		}
	}

	chain := func(table []uint32, start uint32, read func(uint32) ([]byte, bool)) ([]byte, error) {
		var out []byte
		for id, steps := start, 0; id < oleFree; steps++ {
			chunk, ok := read(id)
			if !ok || steps > len(table) || int(id) >= len(table) || len(out) > maxXLSBytes {
				return nil, bad
			}
			out = append(out, chunk...)
			id = table[id]
		}
		return out, nil
	}

	directory, err := chain(fat, dirStart, sector)
	if err != nil {
		return nil, err
	}
	var rootStart, rootSize, start, size uint32
	found := false
	for i := 0; i+128 <= len(directory); i += 128 {
		entry := directory[i : i+128]
		kind := entry[0x42]
		nameLen := int(le.Uint16(entry[0x40:]))
		if nameLen < 2 || nameLen > 64 {
			continue
		}
		units := make([]uint16, nameLen/2-1)
		for j := range units {
			units[j] = le.Uint16(entry[2*j:])
		}
		name := string(utf16.Decode(units))
		switch {
		case kind == 5:
			rootStart, rootSize = le.Uint32(entry[0x74:]), le.Uint32(entry[0x78:])
		case kind == 2 && (name == "Workbook" || name == "Book") && !found:
			start, size, found = le.Uint32(entry[0x74:]), le.Uint32(entry[0x78:]), true
		}
	}
	if !found || size > maxXLSBytes {
		return nil, fmt.Errorf("%w: aliran Workbook tidak ada", errBadWorkbook)
	}

	if size >= cutoff {
		stream, err := chain(fat, start, sector)
		if err != nil || len(stream) < int(size) {
			return nil, bad
		}
		return stream[:size], nil
	}

	// Aliran kecil disimpan di dalam aliran induk, dalam sektor 64 byte.
	container, err := chain(fat, rootStart, sector)
	if err != nil || int(rootSize) > len(container) {
		return nil, bad
	}
	container = container[:rootSize]
	miniData, err := chain(fat, miniFATStart, sector)
	if err != nil {
		return nil, bad
	}
	miniFAT := make([]uint32, len(miniData)/4)
	for i := range miniFAT {
		miniFAT[i] = le.Uint32(miniData[4*i:])
	}
	stream, err := chain(miniFAT, start, func(id uint32) ([]byte, bool) {
		from := int64(id) * int64(miniSize)
		if id >= oleFree || from+int64(miniSize) > int64(len(container)) {
			return nil, false
		}
		return container[from : from+int64(miniSize)], true
	})
	if err != nil || len(stream) < int(size) {
		return nil, bad
	}
	return stream[:size], nil
}

/* ---------- Rekaman BIFF8 ---------- */

const (
	recEOF       = 0x000A
	recBOF       = 0x0809
	recContinue  = 0x003C
	recSST       = 0x00FC
	recLabelSST  = 0x00FD
	recLabel     = 0x0204
	recNumber    = 0x0203
	recRK        = 0x027E
	recMulRK     = 0x00BD
	recFormula   = 0x0006
	recString    = 0x0207
	recBoolErr   = 0x0205
	recBoundSht  = 0x0085
	recXF        = 0x00E0
	recFormat    = 0x041E
	recDateMode  = 0x0022
	recFilePass  = 0x002F
	biff8Version = 0x0600
)

type biffRecord struct {
	id   uint16
	data []byte
}

// biffRecords membaca rekaman satu per satu mulai dari pos.
func biffRecords(stream []byte, pos int) func() (biffRecord, bool) {
	return func() (biffRecord, bool) {
		if pos+4 > len(stream) {
			return biffRecord{}, false
		}
		id, size := le.Uint16(stream[pos:]), int(le.Uint16(stream[pos+2:]))
		if pos+4+size > len(stream) {
			return biffRecord{}, false
		}
		rec := biffRecord{id, stream[pos+4 : pos+4+size]}
		pos += 4 + size
		return rec, true
	}
}

// chunkReader membaca string SST yang bisa terpotong di batas rekaman CONTINUE.
type chunkReader struct {
	chunks [][]byte
	index  int
	pos    int
}

func (c *chunkReader) left() int {
	if c.index >= len(c.chunks) {
		return 0
	}
	return len(c.chunks[c.index]) - c.pos
}

func (c *chunkReader) byte() (byte, bool) {
	for c.left() == 0 {
		if c.index+1 >= len(c.chunks) {
			return 0, false
		}
		c.index++
		c.pos = 0
	}
	b := c.chunks[c.index][c.pos]
	c.pos++
	return b, true
}

func (c *chunkReader) u16() (int, bool) {
	lo, ok1 := c.byte()
	hi, ok2 := c.byte()
	return int(lo) | int(hi)<<8, ok1 && ok2
}

func (c *chunkReader) u32() (int, bool) {
	a, ok1 := c.u16()
	b, ok2 := c.u16()
	return a | b<<16, ok1 && ok2
}

func (c *chunkReader) skip(n int) bool {
	for n > 0 {
		if c.left() == 0 {
			if _, ok := c.byte(); !ok {
				return false
			}
			c.pos-- // byte() sudah memindahkan ke rekaman berikutnya
		}
		step := min(n, c.left())
		c.pos += step
		n -= step
	}
	return true
}

func (c *chunkReader) text(chars int, wide bool) (string, bool) {
	var units []uint16
	for chars > 0 {
		if c.left() == 0 {
			// Rekaman lanjutan dibuka dengan satu byte penanda lebar karakter.
			if c.index+1 >= len(c.chunks) {
				return "", false
			}
			c.index++
			c.pos = 0
			flag, ok := c.byte()
			if !ok {
				return "", false
			}
			wide = flag&1 == 1
			continue
		}
		if wide {
			if c.left() < 2 {
				return "", false
			}
			units = append(units, le.Uint16(c.chunks[c.index][c.pos:]))
			c.pos += 2
		} else {
			units = append(units, uint16(c.chunks[c.index][c.pos]))
			c.pos++
		}
		chars--
	}
	return string(utf16.Decode(units)), true
}

// unicodeString membaca satu string BIFF8 (jumlah karakter, penanda, isi).
func (c *chunkReader) unicodeString() (string, bool) {
	chars, ok := c.u16()
	flags, ok2 := c.byte()
	if !ok || !ok2 {
		return "", false
	}
	runs, extra := 0, 0
	if flags&0x08 != 0 {
		if runs, ok = c.u16(); !ok {
			return "", false
		}
	}
	if flags&0x04 != 0 {
		if extra, ok = c.u32(); !ok {
			return "", false
		}
	}
	value, ok := c.text(chars, flags&1 == 1)
	if !ok || !c.skip(runs*4+extra) {
		return "", false
	}
	return value, true
}

func unicodeFrom(data []byte) string {
	value, _ := (&chunkReader{chunks: [][]byte{data}}).unicodeString()
	return value
}

func decodeRK(rk uint32) float64 {
	var v float64
	if rk&2 != 0 {
		v = float64(int32(rk) >> 2)
	} else {
		v = math.Float64frombits(uint64(rk&0xFFFFFFFC) << 32)
	}
	if rk&1 != 0 {
		v /= 100
	}
	return v
}

/* ---------- Buku kerja .xls ---------- */

type legacyBook struct {
	stream   []byte
	offsets  map[string]int
	shared   []string
	dates    []bool // per indeks XF: apakah formatnya tanggal
	date1904 bool
}

func openXLS(data []byte) (*workbook, error) {
	stream, err := oleStream(data)
	if err != nil {
		return nil, err
	}
	book := &legacyBook{stream: stream, offsets: map[string]int{}}
	w := &workbook{legacy: book}

	// Bagian pembuka (globals) dibaca sekaligus supaya rekaman CONTINUE milik SST mudah digabung.
	var records []biffRecord
	next := biffRecords(stream, 0)
	for depth := 0; ; {
		rec, ok := next()
		if !ok {
			break
		}
		records = append(records, rec)
		if rec.id == recBOF {
			depth++
		}
		if rec.id == recEOF {
			depth--
			if depth <= 0 {
				break
			}
		}
	}

	custom := map[int]bool{}
	var xfFormats []int
	for i := 0; i < len(records); i++ {
		rec := records[i]
		switch rec.id {
		case recBOF:
			if len(rec.data) < 4 || le.Uint16(rec.data) != biff8Version {
				return nil, fmt.Errorf("%w: format .xls terlalu lama, simpan ulang sebagai .xlsx", errBadWorkbook)
			}
		case recFilePass:
			return nil, errors.New("berkas Excel diberi password; buka dulu lalu simpan tanpa password")
		case recDateMode:
			book.date1904 = len(rec.data) >= 2 && le.Uint16(rec.data) == 1
		case recFormat:
			if len(rec.data) > 2 {
				custom[int(le.Uint16(rec.data))] = isDateFormat(unicodeFrom(rec.data[2:]))
			}
		case recXF:
			if len(rec.data) >= 4 {
				xfFormats = append(xfFormats, int(le.Uint16(rec.data[2:])))
			}
		case recSST:
			chunks := [][]byte{rec.data}
			for i+1 < len(records) && records[i+1].id == recContinue {
				i++
				chunks = append(chunks, records[i].data)
			}
			book.shared = readSST(chunks)
		case recBoundSht:
			if len(rec.data) < 8 || rec.data[5] != 0 { // hanya lembar kerja biasa
				continue
			}
			reader := &chunkReader{chunks: [][]byte{rec.data[8:]}}
			name, ok := reader.text(int(rec.data[6]), rec.data[7]&1 == 1)
			if !ok {
				continue
			}
			w.Sheets = append(w.Sheets, name)
			book.offsets[name] = int(le.Uint32(rec.data))
		}
	}
	if len(w.Sheets) == 0 {
		return nil, fmt.Errorf("%w: tidak ada lembar kerja", errBadWorkbook)
	}
	for _, id := range xfFormats {
		book.dates = append(book.dates, isBuiltinDateFormat(id) || custom[id])
	}
	return w, nil
}

func readSST(chunks [][]byte) []string {
	reader := &chunkReader{chunks: chunks}
	if _, ok := reader.u32(); !ok { // jumlah total
		return nil
	}
	unique, ok := reader.u32()
	if !ok {
		return nil
	}
	out := make([]string, 0, min(unique, 1<<20))
	for range unique {
		value, ok := reader.unicodeString()
		if !ok {
			break
		}
		out = append(out, value)
	}
	return out
}

func (b *legacyBook) number(n float64, xf int) string {
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return ""
	}
	if xf >= 0 && xf < len(b.dates) && b.dates[xf] && n > 0 && n < 3_000_000 {
		base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
		if b.date1904 {
			base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		return base.AddDate(0, 0, int(n)).Format(time.DateOnly)
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

func (b *legacyBook) rows(sheet string) ([][]string, error) {
	offset, ok := b.offsets[sheet]
	if !ok || offset < 0 || offset >= len(b.stream) {
		return nil, fmt.Errorf("sheet %q tidak ada", sheet)
	}
	var out [][]string
	put := func(row, col int, value string) error {
		if row >= maxRows {
			return fmt.Errorf("sheet lebih dari %d baris", maxRows)
		}
		if col < 0 || col >= maxColumns {
			return nil
		}
		for len(out) <= row {
			out = append(out, nil)
		}
		for len(out[row]) <= col {
			out[row] = append(out[row], "")
		}
		out[row][col] = value
		return nil
	}

	next := biffRecords(b.stream, offset)
	depth := 0
	pendingRow, pendingCol := -1, -1 // sel rumus yang hasilnya menyusul di rekaman STRING
	for {
		rec, ok := next()
		if !ok {
			break
		}
		d := rec.data
		var err error
		switch rec.id {
		case recBOF:
			depth++
		case recEOF:
			depth--
		case recLabelSST:
			if len(d) >= 10 {
				if i := int(le.Uint32(d[6:])); i < len(b.shared) {
					err = put(int(le.Uint16(d)), int(le.Uint16(d[2:])), b.shared[i])
				}
			}
		case recLabel:
			if len(d) >= 8 {
				err = put(int(le.Uint16(d)), int(le.Uint16(d[2:])), unicodeFrom(d[6:]))
			}
		case recNumber:
			if len(d) >= 14 {
				n := math.Float64frombits(le.Uint64(d[6:]))
				err = put(int(le.Uint16(d)), int(le.Uint16(d[2:])), b.number(n, int(le.Uint16(d[4:]))))
			}
		case recRK:
			if len(d) >= 10 {
				n := decodeRK(le.Uint32(d[6:]))
				err = put(int(le.Uint16(d)), int(le.Uint16(d[2:])), b.number(n, int(le.Uint16(d[4:]))))
			}
		case recMulRK:
			if len(d) >= 6 {
				row, first := int(le.Uint16(d)), int(le.Uint16(d[2:]))
				for i := 4; i+6 <= len(d)-2 && err == nil; i += 6 {
					n := decodeRK(le.Uint32(d[i+2:]))
					err = put(row, first+(i-4)/6, b.number(n, int(le.Uint16(d[i:]))))
				}
			}
		case recFormula:
			if len(d) >= 14 {
				row, col, xf := int(le.Uint16(d)), int(le.Uint16(d[2:])), int(le.Uint16(d[4:]))
				if d[12] == 0xFF && d[13] == 0xFF { // hasil bukan angka
					switch d[6] {
					case 0: // teks, ada di rekaman STRING berikutnya
						pendingRow, pendingCol = row, col
					case 1:
						value := "FALSE"
						if d[8] != 0 {
							value = "TRUE"
						}
						err = put(row, col, value)
					}
				} else {
					err = put(row, col, b.number(math.Float64frombits(le.Uint64(d[6:])), xf))
				}
			}
		case recString:
			if pendingRow >= 0 {
				err = put(pendingRow, pendingCol, unicodeFrom(d))
				pendingRow, pendingCol = -1, -1
			}
		case recBoolErr:
			if len(d) >= 8 && d[7] == 0 {
				value := "FALSE"
				if d[6] != 0 {
					value = "TRUE"
				}
				err = put(int(le.Uint16(d)), int(le.Uint16(d[2:])), value)
			}
		}
		if err != nil {
			return nil, err
		}
		if depth <= 0 && rec.id == recEOF {
			break
		}
	}
	return out, nil
}
