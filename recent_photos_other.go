//go:build !ios

package main

func recentPhotosAuthStatusPlatform() string {
	return "unknown"
}

func requestRecentPhotosAuthPlatform(done func(granted bool)) {
	if done != nil {
		done(false)
	}
}

func loadRecentPhotosPlatform(string, int) []recentPhotoItem {
	return nil
}

func exportRecentPhotoByID(string, string) []pickedMediaFile {
	return nil
}
