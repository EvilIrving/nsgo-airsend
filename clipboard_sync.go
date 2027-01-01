package main

import (
	"encoding/binary"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"work.onecat.airsend/internal/airpipe"
)

// clipGuard eliminates A -> B -> A clipboard ping-pong loops, OS PNG re-encoding echoes,
// 3rd-party clipboard manager changeCount bumps, and voice-dictation Copy+Cmd+V double-sends.
type clipGuard struct {
	mu              sync.Mutex
	seeded          bool
	lastChangeCount int64
	reseedPending   bool
	pendingWrites   int
	pendingSince    time.Time
	suppressUntil   time.Time
	writeEpoch      uint64
	reading         bool

	currentSig      string
	lastLocalCopyAt time.Time
	programmatic    map[string]time.Time
	lastSent        map[string]time.Time
}

func newClipGuard() *clipGuard {
	return &clipGuard{
		programmatic: map[string]time.Time{},
		lastSent:     map[string]time.Time{},
	}
}

// BeginProgrammaticWrite is called right BEFORE AirSend writes an incoming remote payload
// (or a user-clicked "Copy" feed row) into the local OS clipboard.
// It increments writeEpoch (invalidating any in-flight async read callbacks), holds watcher
// reads paused until FinishProgrammaticWrite runs after the native main-thread commit,
// and records canonicalSig as the active clipboard state.
func (g *clipGuard) BeginProgrammaticWrite(canonicalSig string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	g.writeEpoch++
	g.pendingWrites++
	g.pendingSince = now
	g.reseedPending = true
	g.suppressUntil = now.Add(1500 * time.Millisecond)
	if canonicalSig != "" {
		g.currentSig = canonicalSig
		g.programmatic[canonicalSig] = now
	}
	g.pruneLocked(now)
}

// FinishProgrammaticWrite runs via a FIFO ClipboardChangeCount request queued immediately
// after SetClipboard / SetClipboardImage / WriteClipboardFiles, capturing the exact post-write
// OS pasteboard sequence count on the native UI thread.
func (g *clipGuard) FinishProgrammaticWrite(postWriteCount int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pendingWrites > 0 {
		g.pendingWrites--
	}
	if postWriteCount >= 0 {
		g.seeded = true
		g.lastChangeCount = postWriteCount
	}
	if g.pendingWrites == 0 {
		if postWriteCount >= 0 {
			g.reseedPending = false
		}
		g.suppressUntil = time.Time{}
	}
}

// PassiveSyncChangeCount keeps lastChangeCount aligned while offline or when AutoClipboard
// is paused so connecting a peer never blasts pre-existing clipboard contents.
func (g *clipGuard) PassiveSyncChangeCount(cnt int64) {
	if cnt < 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pendingWrites > 0 {
		return
	}
	if !g.seeded || cnt != g.lastChangeCount {
		g.seeded = true
		g.lastChangeCount = cnt
		g.reseedPending = false
	}
}

// TryBeginRead acquires the single-flight watcher read lock and returns the current writeEpoch.
func (g *clipGuard) TryBeginRead() (uint64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.pendingWrites > 0 && now.Sub(g.pendingSince) > 2500*time.Millisecond {
		g.pendingWrites = 0
	}
	if g.reading || g.pendingWrites > 0 || now.Before(g.suppressUntil) {
		return 0, false
	}
	g.reading = true
	return g.writeEpoch, true
}

func (g *clipGuard) EndRead() {
	g.mu.Lock()
	g.reading = false
	g.mu.Unlock()
}

// ShouldInspectChangeCount advances the pasteboard sequence state machine for a read at epoch.
// Returns true ONLY when the user performed a genuine new copy outside any programmatic write.
func (g *clipGuard) ShouldInspectChangeCount(epoch uint64, cnt int64) bool {
	if cnt < 0 {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if epoch != g.writeEpoch || g.pendingWrites > 0 {
		return false
	}
	now := time.Now()
	if !g.seeded {
		g.seeded = true
		g.lastChangeCount = cnt
		g.reseedPending = false
		return false
	}
	if now.Before(g.suppressUntil) {
		g.lastChangeCount = cnt
		return false
	}
	if g.reseedPending {
		g.lastChangeCount = cnt
		g.reseedPending = false
		return false
	}
	if cnt == g.lastChangeCount {
		return false
	}
	g.lastChangeCount = cnt
	g.lastLocalCopyAt = now
	return true
}

// ClaimAutoOutbound checks whether an OS clipboard item read at epoch is genuinely new
// user-copied content (returning true and recording it), or an echo / duplicate (returning false).
func (g *clipGuard) ClaimAutoOutbound(epoch uint64, canonicalSig string) bool {
	if canonicalSig == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if epoch != g.writeEpoch || g.pendingWrites > 0 || g.reseedPending || now.Before(g.suppressUntil) {
		return false
	}
	if canonicalSig == g.currentSig {
		return false
	}
	if ts, ok := g.programmatic[canonicalSig]; ok && now.Sub(ts) < 15*time.Second {
		return false
	}
	if ts, ok := g.lastSent[canonicalSig]; ok && now.Sub(ts) < 1800*time.Millisecond {
		return false
	}
	// A genuine new copy replaces currentSig (allowing Item1 -> Item2 -> Item1 intentional re-copies)
	if g.currentSig != "" && g.currentSig != canonicalSig {
		delete(g.programmatic, g.currentSig)
	}
	g.currentSig = canonicalSig
	g.lastLocalCopyAt = now
	g.lastSent[canonicalSig] = now
	g.pruneLocked(now)
	return true
}

// CanWriteRemoteClipboard guards async incoming clipboard images and files from
// clobbering a fresh local copy performed while the remote payload was arriving
// over the network or undergoing async disk staging and thumbnail decoding.
func (g *clipGuard) CanWriteRemoteClipboard(preCnt, postCnt int64, arrivalStart time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.pendingWrites > 0 && now.Sub(g.pendingSince) > 2500*time.Millisecond {
		g.pendingWrites = 0
	}
	if g.pendingWrites > 0 {
		return false
	}
	if preCnt >= 0 && postCnt >= 0 && preCnt != postCnt {
		return false
	}
	if g.seeded && !g.reseedPending && !now.Before(g.suppressUntil) {
		if preCnt >= 0 && preCnt != g.lastChangeCount {
			return false
		}
		if postCnt >= 0 && postCnt != g.lastChangeCount {
			return false
		}
	}
	if !arrivalStart.IsZero() && g.lastLocalCopyAt.After(arrivalStart) {
		return false
	}
	if arrivalStart.IsZero() && !g.lastLocalCopyAt.IsZero() && now.Sub(g.lastLocalCopyAt) < 2500*time.Millisecond {
		return false
	}
	return true
}

// AllowManualSend blocks <1.8s duplicate bursts (e.g. voice dictation Copy + Cmd+V or double Return).
// When fromClipboard is true, it also aligns currentSig so a concurrent clipboard poll never re-sends it.
func (g *clipGuard) AllowManualSend(canonicalSig string, fromClipboard bool) bool {
	if canonicalSig == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if prev, ok := g.lastSent[canonicalSig]; ok && now.Sub(prev) < 1800*time.Millisecond {
		return false
	}
	if fromClipboard {
		g.currentSig = canonicalSig
		g.lastLocalCopyAt = now
	}
	g.lastSent[canonicalSig] = now
	g.pruneLocked(now)
	return true
}

func (g *clipGuard) pruneLocked(now time.Time) {
	for k, ts := range g.programmatic {
		if now.Sub(ts) > 30*time.Second {
			delete(g.programmatic, k)
		}
	}
	for k, ts := range g.lastSent {
		if now.Sub(ts) > 30*time.Second {
			delete(g.lastSent, k)
		}
	}
}

func canonicalTextDigest(txt string) string       { return airpipe.CanonicalTextKey(txt) }
func canonicalImageDigest(pngBytes []byte) string { return airpipe.CanonicalImageKey(pngBytes) }
func canonicalFilesDigest(paths []string) string  { return airpipe.CanonicalFilesKey(paths) }

func isSensitiveClipboardFormatName(raw string) bool {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return false
	}
	switch {
	case strings.Contains(t, "concealedtype"),
		strings.Contains(t, "transienttype"),
		strings.Contains(t, "autogeneratedtype"),
		strings.Contains(t, "nspasteboard.concealed"),
		strings.Contains(t, "com.apple.is-remote-clipboard"),
		strings.Contains(t, "excludeclipboardcontentfrommonitorprocessing"),
		strings.Contains(t, "clipboard viewer ignore"),
		strings.Contains(t, "com.agilebits.onepassword"),
		strings.Contains(t, "1password"),
		strings.Contains(t, "bitwarden"),
		strings.Contains(t, "keepass"),
		strings.Contains(t, "lastpass"),
		strings.Contains(t, "dashlane"),
		strings.Contains(t, "extra_is_sensitive"),
		strings.HasSuffix(t, ".sensitive"):
		return true
	default:
		return false
	}
}

func isSensitiveClipboardFormats(formats []string) bool {
	for _, f := range formats {
		if isSensitiveClipboardFormatName(f) {
			return true
		}
	}
	return false
}

// isSensitiveClipboardItems reports whether any OS pasteboard representation marks
// the copied content as concealed, transient, auto-generated, or coming from a
// password manager (macOS NSPasteboard conventions, Windows clipboard history
// exclusion formats, and Android sensitive clip flags).
func isSensitiveClipboardItems(items []core.ClipboardItem) bool {
	for _, it := range items {
		for _, rep := range it.Representations {
			t := strings.ToLower(strings.TrimSpace(rep.Type))
			if t == "" {
				continue
			}
			switch {
			case strings.Contains(t, "canincludeinclipboardhistory"),
				strings.Contains(t, "canuploadtocloudclipboard"):
				// On Windows, CanIncludeInClipboardHistory / CanUploadToCloudClipboard carry a 4-byte
				// little-endian DWORD: 0 forbids history/cloud sync (sensitive), whereas non-zero (1) allows it.
				if len(rep.Data) >= 4 {
					if binary.LittleEndian.Uint32(rep.Data[:4]) == 0 {
						return true
					}
				} else if len(rep.Data) == 1 && rep.Data[0] == 0 {
					return true
				}
			default:
				if isSensitiveClipboardFormatName(t) {
					return true
				}
			}
		}
	}
	return false
}
