//go:build !ios

package main

func loadRecentPhotosPlatform(string, int) []recentPhotoItem {
	return nil
}

func exportRecentPhotoByID(string, string) []pickedMediaFile {
	return nil
}
