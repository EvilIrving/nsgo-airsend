package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"work.onecat.airsend/locales"
)

// transferSpeedMeter estimates live throughput (bytes/sec) and remaining time
// using an EWMA over incremental progress samples so large file progress bars
// stay smooth without jitter.
type transferSpeedMeter struct {
	mu          sync.Mutex
	key         string
	startedAt   time.Time
	lastAt      time.Time
	lastBytes   int64
	ewmaBPS     float64
	lastSampled bool
}

func (m *transferSpeedMeter) Reset() {
	m.mu.Lock()
	m.key = ""
	m.startedAt = time.Time{}
	m.lastAt = time.Time{}
	m.lastBytes = 0
	m.ewmaBPS = 0
	m.lastSampled = false
	m.mu.Unlock()
}

func (m *transferSpeedMeter) Sample(key string, bytesDone, totalBytes int64, now time.Time) (bps int64, etaSec int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if key != m.key || bytesDone < m.lastBytes || m.startedAt.IsZero() {
		m.key = key
		m.startedAt = now
		m.lastAt = now
		m.lastBytes = bytesDone
		m.ewmaBPS = 0
		m.lastSampled = false
		return 0, 0
	}

	dt := now.Sub(m.lastAt).Seconds()
	db := bytesDone - m.lastBytes
	if dt >= 0.15 && db > 0 {
		inst := float64(db) / dt
		if !m.lastSampled || m.ewmaBPS <= 0 {
			m.ewmaBPS = inst
		} else {
			m.ewmaBPS = 0.35*inst + 0.65*m.ewmaBPS
		}
		m.lastAt = now
		m.lastBytes = bytesDone
		m.lastSampled = true
	} else if !m.lastSampled {
		elapsed := now.Sub(m.startedAt).Seconds()
		if elapsed >= 0.25 && bytesDone > 0 {
			m.ewmaBPS = float64(bytesDone) / elapsed
		}
	}

	bps = int64(m.ewmaBPS)
	if bps > 0 && totalBytes > bytesDone {
		rem := float64(totalBytes-bytesDone) / float64(bps)
		etaSec = int(rem + 0.5)
		if etaSec < 1 {
			etaSec = 1
		}
	}
	return bps, etaSec
}

func formatSpeed(bps int64) string {
	if bps <= 0 {
		return ""
	}
	return formatSize(bps) + "/s"
}

func formatETA(cx *core.Scope, sec int) string {
	if sec <= 0 {
		return ""
	}
	if sec < 60 {
		return locales.EtaSeconds(cx, fmt.Sprintf("%d", sec))
	}
	return locales.EtaMinutes(cx, fmt.Sprintf("%d", sec/60), fmt.Sprintf("%d", sec%60))
}

// enqueueTransferJob appends a send task to the sequential transfer queue.
// Unlike cancelling the in-flight transfer, consecutive drops or selections
// run back-to-back without interrupting work already in progress.
func (a *airApp) enqueueTransferJob(run func(ctx context.Context)) {
	if run == nil {
		return
	}
	a.transferMu.Lock()
	if !a.transferRunning {
		a.transferRunning = true
		a.transferMu.Unlock()
		go a.runTransferLoop(run)
		return
	}
	a.transferQueue = append(a.transferQueue, run)
	queued := len(a.transferQueue)
	a.transferMu.Unlock()

	a.cx.Post(func() {
		if cur := a.transferring.GetUntracked(); cur != nil {
			copied := *cur
			copied.Queued = queued
			a.transferring.Set(&copied)
		}
	})
}

func (a *airApp) runTransferLoop(first func(ctx context.Context)) {
	job := first
	for job != nil {
		ctx, cancel := context.WithCancel(context.Background())
		a.transferMu.Lock()
		if a.shuttingDown.Load() {
			a.transferCancel = nil
			a.transferQueue = nil
			a.transferRunning = false
			a.transferMu.Unlock()
			cancel()
			return
		}
		a.transferCancel = cancel
		queued := len(a.transferQueue)
		a.transferMu.Unlock()

		a.cx.Post(func() {
			if cur := a.transferring.GetUntracked(); cur != nil && cur.Queued != queued {
				copied := *cur
				copied.Queued = queued
				a.transferring.Set(&copied)
			}
		})

		a.speedMeter.Reset()
		job(ctx)
		cancel()

		a.transferMu.Lock()
		a.transferCancel = nil
		if a.shuttingDown.Load() || len(a.transferQueue) == 0 {
			a.transferQueue = nil
			a.transferRunning = false
			a.transferMu.Unlock()
			return
		}
		job = a.transferQueue[0]
		a.transferQueue[0] = nil
		a.transferQueue = a.transferQueue[1:]
		a.transferMu.Unlock()
	}
}

func (a *airApp) queuedTransferCount() int {
	a.transferMu.Lock()
	n := len(a.transferQueue)
	a.transferMu.Unlock()
	return n
}
