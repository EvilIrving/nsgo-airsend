package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"work.onecat.airsend/internal/airpipe"
)

type iosArchiveEntry struct {
	diskPath string
	zipName  string
}

// packIOSFolderOnDemand creates a temporary `.zip` archive of an intact received folder
// inside tempDir when the user explicitly shares a folder batch from iOS, keeping the
// live folder hierarchy intact in `<Sandbox>/Documents` for direct browsing in the iOS Files app.
func packIOSFolderOnDemand(folderDir, tempDir string) (string, error) {
	if folderDir == "" {
		return "", fmt.Errorf("empty folder path")
	}
	absFolder, err := filepath.Abs(folderDir)
	if err != nil {
		return "", err
	}
	parentDir := filepath.Dir(absFolder)
	var entries []iosArchiveEntry
	err = filepath.WalkDir(absFolder, func(cur string, d os.DirEntry, werr error) error {
		if werr != nil || d == nil || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(parentDir, cur)
		if rerr != nil {
			return nil
		}
		entries = append(entries, iosArchiveEntry{
			diskPath: cur,
			zipName:  filepath.ToSlash(rel),
		})
		return nil
	})
	if err != nil || len(entries) == 0 {
		return "", fmt.Errorf("no regular files in folder")
	}
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	_ = os.MkdirAll(tempDir, 0o755)
	dstZip := filepath.Join(tempDir, filepath.Base(absFolder)+".zip")
	_ = os.Remove(dstZip)
	if err := writeIOSFolderZip(dstZip, entries); err != nil {
		return "", err
	}
	return dstZip, nil
}

// packIOSReceivedFolders packs nested folder items inside rfs into a single `.zip` archive
// in baseDir and removes the unpacked nested files/empty folders. Retained for unit tests
// and explicit single-archive export helpers.
func packIOSReceivedFolders(baseDir string, rfs []airpipe.ReceivedFile) (zipPath string, zipSize int64, packedRelSet map[string]bool) {
	if baseDir == "" || len(rfs) == 0 {
		return "", 0, nil
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", 0, nil
	}
	var entries []iosArchiveEntry
	roots := map[string]bool{}
	packed := map[string]bool{}
	for _, rf := range rfs {
		if rf.Path == "" || rf.Clipboard || rf.Gallery {
			continue
		}
		relSlash := filepath.ToSlash(rf.Relative)
		if relSlash == "" {
			if rel, rerr := filepath.Rel(absDir, rf.Path); rerr == nil {
				relSlash = filepath.ToSlash(rel)
			}
		}
		if !strings.Contains(relSlash, "/") || strings.HasPrefix(relSlash, "../") || relSlash == "." || relSlash == ".." {
			continue
		}
		parts := strings.SplitN(relSlash, "/", 2)
		if parts[0] == "" {
			continue
		}
		roots[parts[0]] = true
		entries = append(entries, iosArchiveEntry{
			diskPath: rf.Path,
			zipName:  relSlash,
		})
		packed[rf.Path] = true
	}
	if len(entries) == 0 {
		return "", 0, nil
	}
	archiveStem := "AirSend"
	if len(roots) == 1 {
		for r := range roots {
			archiveStem = r
		}
	}
	dstZip, _, err := airpipe.PlanDestination(absDir, archiveStem+".zip")
	if err != nil {
		return "", 0, nil
	}
	if err := writeIOSFolderZip(dstZip, entries); err != nil {
		return "", 0, nil
	}
	st, err := os.Stat(dstZip)
	if err != nil {
		_ = os.Remove(dstZip)
		return "", 0, nil
	}
	for _, e := range entries {
		_ = os.Remove(e.diskPath)
		pruneEmptyParentDirs(filepath.Dir(e.diskPath), absDir)
	}
	return dstZip, st.Size(), packed
}

func writeIOSFolderZip(dstPath string, entries []iosArchiveEntry) error {
	part := dstPath + ".part." + airpipe.RandomHex(4)
	out, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(part)
		}
	}()
	zw := zip.NewWriter(out)
	buf := make([]byte, 128<<10)
	for _, entry := range entries {
		in, err := os.Open(entry.diskPath)
		if err != nil {
			_ = zw.Close()
			return err
		}
		info, statErr := in.Stat()
		hdr := &zip.FileHeader{Name: entry.zipName, Method: zip.Deflate}
		hdr.SetMode(0o644)
		if statErr == nil {
			hdr.Modified = info.ModTime()
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = in.Close()
			_ = zw.Close()
			return err
		}
		if _, err := io.CopyBuffer(w, in, buf); err != nil {
			_ = in.Close()
			_ = zw.Close()
			return fmt.Errorf("zip %s: %w", entry.zipName, err)
		}
		_ = in.Close()
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(part, dstPath); err != nil {
		return err
	}
	ok = true
	return nil
}

func pruneEmptyParentDirs(start, stopAt string) {
	prefix := stopAt + string(filepath.Separator)
	for cur := start; cur != stopAt && strings.HasPrefix(cur, prefix); cur = filepath.Dir(cur) {
		if err := os.Remove(cur); err != nil {
			return
		}
	}
}
