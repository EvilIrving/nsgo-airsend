package airpipe

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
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
	return out
}

func PlanDestination(baseDir, rawName string) (finalPath, relSlash string, err error) {
	if baseDir == "" {
		return "", "", errors.New("airpipe: empty receive directory")
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", "", err
	}
	rel, err := SafeRelativePath(rawName)
	if err != nil {
		rel = "received-" + RandomHex(4)
	}
	full := filepath.Join(absDir, filepath.FromSlash(rel))
	cleanRoot := filepath.Clean(absDir) + string(os.PathSeparator)
	if !strings.HasPrefix(filepath.Clean(full)+string(os.PathSeparator), cleanRoot) {
		return "", "", errors.New("airpipe: path escapes receive directory")
	}
	ext := filepath.Ext(full)
	stem := strings.TrimSuffix(full, ext)
	for i := 0; i < 10000; i++ {
		cand := full
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			relOut, _ := filepath.Rel(absDir, cand)
			return cand, filepath.ToSlash(relOut), nil
		}
	}
	return "", "", errors.New("airpipe: too many duplicate file names")
}

type partWriter struct {
	finalPath string
	tmpPath   string
	file      *os.File
	hasher    hash.Hash
	written   int64
	expected  int64
}

func openPartWriter(finalPath string, expected int64) (*partWriter, error) {
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return nil, err
	}
	tmp := finalPath + ".part." + RandomHex(4)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &partWriter{
		finalPath: finalPath,
		tmpPath:   tmp,
		file:      f,
		hasher:    sha256.New(),
		expected:  expected,
	}, nil
}

func (w *partWriter) WriteChunk(b []byte) error {
	if w.expected >= 0 && w.written+int64(len(b)) > w.expected {
		return errors.New("airpipe: stream exceeded declared size")
	}
	if _, err := w.file.Write(b); err != nil {
		return err
	}
	_, _ = w.hasher.Write(b)
	w.written += int64(len(b))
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
	if err := w.file.Sync(); err != nil {
		w.Abort()
		return err
	}
	if err := w.file.Close(); err != nil {
		w.Abort()
		return err
	}
	w.file = nil
	if err := os.Rename(w.tmpPath, w.finalPath); err != nil {
		_ = os.Remove(w.tmpPath)
		return err
	}
	return nil
}

func (w *partWriter) Abort() {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	if w.tmpPath != "" {
		_ = os.Remove(w.tmpPath)
	}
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
	case ".apk":
		return "application/vnd.android.package-archive"
	}
	return "application/octet-stream"
}
