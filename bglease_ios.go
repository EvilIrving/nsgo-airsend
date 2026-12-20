//go:build ios

package main

import (
	"sync"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"
)

const uiBackgroundTaskInvalid = ^uintptr(0)

// iosBackgroundLease acquires UIApplication.beginBackgroundTaskWithName:expirationHandler:
// when AirSend enters the iOS background or runs an active transfer, keeping Go goroutines
// and TLS 1.3 sockets alive for the full system grace window (~30–180s) and cleanly closing
// sockets right before iOS freezes the process.
type iosBackgroundLease struct {
	mu     sync.Mutex
	taskID uintptr
}

func newPlatformBackgroundLease() *iosBackgroundLease {
	return &iosBackgroundLease{taskID: uiBackgroundTaskInvalid}
}

func (l *iosBackgroundLease) Acquire(onExpiring func()) {
	apple.OnMain(func() {
		l.mu.Lock()
		if l.taskID != uiBackgroundTaskInvalid {
			l.mu.Unlock()
			return
		}
		l.mu.Unlock()

		uiAppClass := objc.GetClass("UIApplication")
		if uiAppClass == 0 {
			return
		}
		app := objc.ID(uiAppClass).Send(objc.RegisterName("sharedApplication"))
		if app == 0 {
			return
		}
		beginSel := objc.RegisterName("beginBackgroundTaskWithName:expirationHandler:")
		endSel := objc.RegisterName("endBackgroundTask:")

		var block objc.Block
		block = apple.NewBlock(func(objc.Block) {
			if onExpiring != nil {
				go onExpiring()
			}
			apple.OnMain(func() {
				l.mu.Lock()
				id := l.taskID
				l.taskID = uiBackgroundTaskInvalid
				l.mu.Unlock()
				if id != uiBackgroundTaskInvalid {
					app.Send(endSel, id)
				}
			})
		})

		nsStrClass := objc.GetClass("NSString")
		nameObj := objc.ID(nsStrClass).Send(objc.RegisterName("stringWithUTF8String:"), "AirPipeTunnel")
		tid := objc.Send[uintptr](app, beginSel, nameObj, block)
		block.Release()

		if tid == uiBackgroundTaskInvalid || tid == 0 {
			return
		}
		l.mu.Lock()
		if l.taskID != uiBackgroundTaskInvalid {
			old := l.taskID
			l.taskID = tid
			l.mu.Unlock()
			app.Send(endSel, old)
			return
		}
		l.taskID = tid
		l.mu.Unlock()
	})
}

func (l *iosBackgroundLease) Release() {
	apple.OnMain(func() {
		l.mu.Lock()
		id := l.taskID
		l.taskID = uiBackgroundTaskInvalid
		l.mu.Unlock()
		if id == uiBackgroundTaskInvalid || id == 0 {
			return
		}
		uiAppClass := objc.GetClass("UIApplication")
		if uiAppClass == 0 {
			return
		}
		app := objc.ID(uiAppClass).Send(objc.RegisterName("sharedApplication"))
		if app != 0 {
			app.Send(objc.RegisterName("endBackgroundTask:"), id)
		}
	})
}
