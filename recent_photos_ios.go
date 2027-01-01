//go:build ios

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"

	"work.onecat.airsend/internal/airpipe"
)

const phAccessLevelReadWrite = int64(2)

var (
	iosThumbOnce              sync.Once
	cgImgSrcCreateWithData    func(data, options uintptr) uintptr
	cgImgSrcCreateThumbnailAt func(isrc, index, options uintptr) uintptr
	cgImgDestAddImage         func(idst, image, properties uintptr)
)

func initIOSThumbnailFunctions() {
	initIOSMediaFrameworks()
	iosThumbOnce.Do(func() {
		if iioLib, err := purego.Dlopen("/System/Library/Frameworks/ImageIO.framework/ImageIO", purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil && iioLib != 0 {
			if sym, err := purego.Dlsym(iioLib, "CGImageSourceCreateWithData"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImgSrcCreateWithData, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageSourceCreateThumbnailAtIndex"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImgSrcCreateThumbnailAt, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageDestinationAddImage"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImgDestAddImage, sym)
			}
		}
	})
}

func recentPhotosAuthStatusPlatform() string {
	initIOSMediaFrameworks()
	libCls := objc.GetClass("PHPhotoLibrary")
	if libCls == 0 {
		return "denied"
	}
	status := objc.Send[int64](objc.ID(libCls), objc.RegisterName("authorizationStatusForAccessLevel:"), phAccessLevelReadWrite)
	switch status {
	case phAuthAuthorized, phAuthLimited:
		return "granted"
	case phAuthNotDetermined:
		return "not_determined"
	default:
		return "denied"
	}
}

func requestRecentPhotosAuthPlatform(done func(granted bool)) {
	initIOSMediaFrameworks()
	libCls := objc.GetClass("PHPhotoLibrary")
	if libCls == 0 {
		if done != nil {
			done(false)
		}
		return
	}
	permCh := make(chan int64, 1)
	var permBlk objc.Block
	permBlk = apple.NewBlock(func(_ objc.Block, st int64) {
		permCh <- st
	})
	objc.ID(libCls).Send(objc.RegisterName("requestAuthorizationForAccessLevel:handler:"), phAccessLevelReadWrite, permBlk)
	go func() {
		st := <-permCh
		permBlk.Release()
		if done != nil {
			done(st == phAuthAuthorized || st == phAuthLimited)
		}
	}()
}

// writeIOSImageDataThumbnail decodes HEIC, ProRAW/DNG, JPEG, PNG, and WebP bytes natively
// via Apple ImageIO (honoring EXIF orientation) into a compact cached JPEG preview.
func writeIOSImageDataThumbnail(cacheDir string, dataObj objc.ID) string {
	if cacheDir == "" || dataObj == 0 {
		return ""
	}
	dst := filepath.Join(cacheDir, fmt.Sprintf("thumb-%d-%s.jpg", time.Now().UnixNano(), airpipe.RandomHex(4)))
	out := writeIOSImageDataThumbnailToPath(dst, dataObj)
	if out != "" {
		pruneDirByModTime(cacheDir, maxThumbCacheFiles)
	}
	return out
}

func writeIOSImageDataThumbnailToPath(dst string, dataObj objc.ID) string {
	if dst == "" || dataObj == 0 {
		return ""
	}
	initIOSThumbnailFunctions()
	if cgImgSrcCreateWithData == nil || cgImgSrcCreateThumbnailAt == nil || cgImageDestCreateWithURL == nil || cgImgDestAddImage == nil || cgImageDestFinalize == nil || cfRelease == nil {
		return ""
	}
	urlCls := objc.GetClass("NSURL")
	dictCls := objc.GetClass("NSMutableDictionary")
	numCls := objc.GetClass("NSNumber")
	if urlCls == 0 || dictCls == 0 || numCls == 0 {
		return ""
	}
	isrc := cgImgSrcCreateWithData(uintptr(dataObj), 0)
	if isrc == 0 {
		return ""
	}
	defer cfRelease(isrc)

	opts := objc.ID(dictCls).Send(objc.RegisterName("dictionaryWithCapacity:"), uint(3))
	yesNum := objc.ID(numCls).Send(objc.RegisterName("numberWithBool:"), true)
	maxPxNum := objc.ID(numCls).Send(objc.RegisterName("numberWithInt:"), int32(thumbMaxEdge))
	opts.Send(objc.RegisterName("setObject:forKey:"), yesNum, nsStr("kCGImageSourceCreateThumbnailFromImageAlways"))
	opts.Send(objc.RegisterName("setObject:forKey:"), yesNum, nsStr("kCGImageSourceCreateThumbnailWithTransform"))
	opts.Send(objc.RegisterName("setObject:forKey:"), maxPxNum, nsStr("kCGImageSourceThumbnailMaxPixelSize"))

	cgThumb := cgImgSrcCreateThumbnailAt(isrc, 0, uintptr(opts))
	if cgThumb == 0 {
		return ""
	}
	defer cfRelease(cgThumb)

	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	tmpDst := dst + ".tmp"
	dstURL := objc.ID(urlCls).Send(objc.RegisterName("fileURLWithPath:"), nsStr(tmpDst))
	if dstURL == 0 {
		return ""
	}
	idst := cgImageDestCreateWithURL(uintptr(dstURL), uintptr(nsStr("public.jpeg")), 1, 0)
	if idst == 0 {
		return ""
	}
	cgImgDestAddImage(idst, cgThumb, 0)
	ok := cgImageDestFinalize(idst)
	cfRelease(idst)
	if !ok {
		_ = os.Remove(tmpDst)
		return ""
	}
	if err := os.Rename(tmpDst, dst); err != nil {
		_ = os.Remove(tmpDst)
		return ""
	}
	return dst
}

func primaryAssetFilename(asset objc.ID, fallback string) string {
	resCls := objc.GetClass("PHAssetResource")
	if resCls == 0 || asset == 0 {
		return fallback
	}
	resources := objc.ID(resCls).Send(objc.RegisterName("assetResourcesForAsset:"), asset)
	if resources == 0 {
		return fallback
	}
	cnt := objc.Send[uint](resources, objc.RegisterName("count"))
	for i := uint(0); i < cnt; i++ {
		r := resources.Send(objc.RegisterName("objectAtIndex:"), i)
		if r == 0 {
			continue
		}
		rt := objc.Send[int64](r, objc.RegisterName("type"))
		if rt == phResourceTypeFullSizePhoto || rt == phResourceTypePhoto {
			if n := assetResourceFilename(r); n != "" {
				return n
			}
		}
	}
	if cnt > 0 {
		if n := assetResourceFilename(resources.Send(objc.RegisterName("objectAtIndex:"), uint(0))); n != "" {
			return n
		}
	}
	return fallback
}

func assetCreationUnix(asset objc.ID) int64 {
	if asset == 0 {
		return time.Now().Unix()
	}
	dateObj := asset.Send(objc.RegisterName("creationDate"))
	if dateObj == 0 {
		return time.Now().Unix()
	}
	sec := objc.Send[float64](dateObj, objc.RegisterName("timeIntervalSince1970"))
	if sec > 100000 {
		return int64(sec)
	}
	return time.Now().Unix()
}

func loadRecentPhotosPlatform(cacheDir string, limit int) []recentPhotoItem {
	if limit <= 0 || cacheDir == "" {
		return nil
	}
	var items []recentPhotoItem
	apple.WithAutoreleasePool(func() {
		initIOSThumbnailFunctions()
		libCls := objc.GetClass("PHPhotoLibrary")
		assetCls := objc.GetClass("PHAsset")
		optsCls := objc.GetClass("PHFetchOptions")
		sortCls := objc.GetClass("NSSortDescriptor")
		arrCls := objc.GetClass("NSArray")
		mgrCls := objc.GetClass("PHImageManager")
		reqOptCls := objc.GetClass("PHImageRequestOptions")
		if libCls == 0 || assetCls == 0 || optsCls == 0 || sortCls == 0 || mgrCls == 0 || reqOptCls == 0 {
			return
		}
		// Never prompt cold on startup: only populate the strip when the user has granted full or limited access.
		status := objc.Send[int64](objc.ID(libCls), objc.RegisterName("authorizationStatusForAccessLevel:"), phAccessLevelReadWrite)
		if status != phAuthAuthorized && status != phAuthLimited {
			return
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
			return
		}
		count := objc.Send[uint](fetchRes, objc.RegisterName("count"))
		if count == 0 {
			return
		}

		mgr := objc.ID(mgrCls).Send(objc.RegisterName("defaultManager"))
		reqOpt := objc.ID(reqOptCls).Send(objc.RegisterName("new"))
		defer reqOpt.Send(objc.RegisterName("release"))
		reqOpt.Send(objc.RegisterName("setSynchronous:"), true)
		reqOpt.Send(objc.RegisterName("setNetworkAccessAllowed:"), false)
		// PHImageRequestOptionsDeliveryModeFastFormat = 2
		reqOpt.Send(objc.RegisterName("setDeliveryMode:"), int64(2))

		items = make([]recentPhotoItem, 0, count)
		for i := uint(0); i < count; i++ {
			apple.WithAutoreleasePool(func() {
				asset := fetchRes.Send(objc.RegisterName("objectAtIndex:"), i)
				if asset == 0 {
					return
				}
				idObj := asset.Send(objc.RegisterName("localIdentifier"))
				localID := goStr(idObj)
				if localID == "" {
					return
				}
				modUnix := assetCreationUnix(asset)
				sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", localID, modUnix)))
				cachedDst := filepath.Join(cacheDir, fmt.Sprintf("recent-%x.jpg", sum[:8]))
				thumb := ""
				if hasLocalFile(cachedDst) {
					thumb = cachedDst
				} else {
					cb := apple.NewBlock(func(_ objc.Block, dataObj, _ objc.ID, _ int64, _ objc.ID) {
						if dataObj == 0 {
							return
						}
						n := objc.Send[uint](dataObj, objc.RegisterName("length"))
						if n == 0 || n > maxThumbSourceSize {
							return
						}
						thumb = writeIOSImageDataThumbnailToPath(cachedDst, dataObj)
					})
					mgr.Send(objc.RegisterName("requestImageDataAndOrientationForAsset:options:resultHandler:"), asset, reqOpt, cb)
					cb.Release()
				}
				if thumb == "" {
					return
				}
				items = append(items, recentPhotoItem{
					ID:        localID,
					ThumbPath: thumb,
					ModUnix:   modUnix,
				})
			})
		}
	})
	return items
}

func exportRecentPhotoByID(localID, tempDir string) []pickedMediaFile {
	if localID == "" {
		return nil
	}
	var out []pickedMediaFile
	apple.WithAutoreleasePool(func() {
		initIOSMediaFrameworks()
		assetCls := objc.GetClass("PHAsset")
		arrCls := objc.GetClass("NSArray")
		resCls := objc.GetClass("PHAssetResource")
		mgrCls := objc.GetClass("PHAssetResourceManager")
		optCls := objc.GetClass("PHAssetResourceRequestOptions")
		urlCls := objc.GetClass("NSURL")
		if assetCls == 0 || arrCls == 0 || resCls == 0 || mgrCls == 0 || optCls == 0 || urlCls == 0 {
			return
		}

		idStr := nsStr(localID)
		idArr := objc.ID(arrCls).Send(objc.RegisterName("arrayWithObject:"), idStr)
		fetchRes := objc.ID(assetCls).Send(objc.RegisterName("fetchAssetsWithLocalIdentifiers:options:"), idArr, objc.ID(0))
		if fetchRes == 0 || objc.Send[uint](fetchRes, objc.RegisterName("count")) == 0 {
			return
		}
		asset := fetchRes.Send(objc.RegisterName("objectAtIndex:"), uint(0))
		captureUnix := assetCreationUnix(asset)
		resources := objc.ID(resCls).Send(objc.RegisterName("assetResourcesForAsset:"), asset)
		count := objc.Send[uint](resources, objc.RegisterName("count"))
		if count == 0 {
			return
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
			return
		}

		if tempDir == "" {
			tempDir = os.TempDir()
		}
		itemDir := filepath.Join(tempDir, "recent-export-"+airpipe.RandomHex(5))
		if err := os.MkdirAll(itemDir, 0o755); err != nil {
			return
		}
		cleanup := func() { _ = os.RemoveAll(itemDir) }

		mgr := objc.ID(mgrCls).Send(objc.RegisterName("defaultManager"))
		reqOpt := objc.ID(optCls).Send(objc.RegisterName("new"))
		defer reqOpt.Send(objc.RegisterName("release"))
		reqOpt.Send(objc.RegisterName("setNetworkAccessAllowed:"), true)

		writeRes := func(res objc.ID, fallbackName string) (pickedMediaFile, bool) {
			origName := assetResourceFilename(res)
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
				ModUnix: captureUnix,
				Cleanup: cleanup,
			}, true
		}

		photoItem, ok := writeRes(bestPhoto, "IMG_0001.HEIC")
		if !ok {
			cleanup()
			return
		}
		if bestVideo != 0 {
			if vidItem, ok := writeRes(bestVideo, "IMG_0001.MOV"); ok {
				photoStem := strings.TrimSuffix(photoItem.Name, filepath.Ext(photoItem.Name))
				vidExt := filepath.Ext(vidItem.Name)
				if vidExt == "" {
					vidExt = ".MOV"
				}
				vidItem.Name = photoStem + vidExt
				gid := "live:" + airpipe.RandomHex(6)
				photoItem.GroupID = gid
				photoItem.SubRole = airpipe.MediaRoleLiveStill
				vidItem.GroupID = gid
				vidItem.SubRole = airpipe.MediaRoleLiveVideo
				vidItem.Cleanup = nil
				out = []pickedMediaFile{photoItem, vidItem}
				return
			}
		}
		out = []pickedMediaFile{photoItem}
	})
	return out
}
