package main

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"work.onecat.airsend/internal/airpipe"
)

func (a *airApp) postAndWait(timeout time.Duration, fn func()) error {
	if a == nil || a.shuttingDown.Load() || a.cx == nil || a.cx.Disposed() {
		return errors.New("app shutting down")
	}
	done := make(chan struct{})
	a.cx.Post(func() {
		defer close(done)
		if !a.shuttingDown.Load() {
			fn()
		}
	})
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		return errors.New("ui dispatch timeout")
	}
}

// offlineTrustedPeersOnUI must be called on the UI scope goroutine (inside a.cx.Post).
func (a *airApp) offlineTrustedPeersOnUI() []airpipe.IPCSleepingPeer {
	pr := a.prefs.GetUntracked()
	if len(pr.TrustedPeers) == 0 {
		return nil
	}
	online := make(map[string]bool)
	if b := a.currentBus(); b != nil {
		for _, p := range b.Peers() {
			online[p.ID.Hex()] = true
		}
	}
	out := make([]airpipe.IPCSleepingPeer, 0, len(pr.TrustedPeers))
	for hexID, alias := range pr.TrustedPeers {
		if online[hexID] {
			continue
		}
		name := strings.TrimSpace(alias)
		if name == "" {
			name = shortPeerCode(hexID)
		}
		out = append(out, airpipe.IPCSleepingPeer{ID: hexID, Alias: name})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// resolveSleepingPeerOnUI must be called on the UI scope goroutine (inside a.cx.Post).
func (a *airApp) resolveSleepingPeerOnUI(query string) (hexID, alias string, err error) {
	list := a.offlineTrustedPeersOnUI()
	if len(list) == 0 {
		return "", "", errors.New("no sleeping trusted devices available for outbox")
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		pr := a.prefs.GetUntracked()
		if pr.ManualSingleTarget {
			return "", "", errors.New("target confirmation required; pass --peer")
		}
		if b := a.currentBus(); b != nil && b.PeerCount() > 0 {
			return "", "", errors.New("online peers exist; specify --peer to queue for a sleeping device")
		}
		if len(list) == 1 {
			return list[0].ID, list[0].Alias, nil
		}
		return "", "", errors.New("multiple sleeping trusted devices; specify --peer")
	}
	var exact, sub []airpipe.IPCSleepingPeer
	for _, sp := range list {
		idLower := strings.ToLower(sp.ID)
		aliasLower := strings.ToLower(sp.Alias)
		if idLower == q || (len(q) >= 6 && strings.HasPrefix(idLower, q)) || aliasLower == q {
			exact = append(exact, sp)
		} else if strings.Contains(aliasLower, q) {
			sub = append(sub, sp)
		}
	}
	for _, bucket := range [][]airpipe.IPCSleepingPeer{exact, sub} {
		if len(bucket) == 1 {
			return bucket[0].ID, bucket[0].Alias, nil
		}
		if len(bucket) > 1 {
			return "", "", fmt.Errorf("ambiguous sleeping peer %q", query)
		}
	}
	return "", "", fmt.Errorf("sleeping trusted peer %q not found", query)
}

func (a *airApp) ipcHooks() airpipe.IPCHooks {
	return airpipe.IPCHooks{
		Status: func() airpipe.IPCStatus {
			var st airpipe.IPCStatus
			_ = a.postAndWait(3*time.Second, func() {
				pr := a.prefs.GetUntracked()
				now := time.Now().Unix()
				var clipUntil, tempUntil int64
				if u := a.clipPauseUntilUnix.Load(); u > now {
					clipUntil = u
				}
				if u := a.tempOpenUntilUnix.Load(); u > now {
					tempUntil = u
				}
				var nodeID string
				var port, peerCount int
				if b := a.currentBus(); b != nil {
					nodeID = b.NodeID().Hex()
					port = b.Port()
					peerCount = b.PeerCount()
				}
				alias, _ := a.aliasAtomic.Load().(string)
				if strings.TrimSpace(alias) == "" {
					alias = pr.Alias
				}
				st = airpipe.IPCStatus{
					NodeID:               nodeID,
					Alias:                alias,
					Platform:             a.plat,
					Model:                a.model,
					Port:                 port,
					Addresses:            localDisplayAddresses(),
					ReceiveDir:           a.receiveDir(),
					AutoAccept:           pr.AutoAccept,
					AutoClipboard:        pr.AutoClipboard,
					ClipboardPausedUntil: clipUntil,
					RequireTrust:         pr.requireTrustEnabled(),
					TempOpenUntil:        tempUntil,
					ConnectedPeers:       peerCount,
					OutboxCount:          len(a.outbox.GetUntracked()),
				}
			})
			return st
		},
		SleepingPeers: func() []airpipe.IPCSleepingPeer {
			var out []airpipe.IPCSleepingPeer
			_ = a.postAndWait(3*time.Second, func() {
				out = a.offlineTrustedPeersOnUI()
			})
			return out
		},
		RememberEndpoint: func(addr string) {
			if a != nil && !a.shuttingDown.Load() && a.cx != nil && !a.cx.Disposed() {
				a.cx.Post(func() {
					if !a.shuttingDown.Load() {
						a.rememberEndpoint(addr)
					}
				})
			}
		},
		UntrustPeer: func(query string) (string, string, error) {
			var outID, outAlias string
			var fnErr error
			if err := a.postAndWait(3*time.Second, func() {
				q := strings.ToLower(strings.TrimSpace(query))
				pr := a.prefs.GetUntracked()
				type cand struct {
					id    string
					alias string
					plat  string
				}
				seen := map[string]cand{}
				for id, name := range pr.TrustedPeers {
					seen[id] = cand{id: id, alias: name}
				}
				if b := a.currentBus(); b != nil {
					for _, p := range b.Peers() {
						hexID := p.ID.Hex()
						if c, ok := seen[hexID]; ok {
							if p.Alias != "" {
								c.alias = p.Alias
							}
							c.plat = p.Platform
							seen[hexID] = c
						}
					}
				}
				var exact, plat, sub []cand
				for _, c := range seen {
					idL := strings.ToLower(c.id)
					alL := strings.ToLower(c.alias)
					plL := strings.ToLower(c.plat)
					if idL == q || (len(q) >= 6 && strings.HasPrefix(idL, q)) || alL == q {
						exact = append(exact, c)
					} else if plL != "" && plL == q {
						plat = append(plat, c)
					} else if strings.Contains(alL, q) || (plL != "" && strings.Contains(plL, q)) {
						sub = append(sub, c)
					}
				}
				var chosen *cand
				for _, bucket := range [][]cand{exact, plat, sub} {
					if len(bucket) == 1 {
						cp := bucket[0]
						chosen = &cp
						break
					}
					if len(bucket) > 1 {
						fnErr = fmt.Errorf("ambiguous trusted peer %q", query)
						return
					}
				}
				if chosen == nil {
					fnErr = fmt.Errorf("trusted peer %q not found", query)
					return
				}
				a.untrustPeer(chosen.id)
				outID, outAlias = chosen.id, chosen.alias
			}); err != nil {
				return "", "", err
			}
			return outID, outAlias, fnErr
		},
		EnqueueOutboxText: func(peerQuery, text string) (string, string, string, error) {
			var hexID, alias, outID string
			var fnErr error
			if err := a.postAndWait(5*time.Second, func() {
				hexID, alias, fnErr = a.resolveSleepingPeerOnUI(peerQuery)
				if fnErr != nil {
					return
				}
				a.enqueueOutboxText(hexID, alias, text)
				if cur := a.outbox.GetUntracked(); len(cur) > 0 {
					outID = cur[0].ID
				}
			}); err != nil {
				return "", "", "", err
			}
			return hexID, alias, outID, fnErr
		},
		EnqueueOutboxFiles: func(peerQuery string, files []airpipe.OutgoingFile, localPaths []string) (string, string, string, error) {
			var hexID, alias string
			var fnErr error
			stagedDone := make(chan string, 1)
			if err := a.postAndWait(5*time.Second, func() {
				hexID, alias, fnErr = a.resolveSleepingPeerOnUI(peerQuery)
				if fnErr != nil {
					return
				}
				a.enqueueOutboxOutgoingFiles(hexID, alias, files, localPaths, func() {
					id := ""
					for _, it := range a.outbox.GetUntracked() {
						if it.TargetHex == hexID {
							id = it.ID
							break
						}
					}
					select {
					case stagedDone <- id:
					default:
					}
				})
			}); err != nil {
				return "", "", "", err
			}
			if fnErr != nil {
				return "", "", "", fnErr
			}
			select {
			case outID := <-stagedDone:
				return hexID, alias, outID, nil
			case <-time.After(2 * time.Minute):
				return "", "", "", errors.New("outbox staging timeout")
			}
		},
		ListFeed: func() []airpipe.IPCFeedItem {
			var out []airpipe.IPCFeedItem
			_ = a.postAndWait(3*time.Second, func() {
				cur := a.feed.GetUntracked()
				out = make([]airpipe.IPCFeedItem, 0, len(cur))
				for _, it := range cur {
					var children []airpipe.IPCFeedChild
					if len(it.BatchChildren) > 0 {
						children = make([]airpipe.IPCFeedChild, 0, len(it.BatchChildren))
						for _, ch := range it.BatchChildren {
							children = append(children, airpipe.IPCFeedChild{
								Title: ch.Title,
								Kind:  ch.Kind,
								Path:  ch.Path,
								URI:   ch.URI,
								Size:  ch.Size,
							})
						}
					}
					out = append(out, airpipe.IPCFeedItem{
						ID:         it.ID,
						Kind:       it.Kind,
						Direction:  it.Direction,
						PeerAlias:  it.PeerAlias,
						Title:      it.Title,
						Text:       it.Text,
						URL:        it.URL,
						Path:       it.Path,
						URI:        it.URI,
						Size:       it.Size,
						At:         it.At,
						BatchCount: it.BatchCount,
						BatchDir:   it.BatchDir,
						AutoClip:   it.AutoClip,
						Children:   children,
					})
				}
			})
			return out
		},
		ListOutbox: func() []airpipe.IPCOutboxItem {
			var out []airpipe.IPCOutboxItem
			_ = a.postAndWait(3*time.Second, func() {
				cur := a.outbox.GetUntracked()
				out = make([]airpipe.IPCOutboxItem, 0, len(cur))
				for _, it := range cur {
					out = append(out, airpipe.IPCOutboxItem{
						ID:          it.ID,
						TargetID:    it.TargetHex,
						TargetAlias: it.TargetAlias,
						Kind:        it.Kind,
						Title:       it.Title,
						Text:        it.Text,
						Paths:       slices.Clone(it.Paths),
						Size:        it.Size,
						At:          it.At,
					})
				}
			})
			return out
		},
		CancelOutbox: func(id string) (bool, error) {
			var removed bool
			if err := a.postAndWait(3*time.Second, func() {
				for _, it := range a.outbox.GetUntracked() {
					if it.ID == id {
						removed = true
						break
					}
				}
				if removed {
					a.cancelOutboxItem(id)
				}
			}); err != nil {
				return false, err
			}
			return removed, nil
		},
	}
}
