//go:build !ios

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"

	"work.onecat.airsend/internal/airpipe"
)

type pickedMediaFile struct {
	Path    string
	Name    string
	MIME    string
	Size    int64
	ModUnix int64
	GroupID string
	SubRole string
	Cleanup func()
}

func hasNativeIOSMediaPicker() bool { return false }

func pickIOSLibraryMediaStream(_ *core.Scope, onPicked func(totalAssets int, start func(ctx context.Context) <-chan pickedMediaFile, err error)) {
	onPicked(0, nil, errors.New("unsupported on this platform"))
}

func saveMediaToLibrary(cx *core.Scope, primaryPath, pairedVideoPath string, name, mime string, modUnix int64, done func(savedRef string, err error)) {
	if !mobile.IsAvailable(cx) {
		done(filepath.Base(primaryPath), nil)
		return
	}
	if mime == "" {
		mime = airpipe.GuessMIME(primaryPath)
	}
	if name == "" {
		name = filepath.Base(primaryPath)
	}

	// Cross-platform Live Photo -> Android Motion Photo lossless muxing:
	// When an Android phone receives a JPEG still + paired Live Photo video (.MOV/.MP4),
	// losslessly mux them into a single Google/Samsung-standard Motion Photo JPEG before inserting into MediaStore!
	var muxTempPath string
	if cx.Env().OS() == core.OSAndroid && pairedVideoPath != "" {
		ext := strings.ToLower(filepath.Ext(primaryPath))
		if ext == ".jpg" || ext == ".jpeg" {
			if jpgBytes, jerr := os.ReadFile(primaryPath); jerr == nil {
				if vidBytes, verr := os.ReadFile(pairedVideoPath); verr == nil && len(vidBytes) <= 32<<20 {
					if muxed, ok := airpipe.ComposeGoogleMotionPhotoJPEG(jpgBytes, vidBytes, airpipe.GuessMIME(pairedVideoPath)); ok {
						tmp := primaryPath + ".motion.jpg"
						if os.WriteFile(tmp, muxed, 0o600) == nil {
							muxTempPath = tmp
							primaryPath = tmp
							mime = "image/jpeg"
						}
					}
				}
			}
		}
	}
	cleanupMux := func() {
		if muxTempPath != "" {
			_ = os.Remove(muxTempPath)
		}
	}

	if cx.Env().OS() == core.OSAndroid && cx.HasHost() {
		cx.CallHost("media.save", map[string]any{
			"path":    primaryPath,
			"name":    name,
			"mime":    mime,
			"modUnix": modUnix,
		}, func(res any, err error) {
			cleanupMux()
			if err != nil {
				done("", err)
				return
			}
			if m, ok := res.(map[string]any); ok {
				if okFlag, _ := m["ok"].(bool); okFlag {
					uri, _ := m["uri"].(string)
					done(uri, nil)
					return
				}
				if reason, _ := m["error"].(string); reason != "" {
					done("", errors.New(reason))
					return
				}
			}
			done("", errors.New("failed to save media to gallery"))
		})
		return
	}
	mobile.SavePhoto(cx, core.PhotoSaveOptions{
		Name: name,
		MIME: mime,
		Path: primaryPath,
	}, func(saved bool, savedPath string, err error) {
		cleanupMux()
		if err == nil && !saved {
			err = errors.New("gallery save failed")
		}
		done(savedPath, err)
	})
}
