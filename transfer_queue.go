package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"work.onecat.airsend/locales"
)

type speedStreamState struct {
	fileKey     string
	startedAt   time.Time
	lastAt      time.Time
	lastBytes   int64
	ewmaBPS     float64
	lastSampled bool
}

// transferSpeedMeter estimates live throughput (bytes/sec) and remaining time
// per independent (direction, peer) stream using an EWMA over incremental samples
// so parallel multi-device transfers never reset or corrupt each other's speed readout.
type transferSpeedMeter struct {
	mu      sync.Mutex
	streams map[string]*speedStreamState
}

func (m *transferSpeedMeter) Reset() {
	m.mu.Lock()
	m.streams = nil
	m.mu.Unlock()
}

func (m *transferSpeedMeter) ResetKey(streamKey string) {
	if streamKey == "" {
		return
	}
	m.mu.Lock()
	if m.streams != nil {
		delete(m.streams, streamKey)
	}
	m.mu.Unlock()
}

func (m *transferSpeedMeter) Sample(streamKey string, bytesDone, totalBytes int64, now time.Time) (bps int64, etaSec int) {
	return m.SampleForStream(streamKey, streamKey, bytesDone, totalBytes, now)
}

func (m *transferSpeedMeter) SampleForStream(bucketKey, fileKey string, bytesDone, totalBytes int64, now time.Time) (bps int64, etaSec int) {
	if bucketKey == "" {
		bucketKey = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.streams == nil {
		m.streams = make(map[string]*speedStreamState)
	}
	st := m.streams[bucketKey]
	if st == nil {
		st = &speedStreamState{
			fileKey:   fileKey,
			startedAt: now,
			lastAt:    now,
			lastBytes: bytesDone,
		}
		m.streams[bucketKey] = st
		return 0, 0
	}
	if fileKey != st.fileKey || bytesDone < st.lastBytes || st.startedAt.IsZero() {
		// Preserve prior EWMA across back-to-back files in the same peer transfer stream!
		st.fileKey = fileKey
		st.startedAt = now
		st.lastAt = now
		st.lastBytes = bytesDone
		bps = int64(st.ewmaBPS)
		if bps > 0 && totalBytes > bytesDone {
			etaSec = max(1, int(float64(totalBytes-bytesDone)/float64(bps)+0.5))
		}
		return bps, etaSec
	}

	dt := now.Sub(st.lastAt).Seconds()
	db := bytesDone - st.lastBytes
	if dt >= 0.15 && db > 0 {
		inst := float64(db) / dt
		if !st.lastSampled || st.ewmaBPS <= 0 {
			st.ewmaBPS = inst
		} else {
			st.ewmaBPS = 0.35*inst + 0.65*st.ewmaBPS
		}
		st.lastAt = now
		st.lastBytes = bytesDone
		st.lastSampled = true
	} else if !st.lastSampled {
		elapsed := now.Sub(st.startedAt).Seconds()
		if elapsed >= 0.25 && bytesDone > 0 {
			st.ewmaBPS = float64(bytesDone) / elapsed
		}
	}

	bps = int64(st.ewmaBPS)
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
	if a.shuttingDown.Load() {
		a.transferMu.Unlock()
		return
	}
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
		if a.shuttingDown.Load() || !q.running {
			q.cancel = nil
			q.jobs = nil
			q.running = false
			if a.transferQueues[targetKey] == q {
				delete(a.transferQueues, targetKey)
			}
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

		a.speedMeter.ResetKey("out:" + targetKey)
		job(ctx)
		cancel()

		a.transferMu.Lock()
		q.cancel = nil
		if a.shuttingDown.Load() || !q.running || len(q.jobs) == 0 {
			q.jobs = nil
			q.running = false
			if a.transferQueues[targetKey] == q {
				delete(a.transferQueues, targetKey)
			}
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

func (a *airApp) cancelTransferQueueForKey(targetKey string) []context.CancelFunc {
	if targetKey == "" {
		return a.cancelAllTransferQueues()
	}
	a.transferMu.Lock()
	var cancels []context.CancelFunc
	if q := a.transferQueues[targetKey]; q != nil {
		if q.cancel != nil {
			cancels = append(cancels, q.cancel)
			q.cancel = nil
		}
		q.jobs = nil
		q.running = false
		delete(a.transferQueues, targetKey)
	}
	a.refreshTransferRunningLocked()
	a.transferMu.Unlock()
	return cancels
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
