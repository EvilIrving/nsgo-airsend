//go:build darwin && !ios

package main

import (
	"strings"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// macOS NSDragPboard inspection prevents dragging regular app windows, split-screen
// title bars, or browser tabs near the notch from misfiring the AirSend drop island.
// Only genuine OS drag sessions whose drag pasteboard contains files, images, or URLs
// return a fresh changeCount with transferable payload.
var (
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
	if nsPasteboardCls != 0 {
		return
	}
	nsPasteboardCls = objc.GetClass("NSPasteboard")
	nsStringCls = objc.GetClass("NSString")
	selPasteboardWithName = objc.RegisterName("pasteboardWithName:")
	selChangeCount = objc.RegisterName("changeCount")
	selTypes = objc.RegisterName("types")
	selCount = objc.RegisterName("count")
	selObjectAtIndex = objc.RegisterName("objectAtIndex:")
	selUTF8String = objc.RegisterName("UTF8String")
	selStringWithUTF8 = objc.RegisterName("stringWithUTF8String:")
}

func platformDragPasteboardState() (supported bool, changeCount int64, hasTransferable bool) {
	initDarwinDragInspect()
	if nsPasteboardCls == 0 || nsStringCls == 0 {
		return false, 0, true
	}
	nameObj := objc.ID(nsStringCls).Send(selStringWithUTF8, "Apple CFPasteboard drag")
	if nameObj == 0 {
		return false, 0, true
	}
	pb := objc.ID(nsPasteboardCls).Send(selPasteboardWithName, nameObj)
	if pb == 0 {
		return false, 0, true
	}
	cnt := objc.Send[int64](pb, selChangeCount)
	typesArr := pb.Send(selTypes)
	if typesArr == 0 {
		return true, cnt, false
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
		if strings.Contains(t, "file-url") ||
			strings.Contains(t, "filenames") ||
			strings.Contains(t, "filepromise") ||
			strings.Contains(t, "public.image") ||
			strings.Contains(t, "public.png") ||
			strings.Contains(t, "public.jpeg") ||
			strings.Contains(t, "public.tiff") ||
			strings.Contains(t, "public.heic") ||
			strings.Contains(t, "public.url") {
			return true, cnt, true
		}
	}
	return true, cnt, false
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
