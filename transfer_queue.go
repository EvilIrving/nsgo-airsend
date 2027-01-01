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

type peerTransferQueue struct {
	running bool
	cancel  context.CancelFunc
	jobs    []func(context.Context)
}

// enqueueTransferJob appends a send task to the default queue (compatibility wrapper).
func (a *airApp) enqueueTransferJob(run func(context.Context)) {
	a.enqueueTransferJobFor("default", run)
}

// enqueueTransferJobFor appends a send task to a target-isolated sequential queue.
// Sending a multi-GB video to one peer never blocks sending photos or documents to
// another peer in parallel.
func (a *airApp) enqueueTransferJobFor(targetKey string, run func(context.Context)) {
	if run == nil {
		return
	}
	if targetKey == "" {
		targetKey = "default"
	}
	a.transferMu.Lock()
	if a.transferQueues == nil {
		a.transferQueues = make(map[string]*peerTransferQueue)
	}
	q := a.transferQueues[targetKey]
	if q == nil {
		q = &peerTransferQueue{}
		a.transferQueues[targetKey] = q
	}
	if !q.running {
		q.running = true
		a.transferRunning = true
		a.transferMu.Unlock()
		go a.runPeerTransferLoop(targetKey, q, run)
		return
	}
	q.jobs = append(q.jobs, run)
	queued := a.queuedTransferCountLocked()
	a.transferMu.Unlock()

	a.cx.Post(func() {
		if cur := a.transferring.GetUntracked(); cur != nil {
			copied := *cur
			copied.Queued = queued
			a.transferring.Set(&copied)
		}
	})
}

func (a *airApp) runPeerTransferLoop(targetKey string, q *peerTransferQueue, first func(context.Context)) {
	job := first
	for job != nil {
		ctx, cancel := context.WithCancel(context.Background())
		a.transferMu.Lock()
		if a.shuttingDown.Load() {
			q.cancel = nil
			q.jobs = nil
			q.running = false
			delete(a.transferQueues, targetKey)
			a.refreshTransferRunningLocked()
			a.transferMu.Unlock()
			cancel()
			return
		}
		q.cancel = cancel
		a.transferCancel = cancel
		queued := a.queuedTransferCountLocked()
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
		q.cancel = nil
		if a.shuttingDown.Load() || len(q.jobs) == 0 {
			q.jobs = nil
			q.running = false
			delete(a.transferQueues, targetKey)
			a.refreshTransferRunningLocked()
			a.transferMu.Unlock()
			return
		}
		job = q.jobs[0]
		q.jobs[0] = nil
		q.jobs = q.jobs[1:]
		a.transferMu.Unlock()
	}
}

func (a *airApp) queuedTransferCountLocked() int {
	total := 0
	for _, q := range a.transferQueues {
		total += len(q.jobs)
	}
	return total
}

func (a *airApp) refreshTransferRunningLocked() {
	anyRunning := false
	var latestCancel context.CancelFunc
	for _, q := range a.transferQueues {
		if q.running {
			anyRunning = true
			if q.cancel != nil {
				latestCancel = q.cancel
			}
		}
	}
	a.transferRunning = anyRunning
	a.transferCancel = latestCancel
}

func (a *airApp) queuedTransferCount() int {
	a.transferMu.Lock()
	n := a.queuedTransferCountLocked()
	a.transferMu.Unlock()
	return n
}

func (a *airApp) cancelAllTransferQueues() []context.CancelFunc {
	a.transferMu.Lock()
	var cancels []context.CancelFunc
	for k, q := range a.transferQueues {
		if q.cancel != nil {
			cancels = append(cancels, q.cancel)
			q.cancel = nil
		}
		q.jobs = nil
		q.running = false
		delete(a.transferQueues, k)
	}
	if a.transferCancel != nil {
		cancels = append(cancels, a.transferCancel)
		a.transferCancel = nil
	}
	a.transferRunning = false
	a.transferMu.Unlock()
	return cancels
}
