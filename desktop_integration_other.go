//go:build (!darwin && !windows && !linux) || ios || android

package main

func desktopContextMenuSupported() bool  { return false }
func desktopContextMenuInstalled() bool  { return false }
func installDesktopContextMenu() error   { return nil }
func uninstallDesktopContextMenu() error { return nil }
