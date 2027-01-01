// Package rosqlite is the single read-only SQLite opener shared by Pigeon's
// observer and discovery code. It deliberately exposes exactly one symbol:
// callers cannot request a writable connection, supply their own DSN, or pick
// another driver. The DSN pins both read-only mode and SQLite's immutable flag
// so observing an external store never mutates it.
//
// SQLite in WAL mode keeps committed pages in a sibling "-wal" file until a
// checkpoint moves them into the main database. The shared opener exposes a
// process-wide read-only VFS that exposes those committed frames over the main
// file in a read-only view, so a reader sees current data while the writer is
// still open and without creating a WAL index or changing either file on disk.
package rosqlite

import (
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
	"modernc.org/sqlite/vfs"
)

const (
	sqliteHeaderSize   = 100
	sqliteHeaderMagic  = "SQLite format 3\x00"
	walHeaderSize      = 32
	walFrameHeaderSize = 24
	walFormatVersion   = 3007000
	walMagicChecksumLE = 0x377f0682
	walMagicChecksumBE = 0x377f0683
)

var (
	overlayVFSOnce sync.Once
	overlayVFSName string
	overlayVFSErr  error
)

// OpenImmutable opens path as an immutable, read-only SQLite database. When a
// committed WAL sits next to the database, its pages are exposed through the
// shared overlay VFS; an absent or unusable WAL degrades to the plain file.
func OpenImmutable(path string) (*sql.DB, error) {
	vfsName, err := overlayVFS()
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	abs = filepath.Clean(abs)
	base := (&url.URL{
		Scheme: "file", Opaque: overlayPathKey(abs), RawQuery: "mode=ro&immutable=1",
	}).String()
	dsn := base + "&vfs=" + vfsName
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

// overlayVFS registers the process-wide read-only overlay VFS exactly once.
// The registration lives for the lifetime of the process and is never closed.
func overlayVFS() (string, error) {
	overlayVFSOnce.Do(func() {
		overlayVFSName, _, overlayVFSErr = vfs.New(walOverlayRootFS{})
	})
	return overlayVFSName, overlayVFSErr
}

// overlayPathKey hex-encodes an absolute path into one fs.ValidPath element.
// Hex digits cannot contain a path separator or a dot, so the key is always a
// single, local path name that the VFS can resolve without traversal.
func overlayPathKey(abs string) string {
	return hex.EncodeToString([]byte(abs))
}

// decodeOverlayPathKey reverses overlayPathKey and fails closed unless the
// name is a canonical lowercase hex encoding of a clean absolute path.
func decodeOverlayPathKey(name string) (string, bool) {
	if !fs.ValidPath(name) {
		return "", false
	}
	raw, err := hex.DecodeString(name)
	if err != nil || len(raw) == 0 {
		return "", false
	}
	if hex.EncodeToString(raw) != name {
		return "", false
	}
	abs := string(raw)
	if !filepath.IsAbs(abs) || filepath.Clean(abs) != abs {
		return "", false
	}
	if abs == string(filepath.Separator) {
		return "", false
	}
	return abs, true
}

type walOverlayRootFS struct{}

// Open resolves one hex-encoded database path. It opens the main file and its
// optional WAL read-only, parses the committed WAL frames, and returns either
// the plain main file or the in-memory overlay. It never creates a sidecar.
func (walOverlayRootFS) Open(name string) (fs.File, error) {
	abs, ok := decodeOverlayPathKey(name)
	if !ok {
		return nil, fs.ErrInvalid
	}
	mainFile, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	info, err := mainFile.Stat()
	if err != nil {
		mainFile.Close()
		return nil, err
	}
	mainSize := info.Size()

	walFile, walSize, wal := openSidecarWAL(abs)
	if walFile == nil {
		return mainFile, nil
	}

	var mainHeader [sqliteHeaderSize]byte
	mainHeaderValid := false
	mainPageSize := int64(0)
	mainPages := uint32(0)
	if mainSize >= sqliteHeaderSize {
		if n, err := mainFile.ReadAt(mainHeader[:], 0); err == nil && n == sqliteHeaderSize {
			mainPageSize, mainPages, mainHeaderValid = parseSQLiteHeader(mainHeader[:])
		}
	}

	overlayActive := false
	effectivePages := uint32(0)
	if mainHeaderValid {
		if mainPageSize == wal.pageSize {
			overlayActive = true
			effectivePages = mainPages
			if effectivePages == 0 {
				effectivePages = uint32(mainSize / wal.pageSize)
			}
		}
	} else if mainSize < sqliteHeaderSize {
		// The main file is empty or shorter than a SQLite header; the WAL may
		// already carry the first committed pages of a new database.
		overlayActive = true
		effectivePages = uint32(mainSize / wal.pageSize)
	}

	if !overlayActive {
		walFile.Close()
		return mainFile, nil
	}

	scan := scanWAL(walFile, walSize, wal)
	if scan.hasCommit {
		effectivePages = scan.committedPages
	}
	f := &walOverlayFile{
		main:           mainFile,
		wal:            walFile,
		pageSize:       wal.pageSize,
		effectivePages: effectivePages,
		pageOffsets:    scan.pages,
	}
	f.patchPageOneVersion = f.pageOneIsWALFormat()
	return f, nil
}

// openSidecarWAL opens "<abs>-wal" read-only. Any absence, short file, read
// failure, or invalid header closes the handle and reports no WAL, which
// degrades the view to the main file alone.
func openSidecarWAL(abs string) (*os.File, int64, walHeader) {
	f, err := os.Open(abs + "-wal")
	if err != nil {
		return nil, 0, walHeader{}
	}
	info, err := f.Stat()
	if err != nil || info.Size() < walHeaderSize {
		f.Close()
		return nil, 0, walHeader{}
	}
	var raw [walHeaderSize]byte
	if n, err := f.ReadAt(raw[:], 0); err != nil || n != walHeaderSize {
		f.Close()
		return nil, 0, walHeader{}
	}
	header, ok := parseWALHeader(raw[:])
	if !ok {
		f.Close()
		return nil, 0, walHeader{}
	}
	return f, info.Size(), header
}

func validPageSize(size int64) bool {
	return size >= 512 && size <= 65536 && size&(size-1) == 0
}

type walHeader struct {
	pageSize  int64
	bigEndian bool
	salt1     uint32
	salt2     uint32
	s0        uint32
	s1        uint32
}

// parseWALHeader validates the 32-byte WAL header. The magic selects whether
// input words for the checksum are read little-endian or big-endian; stored
// checksum values are always big-endian.
func parseWALHeader(raw []byte) (walHeader, bool) {
	if len(raw) < walHeaderSize {
		return walHeader{}, false
	}
	magic := binary.BigEndian.Uint32(raw[0:4])
	bigEndian := false
	switch magic {
	case walMagicChecksumLE:
		bigEndian = false
	case walMagicChecksumBE:
		bigEndian = true
	default:
		return walHeader{}, false
	}
	if binary.BigEndian.Uint32(raw[4:8]) != walFormatVersion {
		return walHeader{}, false
	}
	pageSize := int64(binary.BigEndian.Uint32(raw[8:12]))
	if !validPageSize(pageSize) {
		return walHeader{}, false
	}
	salt1 := binary.BigEndian.Uint32(raw[16:20])
	salt2 := binary.BigEndian.Uint32(raw[20:24])
	s0, s1 := walChecksum(raw[:24], 0, 0, bigEndian)
	if s0 != binary.BigEndian.Uint32(raw[24:28]) || s1 != binary.BigEndian.Uint32(raw[28:32]) {
		return walHeader{}, false
	}
	return walHeader{
		pageSize: pageSize, bigEndian: bigEndian, salt1: salt1, salt2: salt2, s0: s0, s1: s1,
	}, true
}

// walChecksum runs the SQLite WAL checksum over complete 8-byte blocks.
func walChecksum(data []byte, s0, s1 uint32, bigEndian bool) (uint32, uint32) {
	for i := 0; i+8 <= len(data); i += 8 {
		var x0, x1 uint32
		if bigEndian {
			x0 = binary.BigEndian.Uint32(data[i : i+4])
			x1 = binary.BigEndian.Uint32(data[i+4 : i+8])
		} else {
			x0 = binary.LittleEndian.Uint32(data[i : i+4])
			x1 = binary.LittleEndian.Uint32(data[i+4 : i+8])
		}
		s0 += x0 + s1
		s1 += x1 + s0
	}
	return s0, s1
}

// parseSQLiteHeader returns the page size and page count from a valid main
// database header. A stored page size of 1 means 65536 bytes.
func parseSQLiteHeader(raw []byte) (int64, uint32, bool) {
	if len(raw) < sqliteHeaderSize || string(raw[:16]) != sqliteHeaderMagic {
		return 0, 0, false
	}
	rawPageSize := binary.BigEndian.Uint16(raw[16:18])
	pageSize := int64(rawPageSize)
	if rawPageSize == 1 {
		pageSize = 65536
	}
	if !validPageSize(pageSize) {
		return 0, 0, false
	}
	return pageSize, binary.BigEndian.Uint32(raw[28:32]), true
}

type walFrameRef struct {
	pgno       uint32
	dataOffset int64
}

type walScan struct {
	pages          map[uint32]int64
	committedPages uint32
	hasCommit      bool
}

// scanWAL walks complete frames in order. Uncommitted frames stay in a
// pending list until a frame with a nonzero database size commits them. Any
// salt mismatch, checksum mismatch, truncation, or zero page number stops the
// scan and leaves the last committed view in place.
func scanWAL(f *os.File, size int64, header walHeader) walScan {
	result := walScan{pages: map[uint32]int64{}}
	frameSize := int64(walFrameHeaderSize) + header.pageSize
	body := make([]byte, int(header.pageSize))
	var frameHeader [walFrameHeaderSize]byte
	pending := make([]walFrameRef, 0)
	s0, s1 := header.s0, header.s1
	offset := int64(walHeaderSize)

	for {
		if offset > size || size-offset < frameSize {
			break
		}
		if _, err := f.ReadAt(frameHeader[:], offset); err != nil {
			break
		}
		pgno := binary.BigEndian.Uint32(frameHeader[0:4])
		dbSizeAfterCommit := binary.BigEndian.Uint32(frameHeader[4:8])
		salt1 := binary.BigEndian.Uint32(frameHeader[8:12])
		salt2 := binary.BigEndian.Uint32(frameHeader[12:16])
		cksum1 := binary.BigEndian.Uint32(frameHeader[16:20])
		cksum2 := binary.BigEndian.Uint32(frameHeader[20:24])
		if pgno == 0 || salt1 != header.salt1 || salt2 != header.salt2 {
			break
		}
		if _, err := f.ReadAt(body, offset+int64(walFrameHeaderSize)); err != nil {
			break
		}
		c0, c1 := walChecksum(frameHeader[:8], s0, s1, header.bigEndian)
		c0, c1 = walChecksum(body, c0, c1, header.bigEndian)
		if c0 != cksum1 || c1 != cksum2 {
			break
		}
		s0, s1 = c0, c1
		frame := walFrameRef{pgno: pgno, dataOffset: offset + int64(walFrameHeaderSize)}
		if dbSizeAfterCommit == 0 {
			pending = append(pending, frame)
		} else {
			for i := range pending {
				if pending[i].pgno <= dbSizeAfterCommit {
					result.pages[pending[i].pgno] = pending[i].dataOffset
				}
			}
			if pgno <= dbSizeAfterCommit {
				result.pages[pgno] = frame.dataOffset
			}
			for page := range result.pages {
				if page > dbSizeAfterCommit {
					delete(result.pages, page)
				}
			}
			result.committedPages = dbSizeAfterCommit
			result.hasCommit = true
			pending = pending[:0]
		}
		offset += frameSize
	}
	return result
}

type walOverlayFile struct {
	main *os.File
	wal  *os.File

	pageSize            int64
	effectivePages      uint32
	pageOffsets         map[uint32]int64
	patchPageOneVersion bool

	mu     sync.RWMutex
	pos    int64
	closed bool
}

type walOverlayFileInfo struct {
	fs.FileInfo
	size int64
}

func (i walOverlayFileInfo) Size() int64 {
	return i.size
}

func (f *walOverlayFile) logicalSize() int64 {
	return int64(f.effectivePages) * f.pageSize
}

// pageOneIsWALFormat inspects the raw page-one source before any virtual
// header correction. Only a raw write/read version pair of 2,2 needs the
// buffer-local downgrade to 1,1 that keeps SQLite from looking for WAL sidecars.
func (f *walOverlayFile) pageOneIsWALFormat() bool {
	var version [2]byte
	var err error
	if offset, ok := f.pageOffsets[1]; ok {
		_, err = f.wal.ReadAt(version[:], offset+18)
	} else {
		_, err = f.main.ReadAt(version[:], 18)
	}
	return err == nil && version[0] == 2 && version[1] == 2
}

// patchPageOne corrects the first 100 bytes of page one in the caller's buffer
// only. It uses the request's page offset, so any read range is handled
// without caching or altering an internal or on-disk page.
func (f *walOverlayFile) patchPageOne(buf []byte, within int64) {
	pages := f.effectivePages
	for i := range buf {
		pos := within + int64(i)
		if pos >= sqliteHeaderSize {
			break
		}
		if f.patchPageOneVersion && (pos == 18 || pos == 19) {
			buf[i] = 1
			continue
		}
		if pos >= 28 && pos <= 31 {
			buf[i] = byte(pages >> uint(8*(31-pos)))
		}
	}
}

// readAtLocked serves reads from the selected page source. Logical bytes past
// the physical end of the main file are zero-filled, but only up to the
// logical size of the overlay.
func (f *walOverlayFile) readAtLocked(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	size := f.logicalSize()
	if off >= size {
		return 0, io.EOF
	}
	want := int64(len(p))
	if want > size-off {
		want = size - off
	}
	var total int64
	for total < want {
		current := off + total
		pageIndex := current / f.pageSize
		within := current % f.pageSize
		chunk := f.pageSize - within
		if chunk > want-total {
			chunk = want - total
		}
		dst := p[total : total+chunk]
		pageNo := uint32(pageIndex) + 1
		if dataOffset, ok := f.pageOffsets[pageNo]; ok {
			n, err := f.wal.ReadAt(dst, dataOffset+within)
			if pageNo == 1 && n > 0 {
				f.patchPageOne(dst[:n], within)
			}
			if err != nil {
				return int(total) + n, err
			}
			if n != len(dst) {
				return int(total) + n, io.ErrUnexpectedEOF
			}
		} else {
			n, err := f.main.ReadAt(dst, current)
			for i := n; i < len(dst); i++ {
				dst[i] = 0
			}
			if pageNo == 1 {
				f.patchPageOne(dst, within)
			}
			if err != nil && err != io.EOF {
				return int(total) + n, err
			}
		}
		total += chunk
	}
	if int64(len(p)) > want {
		return int(want), io.EOF
	}
	return int(want), nil
}

func (f *walOverlayFile) ReadAt(p []byte, off int64) (int, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	if off < 0 {
		return 0, os.ErrInvalid
	}
	return f.readAtLocked(p, off)
}

func (f *walOverlayFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	n, err := f.readAtLocked(p, f.pos)
	f.pos += int64(n)
	return n, err
}

func (f *walOverlayFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = f.pos
	case io.SeekEnd:
		base = f.logicalSize()
	default:
		return 0, os.ErrInvalid
	}
	next := base + offset
	if next < 0 {
		return 0, os.ErrInvalid
	}
	f.pos = next
	return next, nil
}

func (f *walOverlayFile) Stat() (fs.FileInfo, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.closed {
		return nil, os.ErrClosed
	}
	info, err := f.main.Stat()
	if err != nil {
		return nil, err
	}
	return walOverlayFileInfo{FileInfo: info, size: f.logicalSize()}, nil
}

func (f *walOverlayFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	firstErr := f.main.Close()
	if f.wal != nil {
		if err := f.wal.Close(); firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
