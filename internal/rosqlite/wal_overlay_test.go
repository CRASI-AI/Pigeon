package rosqlite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// testWALBuilder writes SQLite WAL headers and frames with cumulative
// checksums. It is independent test scaffolding; production parsing lives in
// rosqlite.go.
type testWALBuilder struct {
	pageSize  int
	bigEndian bool
	salt1     uint32
	salt2     uint32
	data      []byte
	s0        uint32
	s1        uint32
}

func newTestWALBuilder(t *testing.T, pageSize int, bigEndian bool, salt1, salt2 uint32) *testWALBuilder {
	t.Helper()
	header := make([]byte, walHeaderSize)
	magic := uint32(walMagicChecksumLE)
	if bigEndian {
		magic = walMagicChecksumBE
	}
	binary.BigEndian.PutUint32(header[0:4], magic)
	binary.BigEndian.PutUint32(header[4:8], walFormatVersion)
	binary.BigEndian.PutUint32(header[8:12], uint32(pageSize))
	binary.BigEndian.PutUint32(header[16:20], salt1)
	binary.BigEndian.PutUint32(header[20:24], salt2)
	s0, s1 := walChecksum(header[:24], 0, 0, bigEndian)
	binary.BigEndian.PutUint32(header[24:28], s0)
	binary.BigEndian.PutUint32(header[28:32], s1)
	return &testWALBuilder{
		pageSize: pageSize, bigEndian: bigEndian, salt1: salt1, salt2: salt2,
		data: header, s0: s0, s1: s1,
	}
}

func (b *testWALBuilder) addFrame(t *testing.T, pgno, dbSize uint32, page []byte) {
	t.Helper()
	if len(page) != b.pageSize {
		t.Fatalf("frame page length = %d, want %d", len(page), b.pageSize)
	}
	header := make([]byte, walFrameHeaderSize)
	binary.BigEndian.PutUint32(header[0:4], pgno)
	binary.BigEndian.PutUint32(header[4:8], dbSize)
	binary.BigEndian.PutUint32(header[8:12], b.salt1)
	binary.BigEndian.PutUint32(header[12:16], b.salt2)
	c0, c1 := walChecksum(header[:8], b.s0, b.s1, b.bigEndian)
	c0, c1 = walChecksum(page, c0, c1, b.bigEndian)
	binary.BigEndian.PutUint32(header[16:20], c0)
	binary.BigEndian.PutUint32(header[20:24], c1)
	b.s0, b.s1 = c0, c1
	b.data = append(b.data, header...)
	b.data = append(b.data, page...)
}

func (b *testWALBuilder) clone() *testWALBuilder {
	return &testWALBuilder{
		pageSize: b.pageSize, bigEndian: b.bigEndian, salt1: b.salt1, salt2: b.salt2,
		data: append([]byte(nil), b.data...), s0: b.s0, s1: b.s1,
	}
}

func (b *testWALBuilder) bytes() []byte {
	return append([]byte(nil), b.data...)
}

func (b *testWALBuilder) frameCount() int {
	return (len(b.data) - walHeaderSize) / (walFrameHeaderSize + b.pageSize)
}

func (b *testWALBuilder) frameOffset(index int) int64 {
	return int64(walHeaderSize) + int64(index)*int64(walFrameHeaderSize+b.pageSize)
}

func testWALPage(size int, marker byte) []byte {
	page := make([]byte, size)
	for i := range page {
		page[i] = marker
	}
	return page
}

func readDBPages(t *testing.T, path string) (int, [][]byte) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture database %s: %v", path, err)
	}
	if len(raw) < sqliteHeaderSize {
		t.Fatalf("fixture database %s is too short", path)
	}
	pageSize := int(binary.BigEndian.Uint16(raw[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	if !validPageSize(int64(pageSize)) || len(raw)%pageSize != 0 {
		t.Fatalf("fixture database %s has invalid page size %d or length %d", path, pageSize, len(raw))
	}
	pages := make([][]byte, 0, len(raw)/pageSize)
	for off := 0; off < len(raw); off += pageSize {
		page := make([]byte, pageSize)
		copy(page, raw[off:off+pageSize])
		pages = append(pages, page)
	}
	return pageSize, pages
}

func addPagesAsCommit(t *testing.T, b *testWALBuilder, pages [][]byte) {
	t.Helper()
	for i, page := range pages {
		var dbSize uint32
		if i == len(pages)-1 {
			dbSize = uint32(len(pages))
		}
		b.addFrame(t, uint32(i+1), dbSize, page)
	}
}

func addPagesAsPending(t *testing.T, b *testWALBuilder, pages [][]byte) {
	t.Helper()
	for i, page := range pages {
		b.addFrame(t, uint32(i+1), 0, page)
	}
}

func writeWALOnlyFiles(t *testing.T, wal []byte) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "walonly.sqlite")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write empty main database: %v", err)
	}
	if err := os.WriteFile(path+"-wal", wal, 0o600); err != nil {
		t.Fatalf("write WAL file: %v", err)
	}
	return path
}

func TestOpenImmutableKeepsLastCommittedWALTransaction(t *testing.T) {
	dir := t.TempDir()
	pageSize := 4096
	fixtures := []struct {
		name  string
		title string
	}{
		{"a", "first committed"},
		{"b", "second committed"},
		{"c", "uncommitted third"},
	}
	pageSets := make([][][]byte, 0, len(fixtures))
	for _, f := range fixtures {
		path := filepath.Join(dir, f.name+".sqlite")
		writeWALFixtureDB(t, path, pageSize, f.title)
		ps, pages := readDBPages(t, path)
		if ps != pageSize {
			t.Fatalf("fixture %s page size = %d, want %d", f.name, ps, pageSize)
		}
		pageSets = append(pageSets, pages)
	}
	pagesA, pagesB, pagesC := pageSets[0], pageSets[1], pageSets[2]

	buildBase := func() *testWALBuilder {
		b := newTestWALBuilder(t, pageSize, false, 0x11223344, 0x55667788)
		addPagesAsCommit(t, b, pagesA)
		addPagesAsCommit(t, b, pagesB)
		return b
	}
	buildWithPendingC := func() *testWALBuilder {
		b := buildBase()
		addPagesAsPending(t, b, pagesC)
		return b
	}
	commitCPage := func(b *testWALBuilder) {
		b.addFrame(t, uint32(len(pagesC)+1), uint32(len(pagesC)+1), testWALPage(pageSize, 0xEE))
	}

	variants := []struct {
		name    string
		makeWAL func(t *testing.T) []byte
	}{
		{"valid uncommitted tail", func(t *testing.T) []byte {
			b := buildWithPendingC()
			return b.bytes()
		}},
		{"truncated tail", func(t *testing.T) []byte {
			b := buildWithPendingC()
			commitCPage(b)
			full := b.bytes()
			return full[:len(full)-1]
		}},
		{"wrong salt", func(t *testing.T) []byte {
			b := buildWithPendingC()
			commitCPage(b)
			wal := b.bytes()
			lastFrame := b.frameOffset(b.frameCount() - 1)
			binary.BigEndian.PutUint32(wal[lastFrame+8:lastFrame+12], b.salt1+1)
			return wal
		}},
		{"bad checksum", func(t *testing.T) []byte {
			b := buildWithPendingC()
			commitCPage(b)
			wal := b.bytes()
			lastFrame := b.frameOffset(b.frameCount() - 1)
			wal[lastFrame+walFrameHeaderSize+5] ^= 0xFF
			return wal
		}},
	}
	for _, variant := range variants {
		t.Run(variant.name, func(t *testing.T) {
			path := writeWALOnlyFiles(t, variant.makeWAL(t))
			reader, err := OpenImmutable(path)
			if err != nil {
				t.Fatalf("OpenImmutable: %v", err)
			}
			t.Cleanup(func() { reader.Close() })
			var title string
			if err := reader.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
				t.Fatalf("read last committed WAL row: %v", err)
			}
			if title != "second committed" {
				t.Fatalf("title = %q, want %q", title, "second committed")
			}
			var count int
			if err := reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&count); err != nil {
				t.Fatalf("count sessions: %v", err)
			}
			if count != 1 {
				t.Fatalf("session count = %d, want 1", count)
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil {
				t.Fatalf("list WAL-only directory: %v", err)
			}
			if len(entries) != 2 {
				names := make([]string, len(entries))
				for i, entry := range entries {
					names[i] = entry.Name()
				}
				t.Fatalf("WAL-only directory gained entries %v; want only main and WAL", names)
			}
		})
	}
}

func TestOpenImmutableReadsBothWALChecksumByteOrders(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.sqlite")
	writeWALFixtureDB(t, source, 4096, "checksum byte order")
	pageSize, pages := readDBPages(t, source)
	for _, tc := range []struct {
		name      string
		bigEndian bool
	}{
		{"little-endian words", false},
		{"big-endian words", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newTestWALBuilder(t, pageSize, tc.bigEndian, 0x01020304, 0x05060708)
			addPagesAsCommit(t, b, pages)
			path := writeWALOnlyFiles(t, b.bytes())
			reader, err := OpenImmutable(path)
			if err != nil {
				t.Fatalf("OpenImmutable: %v", err)
			}
			t.Cleanup(func() { reader.Close() })
			var title string
			if err := reader.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
				t.Fatalf("read WAL row: %v", err)
			}
			if title != "checksum byte order" {
				t.Fatalf("title = %q, want %q", title, "checksum byte order")
			}
		})
	}
}

func TestOpenImmutableDegradesOnUnusableWAL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fallback.sqlite")
	writeWALFixtureDB(t, path, 4096, "main only")
	check := func(t *testing.T) {
		t.Helper()
		reader, err := OpenImmutable(path)
		if err != nil {
			t.Fatalf("OpenImmutable: %v", err)
		}
		defer reader.Close()
		var title string
		if err := reader.QueryRow(`SELECT title FROM sessions WHERE id = 'ses_1'`).Scan(&title); err != nil {
			t.Fatalf("read main database with unusable WAL: %v", err)
		}
		if title != "main only" {
			t.Fatalf("title = %q, want %q", title, "main only")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("list fallback directory: %v", err)
		}
		if len(entries) != 2 {
			t.Fatalf("fallback directory has %d entries, want main plus WAL only", len(entries))
		}
	}

	t.Run("short WAL", func(t *testing.T) {
		if err := os.WriteFile(path+"-wal", []byte("short"), 0o600); err != nil {
			t.Fatalf("write short WAL: %v", err)
		}
		check(t)
	})
	t.Run("invalid WAL header", func(t *testing.T) {
		if err := os.WriteFile(path+"-wal", make([]byte, 64), 0o600); err != nil {
			t.Fatalf("write invalid WAL: %v", err)
		}
		check(t)
	})
	t.Run("WAL page size mismatch", func(t *testing.T) {
		b := newTestWALBuilder(t, 1024, false, 1, 2)
		b.addFrame(t, 1, 1, testWALPage(1024, 0x42))
		if err := os.WriteFile(path+"-wal", b.bytes(), 0o600); err != nil {
			t.Fatalf("write mismatched WAL: %v", err)
		}
		check(t)
	})
}

func TestParseWALHeader(t *testing.T) {
	validLE := newTestWALBuilder(t, 4096, false, 0x11223344, 0x55667788).bytes()[:walHeaderSize]
	header, ok := parseWALHeader(validLE)
	if !ok {
		t.Fatal("parseWALHeader rejected a valid little-endian header")
	}
	if header.pageSize != 4096 || header.bigEndian || header.salt1 != 0x11223344 || header.salt2 != 0x55667788 {
		t.Fatalf("unexpected little-endian header: %+v", header)
	}
	validBE := newTestWALBuilder(t, 4096, true, 0x11223344, 0x55667788).bytes()[:walHeaderSize]
	header, ok = parseWALHeader(validBE)
	if !ok {
		t.Fatal("parseWALHeader rejected a valid big-endian header")
	}
	if !header.bigEndian || header.pageSize != 4096 {
		t.Fatalf("unexpected big-endian header: %+v", header)
	}
	validLarge := newTestWALBuilder(t, 65536, true, 1, 2).bytes()[:walHeaderSize]
	if header, ok := parseWALHeader(validLarge); !ok || header.pageSize != 65536 {
		t.Fatalf("parseWALHeader 65536-byte page = %+v, ok=%v", header, ok)
	}

	// A checksum computed with the opposite input word order for the declared
	// magic must fail.
	wrongOrder := append([]byte(nil), validBE...)
	s0, s1 := walChecksum(wrongOrder[:24], 0, 0, false)
	binary.BigEndian.PutUint32(wrongOrder[24:28], s0)
	binary.BigEndian.PutUint32(wrongOrder[28:32], s1)
	if _, ok := parseWALHeader(wrongOrder); ok {
		t.Fatal("parseWALHeader accepted a checksum with the wrong input byte order")
	}
	// Stored checksums are always big-endian; storing the same values in
	// little-endian must fail.
	wrongStored := append([]byte(nil), validBE...)
	s0, s1 = walChecksum(wrongStored[:24], 0, 0, true)
	binary.LittleEndian.PutUint32(wrongStored[24:28], s0)
	binary.LittleEndian.PutUint32(wrongStored[28:32], s1)
	if _, ok := parseWALHeader(wrongStored); ok {
		t.Fatal("parseWALHeader accepted little-endian stored checksum values")
	}

	cases := []struct {
		name   string
		mutate func([]byte)
	}{
		{"bad magic", func(b []byte) { binary.BigEndian.PutUint32(b[0:4], 0) }},
		{"bad version", func(b []byte) { binary.BigEndian.PutUint32(b[4:8], walFormatVersion+1) }},
		{"page size too small", func(b []byte) { binary.BigEndian.PutUint32(b[8:12], 256) }},
		{"page size not a power of two", func(b []byte) { binary.BigEndian.PutUint32(b[8:12], 1000) }},
		{"page size too large", func(b []byte) { binary.BigEndian.PutUint32(b[8:12], 131072) }},
		{"bad stored checksum", func(b []byte) { b[31] ^= 1 }},
	}
	for _, c := range cases {
		raw := append([]byte(nil), validLE...)
		c.mutate(raw)
		if _, ok := parseWALHeader(raw); ok {
			t.Errorf("%s: parseWALHeader unexpectedly accepted the header", c.name)
		}
	}
	if _, ok := parseWALHeader(validLE[:walHeaderSize-1]); ok {
		t.Fatal("parseWALHeader accepted a short header")
	}
}

func TestWALChecksumKnownVectors(t *testing.T) {
	data := make([]byte, 24)
	for i := range data {
		data[i] = byte(i)
	}
	// Known answers computed independently from the SQLite checksum rules:
	// s0 += x0 + s1; s1 += x1 + s0, with x0/x1 read in the declared word order.
	cases := []struct {
		name      string
		bigEndian bool
		want0     uint32
		want1     uint32
	}{
		{"little-endian words", false, 0x898a8b8c, 0xedeeeff0},
		{"big-endian words", true, 0x657e97b0, 0xb1db042c},
	}
	for _, c := range cases {
		s0, s1 := walChecksum(data, 0x01020304, 0x05060708, c.bigEndian)
		if s0 != c.want0 || s1 != c.want1 {
			t.Errorf("%s: walChecksum = (%#x, %#x), want (%#x, %#x)", c.name, s0, s1, c.want0, c.want1)
		}
	}
}

func TestScanWALCommitsAndBounds(t *testing.T) {
	const pageSize = 1024
	b := newTestWALBuilder(t, pageSize, false, 7, 9)
	b.addFrame(t, 2, 0, testWALPage(pageSize, 0x22)) // pending
	b.addFrame(t, 3, 0, testWALPage(pageSize, 0x33)) // pending
	b.addFrame(t, 1, 4, testWALPage(pageSize, 0x44)) // commit pages 1-3
	b.addFrame(t, 5, 0, testWALPage(pageSize, 0x55)) // pending
	b.addFrame(t, 6, 5, testWALPage(pageSize, 0x66)) // commit page 5; page 6 out of bounds
	b.addFrame(t, 2, 3, testWALPage(pageSize, 0x77)) // commit page 2; shrink to 3 pages
	b.addFrame(t, 7, 0, testWALPage(pageSize, 0x88)) // pending at EOF

	dir := t.TempDir()
	path := filepath.Join(dir, "scan.wal")
	raw := b.bytes()
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write scan WAL: %v", err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open scan WAL: %v", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatalf("stat scan WAL: %v", err)
	}
	header, ok := parseWALHeader(raw[:walHeaderSize])
	if !ok {
		t.Fatal("failed to parse generated WAL header")
	}
	scan := scanWAL(f, info.Size(), header)
	if !scan.hasCommit || scan.committedPages != 3 {
		t.Fatalf("scan = hasCommit %v committedPages %d, want true 3", scan.hasCommit, scan.committedPages)
	}
	want := map[uint32]int64{
		1: b.frameOffset(2) + walFrameHeaderSize,
		2: b.frameOffset(5) + walFrameHeaderSize,
		3: b.frameOffset(1) + walFrameHeaderSize,
	}
	if len(scan.pages) != len(want) {
		t.Fatalf("page map length = %d, want %d: %v", len(scan.pages), len(want), scan.pages)
	}
	for page, offset := range want {
		got, ok := scan.pages[page]
		if !ok || got != offset {
			t.Errorf("page %d offset = %d (present %v), want %d", page, got, ok, offset)
		}
	}
	for _, absent := range []uint32{5, 6, 7} {
		if _, ok := scan.pages[absent]; ok {
			t.Errorf("page %d should not be in the committed map", absent)
		}
	}
}

func syntheticMainDB(pageSize, pages int, version byte, headerPages uint32) []byte {
	raw := make([]byte, pageSize*pages)
	for page := 0; page < pages; page++ {
		for i := 0; i < pageSize; i++ {
			raw[page*pageSize+i] = byte(0x10 + page)
		}
	}
	copy(raw[:16], sqliteHeaderMagic)
	storedPageSize := uint16(pageSize)
	if pageSize == 65536 {
		storedPageSize = 1
	}
	binary.BigEndian.PutUint16(raw[16:18], storedPageSize)
	raw[18], raw[19] = version, version
	binary.BigEndian.PutUint32(raw[28:32], headerPages)
	return raw
}

func syntheticWALPageOne(pageSize int, version byte, marker byte) []byte {
	page := testWALPage(pageSize, marker)
	copy(page[:16], sqliteHeaderMagic)
	storedPageSize := uint16(pageSize)
	if pageSize == 65536 {
		storedPageSize = 1
	}
	binary.BigEndian.PutUint16(page[16:18], storedPageSize)
	page[18], page[19] = version, version
	binary.BigEndian.PutUint32(page[28:32], 99)
	return page
}

func openOverlayFileForTest(t *testing.T, mainBytes, walBytes []byte) (*walOverlayFile, string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "overlay.sqlite")
	if err := os.WriteFile(path, mainBytes, 0o600); err != nil {
		t.Fatalf("write overlay main: %v", err)
	}
	if err := os.WriteFile(path+"-wal", walBytes, 0o600); err != nil {
		t.Fatalf("write overlay WAL: %v", err)
	}
	file, err := (walOverlayRootFS{}).Open(overlayPathKey(path))
	if err != nil {
		t.Fatalf("open overlay via root FS: %v", err)
	}
	overlay, ok := file.(*walOverlayFile)
	if !ok {
		file.Close()
		t.Fatalf("root FS returned %T, want *walOverlayFile", file)
	}
	t.Cleanup(func() { overlay.Close() })
	return overlay, path, path + "-wal"
}

func readAtExact(t *testing.T, f *walOverlayFile, offset, length int) []byte {
	t.Helper()
	buf := make([]byte, length)
	n, err := f.ReadAt(buf, int64(offset))
	if err != nil {
		t.Fatalf("ReadAt(%d, %d): %v", offset, length, err)
	}
	if n != length {
		t.Fatalf("ReadAt(%d, %d) read %d bytes, want %d", offset, length, n, length)
	}
	return buf
}

func TestWALOverlayFileHeaderAndReads(t *testing.T) {
	const pageSize = 1024
	t.Run("page one from WAL", func(t *testing.T) {
		mainBytes := syntheticMainDB(pageSize, 2, 2, 2)
		walPage := syntheticWALPageOne(pageSize, 2, 0xA1)
		b := newTestWALBuilder(t, pageSize, false, 0x11111111, 0x22222222)
		b.addFrame(t, 1, 0x01020304, walPage)
		walBytes := b.bytes()
		mainBefore := append([]byte(nil), mainBytes...)
		walBefore := append([]byte(nil), walBytes...)

		overlay, mainPath, walPath := openOverlayFileForTest(t, mainBytes, walBytes)
		if overlay.pageSize != pageSize {
			t.Fatalf("pageSize = %d, want %d", overlay.pageSize, pageSize)
		}
		if overlay.effectivePages != 0x01020304 {
			t.Fatalf("effectivePages = %#x, want 0x01020304", overlay.effectivePages)
		}
		if !overlay.patchPageOneVersion {
			t.Fatal("patchPageOneVersion = false, want true for a raw 2,2 header")
		}
		if got, want := overlay.logicalSize(), int64(0x01020304)*pageSize; got != want {
			t.Fatalf("logicalSize = %d, want %d", got, want)
		}
		info, err := overlay.Stat()
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if info.Size() != overlay.logicalSize() {
			t.Fatalf("Stat size = %d, want %d", info.Size(), overlay.logicalSize())
		}

		head := readAtExact(t, overlay, 0, 100)
		if string(head[:16]) != sqliteHeaderMagic {
			t.Fatalf("page one SQLite magic = %q", head[:16])
		}
		if got := binary.BigEndian.Uint16(head[16:18]); got != pageSize {
			t.Fatalf("page one page size = %d, want %d", got, pageSize)
		}
		if head[18] != 1 || head[19] != 1 {
			t.Fatalf("page one version bytes = %d,%d, want 1,1", head[18], head[19])
		}
		if !bytes.Equal(head[20:28], walPage[20:28]) {
			t.Fatalf("page one bytes 20..27 changed: got %x want %x", head[20:28], walPage[20:28])
		}
		if !bytes.Equal(head[28:32], []byte{0x01, 0x02, 0x03, 0x04}) {
			t.Fatalf("page one page count = %x, want 01020304", head[28:32])
		}
		if !bytes.Equal(head[32:], walPage[32:100]) {
			t.Fatal("page one bytes after the header were modified")
		}

		split := readAtExact(t, overlay, 17, 4)
		if split[0] != walPage[17] || split[1] != 1 || split[2] != 1 || split[3] != walPage[20] {
			t.Fatalf("ReadAt(17,4) = %x, want original bytes with version bytes 1,1", split)
		}
		split = readAtExact(t, overlay, 27, 6)
		if split[0] != walPage[27] || !bytes.Equal(split[1:5], []byte{1, 2, 3, 4}) || split[5] != walPage[32] {
			t.Fatalf("ReadAt(27,6) = %x, want original bytes with page count bytes 01020304", split)
		}
		expectedCountBytes := []byte{1, 2, 3, 4}
		for _, offset := range []int{18, 19, 28, 29, 30, 31} {
			got := readAtExact(t, overlay, offset, 1)[0]
			want := byte(1)
			if offset >= 28 {
				want = expectedCountBytes[offset-28]
			}
			if got != want {
				t.Errorf("single byte at offset %d = %d, want %d", offset, got, want)
			}
		}

		page2 := readAtExact(t, overlay, pageSize, 16)
		if !bytes.Equal(page2, mainBytes[pageSize:pageSize+16]) {
			t.Fatal("page two did not come from the main database")
		}
		cross := readAtExact(t, overlay, pageSize-8, 16)
		if !bytes.Equal(cross[:8], walPage[pageSize-8:]) || !bytes.Equal(cross[8:], mainBytes[pageSize:pageSize+8]) {
			t.Fatalf("ReadAt across page boundary = %x, want WAL page-one tail then main page-two head", cross)
		}
		zeroPage := readAtExact(t, overlay, 2*pageSize, 16)
		if !bytes.Equal(zeroPage, make([]byte, 16)) {
			t.Fatalf("page beyond main and WAL = %x, want zeros", zeroPage)
		}
		crossEnd := readAtExact(t, overlay, 2*pageSize-8, 16)
		if !bytes.Equal(crossEnd[:8], mainBytes[2*pageSize-8:2*pageSize]) || !bytes.Equal(crossEnd[8:], make([]byte, 8)) {
			t.Fatalf("ReadAt across main EOF = %x, want main tail then zero fill", crossEnd)
		}

		size := overlay.logicalSize()
		buf := make([]byte, 8)
		n, err := overlay.ReadAt(buf, size-4)
		if n != 4 || !errors.Is(err, io.EOF) {
			t.Fatalf("ReadAt across logical end = (%d, %v), want (4, EOF)", n, err)
		}
		n, err = overlay.ReadAt(buf, size-2)
		if n != 2 || !errors.Is(err, io.EOF) {
			t.Fatalf("ReadAt short tail = (%d, %v), want (2, EOF)", n, err)
		}
		n, err = overlay.ReadAt(buf, size)
		if n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("ReadAt at logical end = (%d, %v), want (0, EOF)", n, err)
		}
		n, err = overlay.ReadAt(nil, size)
		if n != 0 || err != nil {
			t.Fatalf("ReadAt empty buffer at logical end = (%d, %v), want (0, nil)", n, err)
		}
		if _, err := overlay.ReadAt(buf, -1); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("ReadAt negative offset err = %v, want os.ErrInvalid", err)
		}

		if pos, err := overlay.Seek(18, io.SeekStart); err != nil || pos != 18 {
			t.Fatalf("Seek start = (%d, %v), want (18, nil)", pos, err)
		}
		two := make([]byte, 2)
		if n, err := overlay.Read(two); err != nil || n != 2 {
			t.Fatalf("Read two bytes = (%d, %v), want (2, nil)", n, err)
		}
		if two[0] != 1 || two[1] != 1 {
			t.Fatalf("Read version bytes = %x, want 0101", two)
		}
		if pos, err := overlay.Seek(-2, io.SeekCurrent); err != nil || pos != 18 {
			t.Fatalf("Seek current = (%d, %v), want (18, nil)", pos, err)
		}
		if pos, err := overlay.Seek(-4, io.SeekEnd); err != nil || pos != size-4 {
			t.Fatalf("Seek end = (%d, %v), want (%d, nil)", pos, err, size-4)
		}
		if n, err := overlay.Read(buf); n != 4 || (err != nil && !errors.Is(err, io.EOF)) {
			t.Fatalf("Read at logical end = (%d, %v), want 4 bytes with EOF or nil", n, err)
		}
		posBefore, err := overlay.Seek(10, io.SeekStart)
		if err != nil {
			t.Fatalf("Seek before invalid seek: %v", err)
		}
		if _, err := overlay.Seek(-1, io.SeekStart); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("negative Seek err = %v, want os.ErrInvalid", err)
		}
		if posAfter, err := overlay.Seek(0, io.SeekCurrent); err != nil || posAfter != posBefore {
			t.Fatalf("position after rejected Seek = (%d, %v), want %d", posAfter, err, posBefore)
		}
		if _, err := overlay.Seek(0, 12345); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("invalid whence err = %v, want os.ErrInvalid", err)
		}

		gotMain, err := os.ReadFile(mainPath)
		if err != nil {
			t.Fatalf("read main after overlay reads: %v", err)
		}
		if !bytes.Equal(gotMain, mainBefore) {
			t.Fatal("overlay reads modified the main database bytes")
		}
		gotWAL, err := os.ReadFile(walPath)
		if err != nil {
			t.Fatalf("read WAL after overlay reads: %v", err)
		}
		if !bytes.Equal(gotWAL, walBefore) {
			t.Fatal("overlay reads modified the WAL bytes")
		}
		if raw := gotWAL[walHeaderSize+walFrameHeaderSize+18 : walHeaderSize+walFrameHeaderSize+20]; raw[0] != 2 || raw[1] != 2 {
			t.Fatalf("raw WAL page-one version changed to %x, want 0202", raw)
		}
	})

	t.Run("page one from main and initial page count fallback", func(t *testing.T) {
		mainBytes := syntheticMainDB(pageSize, 3, 2, 0)
		walBytes := newTestWALBuilder(t, pageSize, false, 1, 2).bytes()
		overlay, _, _ := openOverlayFileForTest(t, mainBytes, walBytes)
		if overlay.effectivePages != 3 {
			t.Fatalf("effectivePages = %d, want 3 from main file size fallback", overlay.effectivePages)
		}
		head := readAtExact(t, overlay, 0, 100)
		if head[18] != 1 || head[19] != 1 {
			t.Fatalf("page one version bytes = %d,%d, want 1,1", head[18], head[19])
		}
		if !bytes.Equal(head[28:32], []byte{0, 0, 0, 3}) {
			t.Fatalf("page one page count bytes = %x, want 00000003", head[28:32])
		}
		if got := overlay.logicalSize(); got != 3*pageSize {
			t.Fatalf("logicalSize = %d, want %d", got, 3*pageSize)
		}
	})

	t.Run("rollback-format page one stays unchanged", func(t *testing.T) {
		mainBytes := syntheticMainDB(pageSize, 2, 1, 2)
		walBytes := newTestWALBuilder(t, pageSize, false, 1, 2).bytes()
		overlay, _, _ := openOverlayFileForTest(t, mainBytes, walBytes)
		head := readAtExact(t, overlay, 0, 100)
		if head[18] != 1 || head[19] != 1 {
			t.Fatalf("page one version bytes = %d,%d, want unchanged 1,1", head[18], head[19])
		}
		if !bytes.Equal(head[28:32], []byte{0, 0, 0, 2}) {
			t.Fatalf("page one page count bytes = %x, want 00000002", head[28:32])
		}
	})

	t.Run("65536-byte page size", func(t *testing.T) {
		mainBytes := syntheticMainDB(65536, 1, 2, 1)
		walBytes := newTestWALBuilder(t, 65536, false, 1, 2).bytes()
		overlay, _, _ := openOverlayFileForTest(t, mainBytes, walBytes)
		if overlay.pageSize != 65536 || overlay.effectivePages != 1 {
			t.Fatalf("overlay = pageSize %d, pages %d; want 65536, 1", overlay.pageSize, overlay.effectivePages)
		}
		if got := overlay.logicalSize(); got != 65536 {
			t.Fatalf("logicalSize = %d, want 65536", got)
		}
		head := readAtExact(t, overlay, 0, 100)
		if head[18] != 1 || head[19] != 1 {
			t.Fatalf("page one version bytes = %d,%d, want 1,1", head[18], head[19])
		}
		if !bytes.Equal(head[28:32], []byte{0, 0, 0, 1}) {
			t.Fatalf("page one page count bytes = %x, want 00000001", head[28:32])
		}
	})
}

func TestWALOverlayFileCloseAndConcurrency(t *testing.T) {
	const pageSize = 1024
	mainBytes := syntheticMainDB(pageSize, 2, 2, 2)
	walPage := syntheticWALPageOne(pageSize, 2, 0xB1)
	b := newTestWALBuilder(t, pageSize, false, 3, 4)
	b.addFrame(t, 1, 2, walPage)
	walBytes := b.bytes()

	overlay, _, _ := openOverlayFileForTest(t, mainBytes, walBytes)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64)
			for i := 0; i < 200; i++ {
				n, err := overlay.ReadAt(buf, 0)
				if err != nil || n != len(buf) {
					t.Errorf("concurrent ReadAt = (%d, %v)", n, err)
					return
				}
				if buf[18] != 1 || buf[19] != 1 {
					t.Errorf("concurrent ReadAt version bytes = %d,%d", buf[18], buf[19])
					return
				}
			}
		}()
	}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 32)
			for i := 0; i < 200; i++ {
				if _, err := overlay.Seek(0, io.SeekStart); err != nil {
					t.Errorf("concurrent Seek: %v", err)
					return
				}
				if _, err := overlay.Read(buf); err != nil && !errors.Is(err, io.EOF) {
					t.Errorf("concurrent Read: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	if err := overlay.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := overlay.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := overlay.ReadAt(make([]byte, 4), 0); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("ReadAt after Close err = %v, want os.ErrClosed", err)
	}
	if _, err := overlay.Read(make([]byte, 4)); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Read after Close err = %v, want os.ErrClosed", err)
	}
	if _, err := overlay.Seek(0, io.SeekStart); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Seek after Close err = %v, want os.ErrClosed", err)
	}
	if _, err := overlay.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Stat after Close err = %v, want os.ErrClosed", err)
	}
	if _, err := overlay.main.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("main handle Stat after Close err = %v, want os.ErrClosed", err)
	}
	if _, err := overlay.wal.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("WAL handle Stat after Close err = %v, want os.ErrClosed", err)
	}

	// Closing while other goroutines read must be race free; in-flight reads
	// either succeed or report os.ErrClosed.
	second, _, _ := openOverlayFileForTest(t, mainBytes, walBytes)
	start := make(chan struct{})
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 32)
			<-start
			for i := 0; i < 300; i++ {
				_, err := second.ReadAt(buf, 0)
				if err != nil && !errors.Is(err, os.ErrClosed) {
					t.Errorf("ReadAt racing Close: %v", err)
					return
				}
			}
		}()
	}
	close(start)
	if err := second.Close(); err != nil {
		t.Errorf("Close racing reads: %v", err)
	}
	wg.Wait()
	if err := second.Close(); err != nil {
		t.Errorf("repeated Close after race: %v", err)
	}
}
