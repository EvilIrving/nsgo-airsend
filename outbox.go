package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

const (
	peerReconnectGraceDuration = 2500 * time.Millisecond
	outboxStorageKey           = "outbox_v1"
)

// sleepingPeer represents an explicitly trusted device that is currently offline
// or suspended (e.g. backgrounded iPhone or locked Android phone) yet remains
// selectable so the user can drop items into the local outbox without dead buttons.
type sleepingPeer struct {
	HexID string
	Alias string
}

// outboxItem holds a text/link or local file batch queued for an explicitly trusted
// device that is temporarily reconnecting or sleeping. As soon as that peer wakes
// and reconnects, AirSend delivers it automatically.
type outboxItem struct {
	ID          string   `json:"id"`
	TargetHex   string   `json:"targetHex"`
	TargetAlias string   `json:"targetAlias"`
	Kind        string   `json:"kind"` // "text" | "files"
	Text        string   `json:"text,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	Names       []string `json:"names,omitempty"` // optional logical relative names matching Paths
	StageDir    string   `json:"stageDir,omitempty"`
	Title       string   `json:"title"`
	Size        int64    `json:"size,omitempty"`
	At          int64    `json:"at"`
}

// failedTransferState drives the inline retry pill beneath the top peer bar so
// transient send failures can be retried in one tap without re-picking files.
type failedTransferState struct {
	Title  string
	Reason string
	Retry  func()
}

func (a *airApp) outboxStagingBaseDir() string {
	base := a.cx.DataDir()
	if base == "" {
		base = a.tempDir
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "outbox-staging")
}

func (a *airApp) loadPersistedOutbox() {
	raw, ok := a.cx.Storage().GetItem(outboxStorageKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var saved []outboxItem
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || len(saved) == 0 {
		return
	}
	valid := make([]outboxItem, 0, len(saved))
	for _, it := range saved {
		if it.TargetHex == "" {
			continue
		}
		switch it.Kind {
		case "text":
			if strings.TrimSpace(it.Text) != "" {
				valid = append(valid, it)
			}
		case "files":
			var keptPaths, keptNames []string
			var size int64
			for idx, p := range it.Paths {
				st, err := os.Stat(p)
				if err != nil {
					continue
				}
				keptPaths = append(keptPaths, p)
				if idx < len(it.Names) {
					keptNames = append(keptNames, it.Names[idx])
				}
				if st.Mode().IsRegular() {
					size += st.Size()
				}
			}
			if len(keptPaths) > 0 {
				it.Paths = keptPaths
				if len(keptNames) == len(keptPaths) {
					it.Names = keptNames
				} else {
					it.Names = nil
				}
				if size > 0 {
					it.Size = size
				}
				valid = append(valid, it)
			} else if it.StageDir != "" {
				_ = os.RemoveAll(it.StageDir)
			}
		}
	}
	if len(valid) > 0 {
		a.outbox.Set(valid)
	}
	if len(valid) != len(saved) {
		a.persistOutbox(valid)
	}
}

func (a *airApp) persistOutbox(items []outboxItem) {
	if len(items) == 0 {
		a.cx.Storage().RemoveItem(outboxStorageKey)
		return
	}
	b, err := json.Marshal(items)
	if err != nil {
		return
	}
	_ = a.cx.Storage().SetItem(outboxStorageKey, string(b))
}

func (a *airApp) reconnectingPeersTracked() []airpipe.PeerInfo {
	m := a.reconnectingPeers.Get()
	if len(m) == 0 {
		return nil
	}
	out := make([]airpipe.PeerInfo, 0, len(m))
	for _, p := range m {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].ID.Hex() < out[j].ID.Hex()
	})
	return out
}

func (a *airApp) isPeerReconnectingTracked(hexID string) bool {
	if hexID == "" {
		return false
	}
	_, ok := a.reconnectingPeers.Get()[hexID]
	return ok
}

func (a *airApp) isPeerReconnectingUntracked(hexID string) bool {
	if hexID == "" {
		return false
	}
	_, ok := a.reconnectingPeers.GetUntracked()[hexID]
	return ok
}

// visibleTrustedPeersTracked returns online peers followed by trusted peers inside
// the 2.5s reconnect grace window so top-bar pills never flicker on brief network hops.
func (a *airApp) visibleTrustedPeersTracked() []airpipe.PeerInfo {
	online := a.trustedPeersTracked()
	reconn := a.reconnectingPeersTracked()
	if len(reconn) == 0 {
		return online
	}
	seen := make(map[string]bool, len(online))
	out := make([]airpipe.PeerInfo, 0, len(online)+len(reconn))
	for _, p := range online {
		seen[p.ID.Hex()] = true
		out = append(out, p)
	}
	for _, p := range reconn {
		if !seen[p.ID.Hex()] {
			out = append(out, p)
		}
	}
	return out
}

func (a *airApp) sleepingTrustedPeersTracked() []sleepingPeer {
	trustedMap := a.prefs.Get().TrustedPeers
	if len(trustedMap) == 0 {
		return nil
	}
	active := make(map[string]bool)
	for _, p := range a.trustedPeersTracked() {
		active[p.ID.Hex()] = true
	}
	for hexID := range a.reconnectingPeers.Get() {
		active[hexID] = true
	}
	out := make([]sleepingPeer, 0, len(trustedMap))
	for hexID, alias := range trustedMap {
		if active[hexID] {
			continue
		}
		if strings.TrimSpace(alias) == "" {
			alias = shortPeerCode(hexID)
		}
		out = append(out, sleepingPeer{HexID: hexID, Alias: alias})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].HexID < out[j].HexID
	})
	return out
}

func (a *airApp) sleepingTrustedPeersUntracked() []sleepingPeer {
	trustedMap := a.prefs.GetUntracked().TrustedPeers
	if len(trustedMap) == 0 {
		return nil
	}
	active := make(map[string]bool)
	for _, p := range a.trustedPeersUntracked() {
		active[p.ID.Hex()] = true
	}
	for hexID := range a.reconnectingPeers.GetUntracked() {
		active[hexID] = true
	}
	out := make([]sleepingPeer, 0, len(trustedMap))
	for hexID, alias := range trustedMap {
		if active[hexID] {
			continue
		}
		if strings.TrimSpace(alias) == "" {
			alias = shortPeerCode(hexID)
		}
		out = append(out, sleepingPeer{HexID: hexID, Alias: alias})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].HexID < out[j].HexID
	})
	return out
}

// resolveDormantTargetUntracked checks whether the currently selected peer (or sole
// trusted peer when no peer is online) is a trusted device in grace-reconnect or sleep
// mode, returning its hex ID and alias so manual sends can queue into the outbox.
func (a *airApp) resolveDormantTargetUntracked() (hexID, alias string, ok bool) {
	pr := a.prefs.GetUntracked()
	if len(pr.TrustedPeers) == 0 {
		return "", "", false
	}
	sel := a.selectedHex.GetUntracked()
	if sel != "" {
		for _, p := range a.trustedPeersUntracked() {
			if p.ID.Hex() == sel {
				return "", "", false
			}
		}
		if name, trusted := pr.TrustedPeers[sel]; trusted {
			if strings.TrimSpace(name) == "" {
				name = shortPeerCode(sel)
			}
			return sel, name, true
		}
		return "", "", false
	}
	if len(a.trustedPeersUntracked()) > 0 || pr.ManualSingleTarget {
		return "", "", false
	}
	if len(pr.TrustedPeers) == 1 {
		for id, name := range pr.TrustedPeers {
			if strings.TrimSpace(name) == "" {
				name = shortPeerCode(id)
			}
			return id, name, true
		}
	}
	return "", "", false
}

func (a *airApp) hasDormantTargetTracked() bool {
	pr := a.prefs.Get()
	if len(pr.TrustedPeers) == 0 {
		return false
	}
	sel := a.selectedHex.Get()
	online := a.trustedPeersTracked()
	if sel != "" {
		for _, p := range online {
			if p.ID.Hex() == sel {
				return false
			}
		}
		_, trusted := pr.TrustedPeers[sel]
		return trusted
	}
	if len(online) > 0 || pr.ManualSingleTarget {
		return false
	}
	return len(pr.TrustedPeers) == 1
}

func (a *airApp) bumpPeerGraceGen(hexID string) uint64 {
	a.graceMu.Lock()
	if a.peerGraceGen == nil {
		a.peerGraceGen = make(map[string]uint64)
	}
	gen := a.graceGen.Add(1)
	a.peerGraceGen[hexID] = gen
	a.graceMu.Unlock()
	return gen
}

func (a *airApp) isCurrentPeerGraceGen(hexID string, gen uint64) bool {
	a.graceMu.Lock()
	cur := a.peerGraceGen[hexID]
	a.graceMu.Unlock()
	return cur == gen
}

func (a *airApp) updateReconnectGrace(prevList, nextList []airpipe.PeerInfo) {
	if a.offline {
		return
	}
	nextSet := make(map[string]bool, len(nextList))
	for _, p := range nextList {
		nextSet[p.ID.Hex()] = true
	}

	// Remove peers that just came back online from the grace map.
	curGrace := a.reconnectingPeers.GetUntracked()
	if len(curGrace) > 0 {
		changed := false
		nextGrace := make(map[string]airpipe.PeerInfo, len(curGrace))
		for id, p := range curGrace {
			if nextSet[id] {
				a.bumpPeerGraceGen(id)
				changed = true
				continue
			}
			nextGrace[id] = p
		}
		if changed {
			a.reconnectingPeers.Set(nextGrace)
		}
	}

	// Add newly dropped explicitly trusted peers into the 2.5s grace window.
	trustedMap := a.prefs.GetUntracked().TrustedPeers
	for _, p := range prevList {
		hexID := p.ID.Hex()
		if nextSet[hexID] {
			continue
		}
		if _, trusted := trustedMap[hexID]; !trusted {
			continue
		}
		dropped := p
		gen := a.bumpPeerGraceGen(hexID)
		a.reconnectingPeers.Update(func(m map[string]airpipe.PeerInfo) map[string]airpipe.PeerInfo {
			next := make(map[string]airpipe.PeerInfo, len(m)+1)
			for k, v := range m {
				next[k] = v
			}
			next[hexID] = dropped
			return next
		})
		a.afterRoot(peerReconnectGraceDuration, func() {
			if a.shuttingDown.Load() || !a.isCurrentPeerGraceGen(hexID, gen) {
				return
			}
			a.reconnectingPeers.Update(func(m map[string]airpipe.PeerInfo) map[string]airpipe.PeerInfo {
				if _, exists := m[hexID]; !exists {
					return m
				}
				next := make(map[string]airpipe.PeerInfo, len(m))
				for k, v := range m {
					if k != hexID {
						next[k] = v
					}
				}
				return next
			})
		})
	}
}

func (a *airApp) appendAndPersistOutbox(item outboxItem) {
	var snapshot []outboxItem
	a.outbox.Update(func(cur []outboxItem) []outboxItem {
		snapshot = append([]outboxItem{item}, cur...)
		return snapshot
	})
	a.persistOutbox(snapshot)
}

func (a *airApp) enqueueOutboxText(targetHex, targetAlias, text string) {
	item := outboxItem{
		ID:          "ob-" + airpipe.RandomHex(6),
		TargetHex:   targetHex,
		TargetAlias: targetAlias,
		Kind:        "text",
		Text:        text,
		Title:       singleLinePreview(text, 48),
		At:          time.Now().Unix(),
	}
	a.appendAndPersistOutbox(item)
	a.haptic(core.HapticSuccess)
	a.flashComposerSent()
}

func isEphemeralShareOrTempPath(p, tempDir string) bool {
	sl := filepath.ToSlash(p)
	if strings.Contains(sl, "/nsgo-shares/") || strings.Contains(sl, "/airsend-picked/") || strings.Contains(sl, "/Library/Caches/") || strings.Contains(sl, "/cache/") {
		return true
	}
	if tempDir != "" && strings.HasPrefix(filepath.Clean(p), filepath.Clean(tempDir)) {
		return true
	}
	return false
}

func (a *airApp) enqueueOutboxFiles(targetHex, targetAlias string, paths []string, totalSize int64) {
	if len(paths) == 0 {
		return
	}
	itemID := "ob-" + airpipe.RandomHex(6)
	baseStage := a.outboxStagingBaseDir()
	var stageDir string
	stagedPaths := make([]string, 0, len(paths))
	for idx, src := range paths {
		if isEphemeralShareOrTempPath(src, a.tempDir) && baseStage != "" {
			if stageDir == "" {
				stageDir = filepath.Join(baseStage, itemID)
				_ = os.MkdirAll(stageDir, 0o700)
			}
			dst := filepath.Join(stageDir, fmt.Sprintf("%03d_%s", idx, filepath.Base(src)))
			if err := copyFileContents(src, dst); err == nil {
				stagedPaths = append(stagedPaths, dst)
				continue
			}
		}
		stagedPaths = append(stagedPaths, src)
	}
	title := filepath.Base(paths[0])
	if len(paths) > 1 {
		title = locales.BatchFilesTitle(a.cx, title, fmt.Sprintf("%d", len(paths)))
	}
	item := outboxItem{
		ID:          itemID,
		TargetHex:   targetHex,
		TargetAlias: targetAlias,
		Kind:        "files",
		Paths:       stagedPaths,
		StageDir:    stageDir,
		Title:       title,
		Size:        totalSize,
		At:          time.Now().Unix(),
	}
	a.appendAndPersistOutbox(item)
	a.haptic(core.HapticSuccess)
	a.flashComposerSent()
}

// enqueueOutboxOutgoingFiles stages arbitrary OutgoingFiles (from PickFiles, PickDirectories,
// clipboard image/files, or mobile Share sheets) into durable outbox storage for a sleeping peer.
func (a *airApp) enqueueOutboxOutgoingFiles(targetHex, targetAlias string, files []airpipe.OutgoingFile, localPaths []string, onStaged func()) {
	if len(files) == 0 {
		if onStaged != nil {
			onStaged()
		}
		return
	}
	// Fast path when all files are already backed by non-ephemeral local disk paths with flat names.
	if len(localPaths) == len(files) {
		allStable := true
		var total int64
		for i, p := range localPaths {
			if p == "" || isEphemeralShareOrTempPath(p, a.tempDir) || strings.Contains(filepath.ToSlash(files[i].Name), "/") {
				allStable = false
				break
			}
			total += max(files[i].Size, 0)
		}
		if allStable {
			a.enqueueOutboxFiles(targetHex, targetAlias, localPaths, total)
			if onStaged != nil {
				onStaged()
			}
			return
		}
	}

	go func() {
		itemID := "ob-" + airpipe.RandomHex(6)
		baseStage := a.outboxStagingBaseDir()
		if baseStage == "" {
			baseStage = filepath.Join(os.TempDir(), "airsend-outbox")
		}
		stageDir := filepath.Join(baseStage, itemID)
		if err := os.MkdirAll(stageDir, 0o700); err != nil {
			if onStaged != nil {
				a.cx.Post(onStaged)
			}
			return
		}
		var stagedPaths, logicalNames []string
		var totalSize int64
		for idx, f := range files {
			if f.Open == nil {
				continue
			}
			rel, err := airpipe.SafeRelativePath(f.Name)
			if err != nil || rel == "" {
				rel = fmt.Sprintf("file_%03d", idx)
			}
			dst := filepath.Join(stageDir, fmt.Sprintf("%03d", idx), filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				continue
			}
			wf, werr := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if werr != nil {
				_ = rc.Close()
				continue
			}
			n, cerr := io.Copy(wf, rc)
			_ = wf.Close()
			_ = rc.Close()
			if f.OnAck != nil {
				// Release picker/share temporary copy once safely staged in outbox
				f.OnAck()
			}
			if cerr != nil {
				_ = os.Remove(dst)
				continue
			}
			if f.ModUnix > 0 {
				mt := time.Unix(f.ModUnix, 0)
				_ = os.Chtimes(dst, mt, mt)
			}
			stagedPaths = append(stagedPaths, dst)
			logicalNames = append(logicalNames, rel)
			totalSize += n
		}
		a.cx.Post(func() {
			if len(stagedPaths) == 0 {
				_ = os.RemoveAll(stageDir)
				if onStaged != nil {
					onStaged()
				}
				return
			}
			title := filepath.Base(logicalNames[0])
			if len(logicalNames) > 1 {
				title = locales.BatchFilesTitle(a.cx, title, fmt.Sprintf("%d", len(logicalNames)))
			}
			a.appendAndPersistOutbox(outboxItem{
				ID:          itemID,
				TargetHex:   targetHex,
				TargetAlias: targetAlias,
				Kind:        "files",
				Paths:       stagedPaths,
				Names:       logicalNames,
				StageDir:    stageDir,
				Title:       title,
				Size:        totalSize,
				At:          time.Now().Unix(),
			})
			a.haptic(core.HapticSuccess)
			a.flashComposerSent()
			if onStaged != nil {
				onStaged()
			}
		})
	}()
}

func copyFileContents(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, cerr := io.Copy(out, in)
	if closeErr := out.Close(); cerr == nil {
		cerr = closeErr
	}
	if cerr != nil {
		_ = os.Remove(dst)
	}
	return cerr
}

func (a *airApp) cancelOutboxItem(id string) {
	if id == "" {
		return
	}
	var removedStage string
	var snapshot []outboxItem
	a.outbox.Update(func(cur []outboxItem) []outboxItem {
		next := make([]outboxItem, 0, len(cur))
		for _, it := range cur {
			if it.ID == id {
				removedStage = it.StageDir
				continue
			}
			next = append(next, it)
		}
		snapshot = next
		return next
	})
	a.persistOutbox(snapshot)
	if removedStage != "" {
		go func(dir string) { _ = os.RemoveAll(dir) }(removedStage)
	}
	a.haptic(core.HapticSelection)
}

func (a *airApp) flushOutboxForOnlinePeers(list []airpipe.PeerInfo) {
	if len(list) == 0 || a.currentBus() == nil {
		return
	}
	cur := a.outbox.GetUntracked()
	if len(cur) == 0 {
		return
	}
	onlineByHex := make(map[string]airpipe.PeerInfo, len(list))
	for _, p := range list {
		// Hold in outbox only when the remote receiver explicitly paused incoming transfers;
		// if the peer hasn't trusted us back yet (!p.TrustsMe), delivering via explicit targetID
		// cleanly negotiates a 1-tap FrameTransferOffer instead of deadlocking forever.
		if !p.AutoAccept {
			continue
		}
		onlineByHex[p.ID.Hex()] = p
	}
	if len(onlineByHex) == 0 {
		return
	}
	var ready []outboxItem
	var remaining []outboxItem
	for _, it := range cur {
		if _, ok := onlineByHex[it.TargetHex]; ok {
			ready = append(ready, it)
		} else {
			remaining = append(remaining, it)
		}
	}
	if len(ready) == 0 {
		return
	}
	a.outbox.Set(remaining)
	a.persistOutbox(remaining)

	// Deliver in chronological FIFO order (oldest first).
	for i := len(ready) - 1; i >= 0; i-- {
		it := ready[i]
		peer := onlineByHex[it.TargetHex]
		switch it.Kind {
		case "text":
			a.pushTextToTarget(peer.ID, peer.Alias, it.Text, true, false)
		case "files":
			if len(it.Names) == len(it.Paths) && len(it.Paths) > 0 {
				stageDir := it.StageDir
				out := make([]airpipe.OutgoingFile, 0, len(it.Paths))
				validPaths := make([]string, 0, len(it.Paths))
				for idx, p := range it.Paths {
					st, err := os.Stat(p)
					if err != nil || !st.Mode().IsRegular() {
						continue
					}
					fp := p
					logical := it.Names[idx]
					validPaths = append(validPaths, fp)
					out = append(out, airpipe.OutgoingFile{
						Name:    logical,
						Size:    st.Size(),
						ModUnix: st.ModTime().Unix(),
						MIME:    airpipe.GuessMIME(logical),
						Open:    func() (io.ReadCloser, error) { return os.Open(fp) },
					})
				}
				if len(out) > 0 {
					a.sendOutgoingFilesToTarget(peer.ID, peer.Alias, out, slices.Clone(validPaths), func() {
						if stageDir != "" {
							go func(dir string) { _ = os.RemoveAll(dir) }(stageDir)
						}
					})
				} else if stageDir != "" {
					go func(dir string) { _ = os.RemoveAll(dir) }(stageDir)
				}
			} else {
				stageDir := it.StageDir
				a.sendLocalPathsToTargetWithDone(peer.ID, peer.Alias, it.Paths, false, false, func() {
					if stageDir != "" {
						go func(dir string) { _ = os.RemoveAll(dir) }(stageDir)
					}
				})
			}
		}
	}
}
