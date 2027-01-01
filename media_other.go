//go:build !ios

package main

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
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

// loadStillAsMotionJPEG reads JPEG bytes directly or transcodes HEIC/HEIF/PNG/WebP stills
// into high-quality JPEG bytes (via Android hardware BitmapFactory+ExifInterface or NSGo DecodeImageFile)
// so iPhone `.HEIC + .MOV` Live Photos mux into single-file Android Motion Photos without losing the video.
func loadStillAsMotionJPEG(cx *core.Scope, primaryPath string, done func(jpgBytes []byte, ok bool)) {
	ext := strings.ToLower(filepath.Ext(primaryPath))
	if ext == ".jpg" || ext == ".jpeg" {
		b, err := os.ReadFile(primaryPath)
		done(b, err == nil && len(b) > 4)
		return
	}
	if ext != ".heic" && ext != ".heif" && ext != ".png" && ext != ".webp" {
		done(nil, false)
		return
	}
	if cx.Env().OS() == core.OSAndroid && cx.HasHost() {
		cx.CallHost("media.to_jpeg", map[string]any{"path": primaryPath, "quality": 95}, func(res any, err error) {
			if err == nil {
				if m, ok := res.(map[string]any); ok {
					if jpgPath, _ := m["path"].(string); jpgPath != "" {
						b, rerr := os.ReadFile(jpgPath)
						_ = os.Remove(jpgPath)
						if rerr == nil && len(b) > 4 {
							done(b, true)
							return
						}
					}
				}
			}
			img, derr := decodeImageNativeOrStd(primaryPath, nil)
			if derr != nil || img == nil {
				done(nil, false)
				return
			}
			var buf bytes.Buffer
			if jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}) != nil {
				done(nil, false)
				return
			}
			done(buf.Bytes(), true)
		})
		return
	}
	img, derr := decodeImageNativeOrStd(primaryPath, nil)
	if derr != nil || img == nil {
		done(nil, false)
		return
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}) != nil {
		done(nil, false)
		return
	}
	done(buf.Bytes(), true)
}

func saveSingleAndroidMedia(cx *core.Scope, path, name, mime string, modUnix int64, done func(uri string, err error)) {
	if cx.Env().OS() == core.OSAndroid && cx.HasHost() {
		cx.CallHost("media.save", map[string]any{
			"path":    path,
			"name":    name,
			"mime":    mime,
			"modUnix": modUnix,
		}, func(res any, err error) {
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
		Path: path,
	}, func(saved bool, savedPath string, err error) {
		if err == nil && !saved {
			err = errors.New("gallery save failed")
		}
		done(savedPath, err)
	})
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

	if cx.Env().OS() == core.OSAndroid && pairedVideoPath != "" {
		vidBytes, verr := os.ReadFile(pairedVideoPath)
		if verr == nil && len(vidBytes) > 32 && len(vidBytes) <= 32<<20 {
			loadStillAsMotionJPEG(cx, primaryPath, func(jpgBytes []byte, ok bool) {
				if ok {
					if muxed, muxOK := airpipe.ComposeGoogleMotionPhotoJPEG(jpgBytes, vidBytes, airpipe.GuessMIME(pairedVideoPath)); muxOK {
						tmp := primaryPath + ".motion.jpg"
						if os.WriteFile(tmp, muxed, 0o600) == nil {
							stem := strings.TrimSuffix(name, filepath.Ext(name))
							if stem == "" {
								stem = "IMG_MOTION"
							}
							motionName := stem + ".jpg"
							saveSingleAndroidMedia(cx, tmp, motionName, "image/jpeg", modUnix, func(uri string, err error) {
								_ = os.Remove(tmp)
								if err == nil {
									done(uri, nil)
									return
								}
								// Fallback: save both primary still and companion video separately so zero video data is lost.
								saveSingleAndroidMedia(cx, primaryPath, name, mime, modUnix, func(pURI string, pErr error) {
									saveSingleAndroidMedia(cx, pairedVideoPath, filepath.Base(pairedVideoPath), airpipe.GuessMIME(pairedVideoPath), modUnix, func(vURI string, vErr error) {
										if pErr == nil {
											done(pURI, nil)
										} else {
											done(vURI, vErr)
										}
									})
								})
							})
							return
						}
					}
				}
				// Zero-data-loss fallback when still format (e.g. RAW .DNG) cannot mux into Motion Photo JPEG:
				// save BOTH the primary photo AND the paired Live Photo video into MediaStore!
				saveSingleAndroidMedia(cx, primaryPath, name, mime, modUnix, func(pURI string, pErr error) {
					saveSingleAndroidMedia(cx, pairedVideoPath, filepath.Base(pairedVideoPath), airpipe.GuessMIME(pairedVideoPath), modUnix, func(vURI string, vErr error) {
						if pErr == nil {
							done(pURI, nil)
						} else {
							done(vURI, vErr)
						}
					})
				})
			})
			return
		}
		// Companion video > 32 MiB or unreadable as inline Motion Photo: save BOTH primary photo and video standalone!
		saveSingleAndroidMedia(cx, primaryPath, name, mime, modUnix, func(pURI string, pErr error) {
			saveSingleAndroidMedia(cx, pairedVideoPath, filepath.Base(pairedVideoPath), airpipe.GuessMIME(pairedVideoPath), modUnix, func(vURI string, vErr error) {
				if pErr == nil {
					done(pURI, nil)
				} else {
					done(vURI, vErr)
				}
			})
		})
		return
	}

	saveSingleAndroidMedia(cx, primaryPath, name, mime, modUnix, done)
}
