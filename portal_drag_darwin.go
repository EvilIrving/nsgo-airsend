//go:build darwin && !ios

package main

import (
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"
)

// macOS NSDragPboard inspection prevents dragging regular app windows, split-screen
// title bars, or browser tabs near the notch from misfiring the AirSend drop island.
// Only genuine OS file drag sessions whose drag pasteboard contains file URLs return
// a fresh changeCount with transferable payload.
var (
	darwinDragOnce        sync.Once
	nsPasteboardCls       objc.Class
	selPasteboardWithName objc.SEL
	selChangeCount        objc.SEL
	selTypes              objc.SEL
	selCount              objc.SEL
	selObjectAtIndex      objc.SEL
	selUTF8String         objc.SEL
	nsStringCls           objc.Class
	selStringWithUTF8     objc.SEL
)

func initDarwinDragInspect() {
	darwinDragOnce.Do(func() {
		nsPasteboardCls = objc.GetClass("NSPasteboard")
		nsStringCls = objc.GetClass("NSString")
		selPasteboardWithName = objc.RegisterName("pasteboardWithName:")
		selChangeCount = objc.RegisterName("changeCount")
		selTypes = objc.RegisterName("types")
		selCount = objc.RegisterName("count")
		selObjectAtIndex = objc.RegisterName("objectAtIndex:")
		selUTF8String = objc.RegisterName("UTF8String")
		selStringWithUTF8 = objc.RegisterName("stringWithUTF8String:")
	})
}

func platformDragPasteboardState() (supported bool, changeCount int64, hasTransferable bool) {
	initDarwinDragInspect()
	if nsPasteboardCls == 0 || nsStringCls == 0 {
		return false, 0, false
	}
	apple.WithAutoreleasePool(func() {
		nameObj := objc.ID(nsStringCls).Send(selStringWithUTF8, "Apple CFPasteboard drag")
		if nameObj == 0 {
			return
		}
		pb := objc.ID(nsPasteboardCls).Send(selPasteboardWithName, nameObj)
		if pb == 0 {
			return
		}
		supported = true
		changeCount = objc.Send[int64](pb, selChangeCount)
		typesArr := pb.Send(selTypes)
		if typesArr == 0 {
			return
		}
		n := objc.Send[uint64](typesArr, selCount)
		for i := uint64(0); i < n && i < 32; i++ {
			item := typesArr.Send(selObjectAtIndex, i)
			if item == 0 {
				continue
			}
			cstr := objc.Send[*byte](item, selUTF8String)
			if cstr == nil {
				continue
			}
			t := strings.ToLower(cStringToGo(cstr, 128))
			if strings.Contains(t, "file-url") || strings.Contains(t, "filenames") {
				hasTransferable = true
				return
			}
		}
	})
	return supported, changeCount, hasTransferable
}

func cStringToGo(p *byte, maxLen int) string {
	if p == nil || maxLen <= 0 {
		return ""
	}
	buf := make([]byte, 0, 32)
	for i := 0; i < maxLen; i++ {
		b := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}
