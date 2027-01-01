//go:build !darwin || ios

package main

func platformDragPasteboardState() (supported bool, changeCount int64, hasTransferable bool) {
	return false, 0, false
}
