//go:build ios

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"

	"work.onecat.airsend/internal/airpipe"
)

const phAccessLevelReadWrite = int64(2)

func loadRecentPhotosPlatform(cacheDir string, limit int) []recentPhotoItem {
	if limit <= 0 || cacheDir == "" {
		return nil
	}
	initIOSMediaFrameworks()
	libCls := objc.GetClass("PHPhotoLibrary")
	assetCls := objc.GetClass("PHAsset")
	optsCls := objc.GetClass("PHFetchOptions")
	sortCls := objc.GetClass("NSSortDescriptor")
	arrCls := objc.GetClass("NSArray")
	mgrCls := objc.GetClass("PHImageManager")
	reqOptCls := objc.GetClass("PHImageRequestOptions")
	if libCls == 0 || assetCls == 0 || optsCls == 0 || sortCls == 0 || mgrCls == 0 || reqOptCls == 0 {
		return nil
	}
	// Never prompt cold on startup: only populate the strip when the user has already granted access.
	status := objc.Send[int64](objc.ID(libCls), objc.RegisterName("authorizationStatusForAccessLevel:"), phAccessLevelReadWrite)
	if status != phAuthAuthorized && status != phAuthLimited {
		return nil
	}

	_ = os.MkdirAll(cacheDir, 0o755)
	opts := objc.ID(optsCls).Send(objc.RegisterName("new"))
	defer opts.Send(objc.RegisterName("release"))
	opts.Send(objc.RegisterName("setFetchLimit:"), uint(limit))

	keyStr := nsStr("creationDate")
	sd := objc.ID(sortCls).Send(objc.RegisterName("sortDescriptorWithKey:ascending:"), keyStr, false)
	sortArr := objc.ID(arrCls).Send(objc.RegisterName("arrayWithObject:"), sd)
	opts.Send(objc.RegisterName("setSortDescriptors:"), sortArr)

	// PHAssetMediaTypeImage = 1
	fetchRes := objc.ID(assetCls).Send(objc.RegisterName("fetchAssetsWithMediaType:options:"), int64(1), opts)
	if fetchRes == 0 {
		return nil
	}
	count := objc.Send[uint](fetchRes, objc.RegisterName("count"))
	if count == 0 {
		return nil
	}

	mgr := objc.ID(mgrCls).Send(objc.RegisterName("defaultManager"))
	reqOpt := objc.ID(reqOptCls).Send(objc.RegisterName("new"))
	defer reqOpt.Send(objc.RegisterName("release"))
	reqOpt.Send(objc.RegisterName("setSynchronous:"), true)
	reqOpt.Send(objc.RegisterName("setNetworkAccessAllowed:"), false)
	// PHImageRequestOptionsDeliveryModeFastFormat = 2
	reqOpt.Send(objc.RegisterName("setDeliveryMode:"), int64(2))

	items := make([]recentPhotoItem, 0, count)
	for i := uint(0); i < count; i++ {
		asset := fetchRes.Send(objc.RegisterName("objectAtIndex:"), i)
		if asset == 0 {
			continue
		}
		idObj := asset.Send(objc.RegisterName("localIdentifier"))
		localID := goStr(idObj)
		if localID == "" {
			continue
		}
		var imgData []byte
		cb := apple.NewBlock(func(_ objc.Block, dataObj, _ objc.ID, _ int64, _ objc.ID) {
			if dataObj == 0 {
				return
			}
			n := objc.Send[uint](dataObj, objc.RegisterName("length"))
			if n == 0 || n > 16<<20 {
				return
			}
			ptr := objc.Send[unsafe.Pointer](dataObj, objc.RegisterName("bytes"))
			if ptr == nil {
				return
			}
			raw := unsafe.Slice((*byte)(ptr), n)
			imgData = make([]byte, n)
			copy(imgData, raw)
		})
		mgr.Send(objc.RegisterName("requestImageDataAndOrientationForAsset:options:resultHandler:"), asset, reqOpt, cb)
		cb.Release()
		if len(imgData) == 0 {
			continue
		}
		thumb := generateImageThumbnail(cacheDir, "", imgData)
		if thumb == "" {
			continue
		}
		items = append(items, recentPhotoItem{
			ID:        localID,
			ThumbPath: thumb,
			Name:      fmt.Sprintf("IMG_%d.jpg", i+1),
		})
	}
	return items
}

func exportRecentPhotoByID(localID, tempDir string) []pickedMediaFile {
	if localID == "" {
		return nil
	}
	initIOSMediaFrameworks()
	assetCls := objc.GetClass("PHAsset")
	arrCls := objc.GetClass("NSArray")
	resCls := objc.GetClass("PHAssetResource")
	mgrCls := objc.GetClass("PHAssetResourceManager")
	optCls := objc.GetClass("PHAssetResourceRequestOptions")
	urlCls := objc.GetClass("NSURL")
	if assetCls == 0 || arrCls == 0 || resCls == 0 || mgrCls == 0 || optCls == 0 || urlCls == 0 {
		return nil
	}

	idStr := nsStr(localID)
	idArr := objc.ID(arrCls).Send(objc.RegisterName("arrayWithObject:"), idStr)
	fetchRes := objc.ID(assetCls).Send(objc.RegisterName("fetchAssetsWithLocalIdentifiers:options:"), idArr, objc.ID(0))
	if fetchRes == 0 || objc.Send[uint](fetchRes, objc.RegisterName("count")) == 0 {
		return nil
	}
	asset := fetchRes.Send(objc.RegisterName("objectAtIndex:"), uint(0))
	resources := objc.ID(resCls).Send(objc.RegisterName("assetResourcesForAsset:"), asset)
	count := objc.Send[uint](resources, objc.RegisterName("count"))
	if count == 0 {
		return nil
	}

	var bestPhoto, bestVideo objc.ID
	var photoRank, videoRank int
	for i := uint(0); i < count; i++ {
		r := resources.Send(objc.RegisterName("objectAtIndex:"), i)
		rtype := objc.Send[int64](r, objc.RegisterName("type"))
		switch rtype {
		case phResourceTypeFullSizePhoto:
			if photoRank < 2 {
				bestPhoto, photoRank = r, 2
			}
		case phResourceTypePhoto:
			if photoRank < 1 {
				bestPhoto, photoRank = r, 1
			}
		case phResourceTypeFullPairedVid:
			if videoRank < 2 {
				bestVideo, videoRank = r, 2
			}
		case phResourceTypePairedVideo:
			if videoRank < 1 {
				bestVideo, videoRank = r, 1
			}
		}
	}
	if bestPhoto == 0 {
		return nil
	}

	if tempDir == "" {
		tempDir = os.TempDir()
	}
	itemDir := filepath.Join(tempDir, "recent-export-"+airpipe.RandomHex(5))
	if err := os.MkdirAll(itemDir, 0o755); err != nil {
		return nil
	}
	cleanup := func() { _ = os.RemoveAll(itemDir) }

	mgr := objc.ID(mgrCls).Send(objc.RegisterName("defaultManager"))
	reqOpt := objc.ID(optCls).Send(objc.RegisterName("new"))
	defer reqOpt.Send(objc.RegisterName("release"))
	reqOpt.Send(objc.RegisterName("setNetworkAccessAllowed:"), true)

	writeRes := func(res objc.ID, fallbackName string) (pickedMediaFile, bool) {
		origName := goStr(res.Send(objc.RegisterName("originalFilename")))
		if origName == "" {
			origName = fallbackName
		}
		dst := filepath.Join(itemDir, filepath.Base(origName))
		urlObj := objc.ID(urlCls).Send(objc.RegisterName("fileURLWithPath:"), nsStr(dst))
		if urlObj == 0 {
			return pickedMediaFile{}, false
		}
		var writeErr bool
		done := make(chan struct{})
		cb := apple.NewBlock(func(_ objc.Block, errObj objc.ID) {
			if errObj != 0 {
				writeErr = true
			}
			close(done)
		})
		mgr.Send(objc.RegisterName("writeDataForAssetResource:toFile:options:completionHandler:"), res, urlObj, reqOpt, cb)
		<-done
		cb.Release()
		if writeErr {
			return pickedMediaFile{}, false
		}
		st, err := os.Stat(dst)
		if err != nil || st.Size() <= 0 {
			return pickedMediaFile{}, false
		}
		return pickedMediaFile{
			Path:    dst,
			Name:    filepath.Base(dst),
			MIME:    airpipe.GuessMIME(dst),
			Size:    st.Size(),
			ModUnix: time.Now().Unix(),
			Cleanup: cleanup,
		}, true
	}

	photoItem, ok := writeRes(bestPhoto, "photo.heic")
	if !ok {
		cleanup()
		return nil
	}
	if bestVideo != 0 {
		if vidItem, ok := writeRes(bestVideo, "photo.mov"); ok {
			gid := "lp-" + airpipe.RandomHex(6)
			photoItem.GroupID = gid
			photoItem.SubRole = "photo"
			vidItem.GroupID = gid
			vidItem.SubRole = "live_video"
			vidItem.Cleanup = nil
			return []pickedMediaFile{photoItem, vidItem}
		}
	}
	return []pickedMediaFile{photoItem}
}
