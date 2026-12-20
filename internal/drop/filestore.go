package drop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

type ReceiveTarget struct {
	Relative string
	Path     string
}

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
		seg = safeSegment(seg)
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	if len(parts) == 0 {
		return "", errors.New("drop: unusable file name")
	}
	return strings.Join(parts, "/"), nil
}

func safeSegment(seg string) string {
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

func PlanReceive(dir string, files []File, reserved map[string]bool) ([]ReceiveTarget, error) {
	if dir == "" {
		return nil, errors.New("drop: empty receive directory")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, err
	}
	if reserved == nil {
		reserved = map[string]bool{}
	}
	out := make([]ReceiveTarget, 0, len(files))
	for _, f := range files {
		rel, err := SafeRelativePath(f.FileName)
		if err != nil {
			rel = "file-" + f.ID
		}
		full, err := uniqueBelow(absDir, rel, reserved)
		if err != nil {
			return nil, err
		}
		relOut, err := filepath.Rel(absDir, full)
		if err != nil {
			return nil, err
		}
		reserved[strings.ToLower(full)] = true
		out = append(out, ReceiveTarget{Relative: filepath.ToSlash(relOut), Path: full})
	}
	return out, nil
}

func uniqueBelow(dir, rel string, reserved map[string]bool) (string, error) {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	cleanDir := filepath.Clean(dir) + string(os.PathSeparator)
	if !strings.HasPrefix(filepath.Clean(full)+string(os.PathSeparator), cleanDir) && filepath.Clean(full) != filepath.Clean(dir) {
		return "", errors.New("drop: path escapes receive directory")
	}
	ext := filepath.Ext(full)
	stem := strings.TrimSuffix(full, ext)
	for i := 0; i < 10000; i++ {
		cand := full
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if reserved[strings.ToLower(cand)] {
			continue
		}
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
	}
	return "", errors.New("drop: too many duplicate filenames")
}

func WriteFileAtomic(targetPath string, r io.Reader, expectedSize int64, progress func(written int64)) (int64, string, error) {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return 0, "", err
	}
	tmp := targetPath + ".part." + NewID(4)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, "", err
	}
	committed := false
	defer func() {
		_ = out.Close()
		if !committed {
			_ = os.Remove(tmp)
		}
	}()
	h := sha256.New()
	pw := &throttledProgressWriter{w: io.MultiWriter(out, h), report: progress}
	if _, err := io.CopyBuffer(pw, r, make([]byte, 256<<10)); err != nil {
		return pw.n, "", err
	}
	if expectedSize >= 0 && pw.n != expectedSize {
		return pw.n, "", fmt.Errorf("drop: received %d bytes, expected %d", pw.n, expectedSize)
	}
	if err := out.Sync(); err != nil {
		return pw.n, "", err
	}
	if err := out.Close(); err != nil {
		return pw.n, "", err
	}
	if err := os.Rename(tmp, targetPath); err != nil {
		return pw.n, "", err
	}
	committed = true
	return pw.n, hex.EncodeToString(h.Sum(nil)), nil
}

type throttledProgressWriter struct {
	w      io.Writer
	n      int64
	report func(int64)
	last   time.Time
}

func (p *throttledProgressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.n += int64(n)
	if p.report != nil && time.Since(p.last) >= 80*time.Millisecond {
		p.last = time.Now()
		p.report(p.n)
	}
	return n, err
}
