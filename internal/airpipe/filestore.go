package airpipe

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	partWriteBufferBytes = 1 << 20 // 1 MiB coalesced disk write buffer for multi-GB videos
	resumePartMaxAge     = 24 * time.Hour
)

func SafeRelativePath(name string) (string, error) {
	name = norm.NFC.String(strings.ReplaceAll(name, `\`, "/"))
	var parts []string
	for _, seg := range strings.Split(name, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			seg = "_"
		}
		seg = cleanSegment(seg)
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	if len(parts) == 0 {
		return "", errors.New("airpipe: empty file name")
	}
	return strings.Join(parts, "/"), nil
}

func cleanSegment(seg string) string {
	var b strings.Builder
	for _, r := range seg {
		switch {
		case r == '/' || r == '\\' || r == '<' || r == '>' || r == ':' || r == '"' || r == '|' || r == '?' || r == '*':
			b.WriteRune('_')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(strings.TrimRight(b.String(), ". "))
	if out == "" {
		return "_"
	}
	if utf8.RuneCountInString(out) > 120 {
		runes := []rune(out)
		out = string(runes[:120])
	}
	if isWindowsReservedDeviceName(out) {
		out = "_" + out
	}
	return out
}

func isWindowsReservedDeviceName(name string) bool {
	stem := name
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	switch strings.ToUpper(strings.TrimSpace(stem)) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 {
		u := strings.ToUpper(stem)
		if (strings.HasPrefix(u, "COM") || strings.HasPrefix(u, "LPT")) && u[3] >= '1' && u[3] <= '9' {
			return true
		}
	}
	return false
}

func sanitizeTransferToken(tid string) string {
	if len(tid) < 8 || len(tid) > 64 {
		return ""
	}
	for i := 0; i < len(tid); i++ {
		c := tid[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return ""
		}
	}
	return strings.ToLower(tid)
}

// ComputeTransferID derives a deterministic per-sender transfer identifier so interrupted
// multi-gigabyte video streams resume automatically from the verified `.part.<tid>` byte offset.
func ComputeTransferID(sender NodeID, name string, size, modUnix int64) string {
	if size <= int64(SmallFileMaxBytes) {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write([]byte("ap2-tid:"))
	_, _ = h.Write(sender[:])
	_, _ = h.Write([]byte(name))
	var nums [16]byte
	binary.BigEndian.PutUint64(nums[0:8], uint64(size))
	binary.BigEndian.PutUint64(nums[8:16], uint64(modUnix))
	_, _ = h.Write(nums[:])
	return hex.EncodeToString(h.Sum(nil)[:12])
}

var (
	destReserveMu sync.Mutex
	destReserved  = map[string]bool{}
)

// ReserveDestination plans a unique path inside baseDir and holds an in-memory reservation until
// release() is called so back-to-back pipelined streams with identical filenames never collide while
// earlier streams are flushing asynchronously to disk.
func ReserveDestination(baseDir, rawName string) (finalPath, relSlash string, release func(), err error) {
	if baseDir == "" {
		return "", "", func() {}, errors.New("airpipe: empty receive directory")
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", "", func() {}, err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", "", func() {}, err
	}
	rel, err := SafeRelativePath(rawName)
	if err != nil {
		rel = "received-" + RandomHex(4)
	}
	full := filepath.Join(absDir, filepath.FromSlash(rel))
	cleanRoot := filepath.Clean(absDir) + string(os.PathSeparator)
	if !strings.HasPrefix(filepath.Clean(full)+string(os.PathSeparator), cleanRoot) {
		return "", "", func() {}, errors.New("airpipe: path escapes receive directory")
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", "", func() {}, err
	}
	ext := filepath.Ext(full)
	stem := strings.TrimSuffix(full, ext)

	destReserveMu.Lock()
	for i := 0; i < 10000; i++ {
		cand := full
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		cleanCand := filepath.Clean(cand)
		if destReserved[cleanCand] {
			continue
		}
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			destReserved[cleanCand] = true
			destReserveMu.Unlock()
			relOut, _ := filepath.Rel(absDir, cand)
			var once sync.Once
			relFn := func() {
				once.Do(func() {
					destReserveMu.Lock()
					delete(destReserved, cleanCand)
					destReserveMu.Unlock()
				})
			}
			return cand, filepath.ToSlash(relOut), relFn, nil
		}
	}
	destReserveMu.Unlock()
	return "", "", func() {}, errors.New("airpipe: too many duplicate file names")
}

func PlanDestination(baseDir, rawName string) (finalPath, relSlash string, err error) {
	p, r, release, err := ReserveDestination(baseDir, rawName)
	if err != nil {
		return "", "", err
	}
	release()
	return p, r, nil
}

// AllocateBatchSubdir reserves and creates a clean "<Peer> YYYY-MM-DD HH.MM.SS" subdirectory inside baseDir
// for multi-file transfers so large photo/video drops never clutter the top-level Downloads folder.
func AllocateBatchSubdir(baseDir, peerAlias string, at time.Time) (string, error) {
	if baseDir == "" {
		return "", errors.New("airpipe: empty receive directory")
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	label := cleanSegment(strings.TrimSpace(peerAlias))
	if label == "" || label == "_" {
		label = "AirSend"
	}
	if at.IsZero() {
		at = time.Now()
	}
	baseStem := fmt.Sprintf("%s %s", label, at.Format("2006-01-02 15.04.05"))

	destReserveMu.Lock()
	defer destReserveMu.Unlock()
	for i := 0; i < 1000; i++ {
		candName := baseStem
		if i > 0 {
			candName = fmt.Sprintf("%s (%d)", baseStem, i)
		}
		full := filepath.Join(absDir, candName)
		if _, err := os.Lstat(full); errors.Is(err, os.ErrNotExist) {
			if mkErr := os.MkdirAll(full, 0o755); mkErr != nil {
				return "", mkErr
			}
			return candName, nil
		}
	}
	return "", errors.New("airpipe: could not allocate batch directory")
}

// WriteAtomicSmallFile verifies expectedSHA256 in memory and writes small files (<= 256 KiB).
// When the planned destination was just reserved exclusively with O_EXCL, it writes directly in 1 open+write+close
// cycle without intermediate `.part` temp creation, chmod, or rename syscalls.
func WriteAtomicSmallFile(finalPath string, data []byte, expectedSHA256 []byte, modUnix int64) error {
	if len(expectedSHA256) == sha256.Size {
		sum := sha256.Sum256(data)
		if !equalBytes(sum[:], expectedSHA256) {
			return errors.New("airpipe: SHA-256 checksum mismatch")
		}
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return err
	}
	return writeDirectOrAtomicFile(finalPath, data, modUnix)
}

func writeDirectOrAtomicFile(finalPath string, data []byte, modUnix int64) error {
	// Fast path: exclusive direct creation avoids `.part` creation + chmod + rename (halving VFS metadata ops).
	if f, err := os.OpenFile(finalPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
		_, werr := f.Write(data)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			_ = os.Remove(finalPath)
			if werr != nil {
				return werr
			}
			return cerr
		}
		if modUnix > 0 && time.Now().Unix()-modUnix > 2 {
			mt := time.Unix(modUnix, 0)
			_ = os.Chtimes(finalPath, mt, mt)
		}
		return nil
	}

	tmp := finalPath + ".part." + RandomHex(4)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if modUnix > 0 && time.Now().Unix()-modUnix > 2 {
		mt := time.Unix(modUnix, 0)
		_ = os.Chtimes(tmp, mt, mt)
	}
	if err := os.Rename(tmp, finalPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

type PreparedBatchItem struct {
	Entry    SmallBatchEntry
	FullPath string
	RelSlash string
}

// CommitSmallBatch writes an already SHA-256-verified batch of small files to disk using
// pre-indexed directory snapshots (1 ReadDir per unique folder instead of N Lstat syscalls)
// and a 16-worker concurrent VFS writer pool so thousands of small files land in parallel.
func CommitSmallBatch(baseDir string, entries []SmallBatchEntry) ([]PreparedBatchItem, error) {
	if baseDir == "" {
		return nil, errors.New("airpipe: empty receive directory")
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, err
	}
	cleanRoot := filepath.Clean(absDir) + string(os.PathSeparator)

	prepared := make([]PreparedBatchItem, len(entries))
	dirSets := make(map[string]map[string]bool, 16)

	loadDirSet := func(dir string) (map[string]bool, error) {
		if set, ok := dirSets[dir]; ok {
			return set, nil
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		dents, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		set := make(map[string]bool, len(dents)+len(entries))
		for _, de := range dents {
			set[de.Name()] = true
		}
		cleanDir := filepath.Clean(dir)
		destReserveMu.Lock()
		for rp := range destReserved {
			if filepath.Dir(rp) == cleanDir {
				set[filepath.Base(rp)] = true
			}
		}
		destReserveMu.Unlock()
		dirSets[dir] = set
		return set, nil
	}

	// 1. Plan all relative paths in pure memory after 1 ReadDir per unique parent directory,
	// keeping paired Live Photo stems (same GroupID or same directory+stem across distinct extensions,
	// e.g. IMG_1234.HEIC + IMG_1234.MOV) synchronized on collision suffixes.
	type plannedRef struct {
		parent   string
		stem     string
		ext      string
		pairKey  string
	}
	refs := make([]plannedRef, len(entries))
	pairExts := make(map[string][]string, len(entries))
	for i, e := range entries {
		rel, rerr := SafeRelativePath(e.Name)
		if rerr != nil {
			rel = "received-" + RandomHex(4)
		}
		full := filepath.Join(absDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(filepath.Clean(full)+string(os.PathSeparator), cleanRoot) {
			return nil, errors.New("airpipe: path escapes receive directory")
		}
		parent := filepath.Dir(full)
		baseName := filepath.Base(full)
		ext := filepath.Ext(baseName)
		stem := strings.TrimSuffix(baseName, ext)
		pkey := ""
		if e.GroupID != "" {
			pkey = parent + "\x00gid:" + e.GroupID
		} else if ext != "" && (IsImageOrRAWExtension(ext) || IsVideoExtension(ext)) {
			pkey = parent + "\x00stem:" + strings.ToLower(stem)
		}
		refs[i] = plannedRef{parent: parent, stem: stem, ext: ext, pairKey: pkey}
		if pkey != "" {
			hasExt := false
			for _, ex := range pairExts[pkey] {
				if strings.EqualFold(ex, ext) {
					hasExt = true
					break
				}
			}
			if !hasExt {
				pairExts[pkey] = append(pairExts[pkey], ext)
			}
		}
	}

	pairAssignedStem := make(map[string]string)
	for i, e := range entries {
		r := refs[i]
		existingNames, err := loadDirSet(r.parent)
		if err != nil {
			return nil, err
		}

		chosen := ""
		if r.pairKey != "" && len(pairExts[r.pairKey]) > 1 {
			if lockedStem, ok := pairAssignedStem[r.pairKey]; ok {
				candBase := lockedStem + r.ext
				if !existingNames[candBase] {
					existingNames[candBase] = true
					chosen = filepath.Join(r.parent, candBase)
				}
			} else {
				exts := pairExts[r.pairKey]
				for dup := 0; dup < 10000; dup++ {
					candStem := r.stem
					if dup > 0 {
						candStem = fmt.Sprintf("%s (%d)", r.stem, dup)
					}
					allFree := true
					for _, ex := range exts {
						if existingNames[candStem+ex] {
							allFree = false
							break
						}
					}
					if allFree {
						pairAssignedStem[r.pairKey] = candStem
						candBase := candStem + r.ext
						existingNames[candBase] = true
						chosen = filepath.Join(r.parent, candBase)
						break
					}
				}
			}
		}
		if chosen == "" {
			baseName := r.stem + r.ext
			for dup := 0; dup < 10000; dup++ {
				candBase := baseName
				if dup > 0 {
					candBase = fmt.Sprintf("%s (%d)%s", r.stem, dup, r.ext)
				}
				if !existingNames[candBase] {
					existingNames[candBase] = true
					chosen = filepath.Join(r.parent, candBase)
					break
				}
			}
		}
		if chosen == "" {
			return nil, errors.New("airpipe: too many duplicate file names")
		}
		relOut, _ := filepath.Rel(absDir, chosen)
		prepared[i] = PreparedBatchItem{
			Entry:    e,
			FullPath: chosen,
			RelSlash: filepath.ToSlash(relOut),
		}
	}

	// 2. Write files concurrently across up to 16 VFS workers to saturate Apple APFS / NVMe IOPS
	if len(prepared) < 3 {
		for _, it := range prepared {
			if err := writeDirectOrAtomicFile(it.FullPath, it.Entry.Data, it.Entry.ModUnix); err != nil {
				return nil, err
			}
		}
		return prepared, nil
	}

	workers := min(max(runtime.GOMAXPROCS(0)*2, 8), 16)
	if len(prepared) < workers {
		workers = len(prepared)
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		nextIdx  atomic.Int64
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(prepared) {
					return
				}
				mu.Lock()
				failed := firstErr != nil
				mu.Unlock()
				if failed {
					return
				}
				it := prepared[idx]
				if err := writeDirectOrAtomicFile(it.FullPath, it.Entry.Data, it.Entry.ModUnix); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return prepared, nil
}

// PruneStaleParts removes abandoned `.part.*` files older than maxAge from dir.
func PruneStaleParts(dir string, maxAge time.Duration) {
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		name := e.Name()
		if !strings.Contains(name, ".part.") {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

type partWriter struct {
	destMu         sync.Mutex
	finalPath      string
	relSlash       string
	releaseDest    func()
	committed      bool
	tmpPath        string
	resumable      bool
	file           *os.File
	bufw           *bufio.Writer
	hasher         hash.Hash
	written        int64
	expected       int64
	resumeOffset   int64
	resumeHeadHash []byte
	lastFlushAt    int64
}

func (w *partWriter) releaseReservation() {
	w.destMu.Lock()
	fn := w.releaseDest
	w.releaseDest = nil
	w.destMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (w *partWriter) destination() (finalPath, relSlash string) {
	w.destMu.Lock()
	defer w.destMu.Unlock()
	return w.finalPath, w.relSlash
}

// TryRelocateSubdir redirects an in-flight or queued-for-commit stream into baseDir/subdir
// before its final os.Rename runs, returning false if Commit already completed.
func (w *partWriter) TryRelocateSubdir(baseDir, subdir string) (bool, error) {
	w.destMu.Lock()
	if w.committed {
		w.destMu.Unlock()
		return false, nil
	}
	baseName := filepath.Base(w.finalPath)
	oldRel := w.releaseDest
	w.destMu.Unlock()

	newFinal, newRel, newRelease, err := ReserveDestination(baseDir, subdir+"/"+baseName)
	if err != nil {
		return false, err
	}

	w.destMu.Lock()
	if w.committed {
		w.destMu.Unlock()
		newRelease()
		return false, nil
	}
	w.finalPath = newFinal
	w.relSlash = newRel
	w.releaseDest = newRelease
	w.destMu.Unlock()

	if oldRel != nil {
		oldRel()
	}
	return true, nil
}

func deterministicPartPath(baseDir, rawName, tid string) (string, bool) {
	tok := sanitizeTransferToken(tid)
	if tok == "" || baseDir == "" {
		return "", false
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", false
	}
	rel, err := SafeRelativePath(rawName)
	if err != nil {
		return "", false
	}
	full := filepath.Join(absDir, filepath.FromSlash(rel))
	cleanRoot := filepath.Clean(absDir) + string(os.PathSeparator)
	if !strings.HasPrefix(filepath.Clean(full)+string(os.PathSeparator), cleanRoot) {
		return "", false
	}
	return full + ".part." + tok, true
}

func openPartWriter(baseDir, rawName, finalPath, relSlash string, releaseDest func(), expected int64, tid string, allowResume bool) (*partWriter, error) {
	if releaseDest == nil {
		releaseDest = func() {}
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		releaseDest()
		return nil, err
	}
	resumable := false
	tmp := ""
	if allowResume && expected > int64(SmallFileMaxBytes) {
		if detPath, ok := deterministicPartPath(baseDir, rawName, tid); ok {
			tmp = detPath
			resumable = true
		}
	}
	if tmp == "" {
		tmp = finalPath + ".part." + RandomHex(4)
	}

	h := sha256.New()
	var existingBytes int64
	var headSum []byte

	if resumable {
		if st, err := os.Stat(tmp); err == nil && st.Mode().IsRegular() {
			if time.Since(st.ModTime()) <= resumePartMaxAge && st.Size() > 0 && st.Size() < expected {
				if rf, rerr := os.Open(tmp); rerr == nil {
					copied, cerr := io.CopyBuffer(h, rf, make([]byte, 256<<10))
					_ = rf.Close()
					if cerr == nil && copied == st.Size() {
						existingBytes = copied
						headSum = h.Sum(nil)
					} else {
						h.Reset()
					}
				}
			}
			if existingBytes == 0 {
				_ = os.Remove(tmp)
			}
		}
	}

	var (
		f   *os.File
		err error
	)
	if existingBytes > 0 {
		f, err = os.OpenFile(tmp, os.O_WRONLY|os.O_APPEND, 0o600)
	} else {
		f, err = os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	}
	if err != nil {
		releaseDest()
		return nil, err
	}

	return &partWriter{
		finalPath:      finalPath,
		relSlash:       relSlash,
		releaseDest:    releaseDest,
		tmpPath:        tmp,
		resumable:      resumable,
		file:           f,
		bufw:           bufio.NewWriterSize(f, partWriteBufferBytes),
		hasher:         h,
		written:        existingBytes,
		expected:       expected,
		resumeOffset:   existingBytes,
		resumeHeadHash: headSum,
		lastFlushAt:    existingBytes,
	}, nil
}

// ResetToZero discards an existing partial file if the sender's prefix digest diverged
// (for example, the source file was modified on disk before resuming).
func (w *partWriter) ResetToZero() error {
	if w.bufw != nil {
		w.bufw.Reset(io.Discard)
	}
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	f, err := os.OpenFile(w.tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w.file = f
	w.bufw = bufio.NewWriterSize(f, partWriteBufferBytes)
	w.hasher.Reset()
	w.written = 0
	w.resumeOffset = 0
	w.resumeHeadHash = nil
	w.lastFlushAt = 0
	return nil
}

func (w *partWriter) WriteChunk(b []byte) error {
	if w.expected >= 0 && w.written+int64(len(b)) > w.expected {
		return errors.New("airpipe: stream exceeded declared size")
	}
	if _, err := w.bufw.Write(b); err != nil {
		return err
	}
	_, _ = w.hasher.Write(b)
	w.written += int64(len(b))
	if w.resumable && w.written-w.lastFlushAt >= ResumeCheckpointMin {
		if err := w.bufw.Flush(); err != nil {
			return err
		}
		w.lastFlushAt = w.written
	}
	return nil
}

func (w *partWriter) Commit(expectedSHA256 []byte, modUnix int64) error {
	if w.expected >= 0 && w.written != w.expected {
		w.Abort()
		return fmt.Errorf("airpipe: truncated stream (%d of %d bytes)", w.written, w.expected)
	}
	sum := w.hasher.Sum(nil)
	if len(expectedSHA256) == sha256.Size && !equalBytes(sum, expectedSHA256) {
		w.Abort()
		return errors.New("airpipe: SHA-256 checksum mismatch")
	}
	if w.bufw != nil {
		if err := w.bufw.Flush(); err != nil {
			w.Abort()
			return err
		}
	}
	if err := w.file.Sync(); err != nil {
		w.Abort()
		return err
	}
	if err := w.file.Close(); err != nil {
		w.Abort()
		return err
	}
	w.file = nil
	_ = os.Chmod(w.tmpPath, 0o644)
	if modUnix > 0 {
		mt := time.Unix(modUnix, 0)
		_ = os.Chtimes(w.tmpPath, mt, mt)
	}
	w.destMu.Lock()
	dstPath := w.finalPath
	w.committed = true
	relFn := w.releaseDest
	w.releaseDest = nil
	w.destMu.Unlock()
	defer func() {
		if relFn != nil {
			relFn()
		}
	}()
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		_ = os.Remove(w.tmpPath)
		return err
	}
	if err := os.Rename(w.tmpPath, dstPath); err != nil {
		_ = os.Remove(w.tmpPath)
		return err
	}
	return nil
}

// Pause flushes buffered bytes to the `.part.<tid>` checkpoint on unexpected TCP disconnect
// so reconnecting resumes from the last verified chunk instead of restarting a multi-GB video from 0.
func (w *partWriter) Pause() {
	if !w.resumable || w.written == 0 {
		w.Abort()
		return
	}
	if w.bufw != nil {
		_ = w.bufw.Flush()
	}
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	w.releaseReservation()
}

func (w *partWriter) Abort() {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	if w.tmpPath != "" {
		_ = os.Remove(w.tmpPath)
	}
	w.releaseReservation()
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func RandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func GuessMIME(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t := mime.TypeByExtension(ext); t != "" {
		if i := strings.IndexByte(t, ';'); i >= 0 {
			t = strings.TrimSpace(t[:i])
		}
		return t
	}
	switch ext {
	case ".md":
		return "text/markdown"
	case ".heic":
		return "image/heic"
	case ".heif", ".hif":
		return "image/heif"
	case ".avif":
		return "image/avif"
	case ".jxl":
		return "image/jxl"
	case ".webp":
		return "image/webp"
	case ".dng":
		return "image/x-adobe-dng"
	case ".cr2", ".cr3":
		return "image/x-canon-cr2"
	case ".nef", ".nrw":
		return "image/x-nikon-nef"
	case ".arw", ".srf", ".sr2":
		return "image/x-sony-arw"
	case ".orf":
		return "image/x-olympus-orf"
	case ".rw2":
		return "image/x-panasonic-rw2"
	case ".raf":
		return "image/x-fuji-raf"
	case ".pef":
		return "image/x-pentax-pef"
	case ".srw":
		return "image/x-samsung-srw"
	case ".raw":
		return "image/x-raw"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".mov", ".qt":
		return "video/quicktime"
	case ".mp4":
		return "video/mp4"
	case ".m4v":
		return "video/x-m4v"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".3gp":
		return "video/3gpp"
	case ".mts", ".m2ts":
		return "video/mp2t"
	case ".apk":
		return "application/vnd.android.package-archive"
	}
	return "application/octet-stream"
}
