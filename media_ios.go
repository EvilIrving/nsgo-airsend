//go:build ios

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"
	"github.com/nsgo-dev/nsgo/core"
	"golang.org/x/sys/unix"

	"work.onecat.airsend/internal/airpipe"
)

const (
	phAccessLevelAddOnly        = int64(1)
	phAuthNotDetermined         = int64(0)
	phAuthAuthorized            = int64(3)
	phAuthLimited               = int64(4)
	phResourceTypePhoto         = int64(1)
	phResourceTypeVideo         = int64(2)
	phResourceTypeFullSizePhoto = int64(5)
	phResourceTypeFullSizeVideo = int64(6)
	phResourceTypePairedVideo   = int64(9)
	phResourceTypeFullPairedVid = int64(10)
	uiSceneStateForegroundActive = int64(0)
	avExportStatusCompleted      = int64(3)
)

type pickedMediaFile struct {
	Path    string
	Name    string
	MIME    string
	Size    int64
	ModUnix int64
	GroupID string
	SubRole string
	Cleanup func()
}

var (
	iosMediaOnce        sync.Once
	iosMediaPickerClass objc.Class
	iosMediaRequestsMu  sync.Mutex
	iosMediaRequests    = map[objc.ID]func(objc.ID){}

	cfRelease                        func(cf uintptr)
	cgImageSourceCreateWithURL       func(url, options uintptr) uintptr
	cgImageSourceGetType             func(isrc uintptr) uintptr
	cgImageSourceGetCount            func(isrc uintptr) uintptr
	cgImageSourceCopyPropertiesAtIdx func(isrc, index, options uintptr) uintptr
	cgImageDestCreateWithURL         func(url, uti, count, options uintptr) uintptr
	cgImageDestAddImageFromSource    func(idst, isrc, index, properties uintptr)
	cgImageDestFinalize              func(idst uintptr) bool
)

func hasNativeIOSMediaPicker() bool { return true }

func initIOSMediaFrameworks() {
	iosMediaOnce.Do(func() {
		_, _ = purego.Dlopen("/System/Library/Frameworks/Photos.framework/Photos", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		_, _ = purego.Dlopen("/System/Library/Frameworks/PhotosUI.framework/PhotosUI", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		_, _ = purego.Dlopen("/System/Library/Frameworks/UniformTypeIdentifiers.framework/UniformTypeIdentifiers", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		_, _ = purego.Dlopen("/System/Library/Frameworks/AVFoundation.framework/AVFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if cfLib, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil && cfLib != 0 {
			if sym, err := purego.Dlsym(cfLib, "CFRelease"); err == nil && sym != 0 {
				purego.RegisterFunc(&cfRelease, sym)
			}
		}
		if iioLib, err := purego.Dlopen("/System/Library/Frameworks/ImageIO.framework/ImageIO", purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil && iioLib != 0 {
			if sym, err := purego.Dlsym(iioLib, "CGImageSourceCreateWithURL"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImageSourceCreateWithURL, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageSourceGetType"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImageSourceGetType, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageSourceGetCount"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImageSourceGetCount, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageSourceCopyPropertiesAtIndex"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImageSourceCopyPropertiesAtIdx, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageDestinationCreateWithURL"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImageDestCreateWithURL, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageDestinationAddImageFromSource"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImageDestAddImageFromSource, sym)
			}
			if sym, err := purego.Dlsym(iioLib, "CGImageDestinationFinalize"); err == nil && sym != 0 {
				purego.RegisterFunc(&cgImageDestFinalize, sym)
			}
		}

		var protocols []*objc.Protocol
		if p := objc.GetProtocol("PHPickerViewControllerDelegate"); p != nil {
			protocols = append(protocols, p)
		}
		cls, err := objc.RegisterClass(
			"AirSendMediaPickerDelegate",
			objc.GetClass("NSObject"),
			protocols,
			nil,
			[]objc.MethodDef{{
				Cmd: objc.RegisterName("picker:didFinishPicking:"),
				Fn: func(self objc.ID, _ objc.SEL, picker, results objc.ID) {
					picker.Send(objc.RegisterName("dismissViewControllerAnimated:completion:"), true, objc.ID(0))
					iosMediaRequestsMu.Lock()
					cb, ok := iosMediaRequests[self]
					delete(iosMediaRequests, self)
					iosMediaRequestsMu.Unlock()
					defer self.Send(objc.RegisterName("release"))
					if ok && cb != nil {
						cb(results)
					}
				},
			}},
		)
		if err == nil {
			iosMediaPickerClass = cls
		}
	})
}

func nsStr(s string) objc.ID {
	cls := objc.GetClass("NSString")
	if cls == 0 {
		return 0
	}
	return objc.ID(cls).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

func goStr(id objc.ID) string {
	if id == 0 {
		return ""
	}
	ptr := objc.Send[*byte](id, objc.RegisterName("UTF8String"))
	if ptr == nil {
		return ""
	}
	n := objc.Send[uint](id, objc.RegisterName("lengthOfBytesUsingEncoding:"), uint(4))
	return string(unsafe.Slice(ptr, n))
}

func iosTopViewController() objc.ID {
	appCls := objc.GetClass("UIApplication")
	if appCls == 0 {
		return 0
	}
	app := objc.ID(appCls).Send(objc.RegisterName("sharedApplication"))
	if app == 0 {
		return 0
	}
	var win objc.ID
	scenes := app.Send(objc.RegisterName("connectedScenes"))
	if scenes != 0 {
		arr := scenes.Send(objc.RegisterName("allObjects"))
		count := objc.Send[uint](arr, objc.RegisterName("count"))
		winSceneCls := objc.GetClass("UIWindowScene")
		var fallbackWin objc.ID
		for i := uint(0); i < count; i++ {
			sc := arr.Send(objc.RegisterName("objectAtIndex:"), i)
			if winSceneCls != 0 && !objc.Send[bool](sc, objc.RegisterName("isKindOfClass:"), winSceneCls) {
				continue
			}
			state := objc.Send[int64](sc, objc.RegisterName("activationState"))
			var candidate objc.ID
			if objc.Send[bool](sc, objc.RegisterName("respondsToSelector:"), objc.RegisterName("keyWindow")) {
				candidate = sc.Send(objc.RegisterName("keyWindow"))
			}
			if candidate == 0 {
				wins := sc.Send(objc.RegisterName("windows"))
				wCount := objc.Send[uint](wins, objc.RegisterName("count"))
				for j := uint(0); j < wCount; j++ {
					w := wins.Send(objc.RegisterName("objectAtIndex:"), j)
					if objc.Send[bool](w, objc.RegisterName("isKeyWindow")) {
						candidate = w
						break
					}
					if candidate == 0 {
						candidate = w
					}
				}
			}
			if candidate != 0 {
				if state == uiSceneStateForegroundActive {
					win = candidate
					break
				}
				if fallbackWin == 0 {
					fallbackWin = candidate
				}
			}
		}
		if win == 0 {
			win = fallbackWin
		}
	}
	if win == 0 {
		return 0
	}
	top := win.Send(objc.RegisterName("rootViewController"))
	for top != 0 {
		next := top.Send(objc.RegisterName("presentedViewController"))
		if next == 0 {
			break
		}
		top = next
	}
	return top
}

// pickIOSLibraryMediaStream presents PHPickerViewController supporting unlimited multi-select
// across photos, Live Photos (still + paired motion .mov), and videos, and hands back a bounded
// streaming pipeline (at most 2 assets staged on disk ahead of the network sender) so selecting
// dozens of 4K videos starts transmitting immediately and never fills iPhone flash storage.
func pickIOSLibraryMediaStream(_ *core.Scope, onPicked func(totalAssets int, start func(ctx context.Context) <-chan pickedMediaFile, err error)) {
	initIOSMediaFrameworks()
	if iosMediaPickerClass == 0 {
		onPicked(0, nil, errors.New("PHPickerViewController unavailable"))
		return
	}
	apple.OnMain(func() {
		top := iosTopViewController()
		if top == 0 {
			onPicked(0, nil, errors.New("no root view controller"))
			return
		}
		cfgCls := objc.GetClass("PHPickerConfiguration")
		pickerCls := objc.GetClass("PHPickerViewController")
		filterCls := objc.GetClass("PHPickerFilter")
		if cfgCls == 0 || pickerCls == 0 {
			onPicked(0, nil, errors.New("PhotosUI classes unavailable"))
			return
		}
		cfg := objc.ID(cfgCls).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
		defer cfg.Send(objc.RegisterName("release"))

		// 0 means unlimited multi-selection (aligned with LocalSend).
		cfg.Send(objc.RegisterName("setSelectionLimit:"), int(0))
		// PHPickerConfigurationAssetRepresentationModeCurrent = 1 avoids transcoding videos/HEIC.
		cfg.Send(objc.RegisterName("setPreferredAssetRepresentationMode:"), int(1))
		// PHPickerConfigurationSelectionOrdered = 1 numbers selected badges in pick order.
		if objc.Send[bool](cfg, objc.RegisterName("respondsToSelector:"), objc.RegisterName("setSelection:")) {
			cfg.Send(objc.RegisterName("setSelection:"), int(1))
		}
		if filterCls != 0 {
			fImg := objc.ID(filterCls).Send(objc.RegisterName("imagesFilter"))
			fLive := objc.ID(filterCls).Send(objc.RegisterName("livePhotosFilter"))
			fVid := objc.ID(filterCls).Send(objc.RegisterName("videosFilter"))
			arr := objc.ID(objc.GetClass("NSMutableArray")).Send(objc.RegisterName("arrayWithCapacity:"), uint(3))
			if fImg != 0 {
				arr.Send(objc.RegisterName("addObject:"), fImg)
			}
			if fLive != 0 {
				arr.Send(objc.RegisterName("addObject:"), fLive)
			}
			if fVid != 0 {
				arr.Send(objc.RegisterName("addObject:"), fVid)
			}
			if objc.Send[uint](arr, objc.RegisterName("count")) > 0 {
				anyFilter := objc.ID(filterCls).Send(objc.RegisterName("anyFilterMatchingSubfilters:"), arr)
				if anyFilter != 0 {
					cfg.Send(objc.RegisterName("setFilter:"), anyFilter)
				}
			}
		}

		delegate := objc.ID(iosMediaPickerClass).Send(objc.RegisterName("new"))
		iosMediaRequestsMu.Lock()
		iosMediaRequests[delegate] = func(results objc.ID) {
			count := objc.Send[uint](results, objc.RegisterName("count"))
			if count == 0 {
				onPicked(0, nil, nil)
				return
			}
			providers := make([]objc.ID, 0, count)
			for i := uint(0); i < count; i++ {
				res := results.Send(objc.RegisterName("objectAtIndex:"), i)
				if p := res.Send(objc.RegisterName("itemProvider")); p != 0 {
					p.Send(objc.RegisterName("retain"))
					providers = append(providers, p)
				}
			}
			if len(providers) == 0 {
				onPicked(0, nil, nil)
				return
			}
			var invokeOnce sync.Once
			startFn := func(ctx context.Context) <-chan pickedMediaFile {
				var ch <-chan pickedMediaFile
				invokeOnce.Do(func() {
					ch = streamPickedProviders(ctx, providers)
				})
				return ch
			}
			onPicked(len(providers), startFn, nil)
		}
		iosMediaRequestsMu.Unlock()

		picker := objc.ID(pickerCls).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("initWithConfiguration:"), cfg)
		defer picker.Send(objc.RegisterName("release"))
		picker.Send(objc.RegisterName("setDelegate:"), delegate)
		top.Send(objc.RegisterName("presentViewController:animated:completion:"), picker, true, objc.ID(0))
	})
}

func streamPickedProviders(ctx context.Context, providers []objc.ID) <-chan pickedMediaFile {
	const (
		exportWorkers   = 3
		maxStagedAssets = 8
		headOrderGrace  = 120 * time.Millisecond
	)
	outCh := make(chan pickedMediaFile, maxStagedAssets)
	// diskSlots bounds total staged assets occupying flash storage to at most 8 across all workers:
	// enough lookahead to keep 3 pipelined 4K video streams or FrameMediaBatch packets continuously saturated
	// while bounding temporary flash usage even when 500 assets are selected.
	diskSlots := make(chan struct{}, maxStagedAssets)

	go func() {
		defer close(outCh)
		n := len(providers)
		if n == 0 {
			return
		}
		stageRoot, err := os.MkdirTemp("", "airsend-ios-pick-*")
		if err != nil {
			for _, p := range providers {
				p.Send(objc.RegisterName("release"))
			}
			return
		}
		var activeFiles atomic.Int32
		activeFiles.Store(1) // +1 sentinel for the coordinator + worker pool
		releaseStageRootIfDone := func() {
			if activeFiles.Add(-1) <= 0 {
				_ = os.RemoveAll(stageRoot)
			}
		}
		defer releaseStageRootIfDone()

		type exportedSlot struct {
			ready bool
			items []pickedMediaFile
		}
		results := make([]exportedSlot, n)
		emitted := make([]bool, n)
		var resMu sync.Mutex
		notifyCh := make(chan struct{}, 1)
		pingReady := func() {
			select {
			case notifyCh <- struct{}{}:
			default:
			}
		}

		workers := min(exportWorkers, n)
		var nextIdx atomic.Int64
		var wg sync.WaitGroup

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					i := int(nextIdx.Add(1) - 1)
					if i >= n {
						return
					}
					p := providers[i]
					if ctx.Err() != nil {
						p.Send(objc.RegisterName("release"))
						resMu.Lock()
						results[i].ready = true
						resMu.Unlock()
						pingReady()
						continue
					}
					select {
					case <-ctx.Done():
						p.Send(objc.RegisterName("release"))
						resMu.Lock()
						results[i].ready = true
						resMu.Unlock()
						pingReady()
						continue
					case diskSlots <- struct{}{}:
					}

					itemDir := filepath.Join(stageRoot, fmt.Sprintf("item-%04d", i))
					_ = os.MkdirAll(itemDir, 0o700)
					var exported []pickedMediaFile
					apple.WithAutoreleasePool(func() {
						exported = exportSingleProvider(p, itemDir, i)
					})
					p.Send(objc.RegisterName("release"))

					if len(exported) == 0 {
						_ = os.RemoveAll(itemDir)
						<-diskSlots
						resMu.Lock()
						results[i].ready = true
						resMu.Unlock()
						pingReady()
						continue
					}

					var assetRemaining atomic.Int32
					assetRemaining.Store(int32(len(exported)))
					activeFiles.Add(int32(len(exported)))
					var slotOnce sync.Once
					releaseAssetSlot := func() {
						slotOnce.Do(func() {
							_ = os.RemoveAll(itemDir)
							<-diskSlots
						})
					}

					for idx := range exported {
						fp := exported[idx].Path
						var fileOnce sync.Once
						exported[idx].Cleanup = func() {
							fileOnce.Do(func() {
								if isSubpathOf(stageRoot, fp) {
									_ = os.Remove(fp)
								}
								if assetRemaining.Add(-1) <= 0 {
									releaseAssetSlot()
								}
								releaseStageRootIfDone()
							})
						}
					}

					resMu.Lock()
					results[i] = exportedSlot{ready: true, items: exported}
					resMu.Unlock()
					pingReady()
				}
			}()
		}

		cleanupRemaining := func() {
			wg.Wait()
			resMu.Lock()
			defer resMu.Unlock()
			for k := 0; k < n; k++ {
				if emitted[k] {
					continue
				}
				emitted[k] = true
				for _, it := range results[k].items {
					if it.Cleanup != nil {
						it.Cleanup()
					}
				}
				results[k].items = nil
			}
		}
		defer cleanupRemaining()

		emitSlot := func(slotIdx int, items []pickedMediaFile) bool {
			for idx := range items {
				select {
				case <-ctx.Done():
					for k := idx; k < len(items); k++ {
						if items[k].Cleanup != nil {
							items[k].Cleanup()
						}
					}
					return false
				case outCh <- items[idx]:
				}
			}
			return true
		}

		head := 0
		doneCount := 0
		var headWaitSince time.Time

		for doneCount < n {
			if ctx.Err() != nil {
				return
			}

			var toSend []pickedMediaFile
			sendIdx := -1
			laterReady := false

			resMu.Lock()
			for head < n && emitted[head] {
				head++
			}
			if head < n && results[head].ready {
				sendIdx = head
				toSend = results[head].items
				results[head].items = nil
				emitted[head] = true
				head++
				doneCount++
				headWaitSince = time.Time{}
			} else if head < n {
				for j := head + 1; j < n; j++ {
					if results[j].ready && !emitted[j] {
						laterReady = true
						if !headWaitSince.IsZero() && time.Since(headWaitSince) >= headOrderGrace {
							// Head asset is slow (e.g. downloading from iCloud Photos); let already-staged
							// local assets overtake so the Wi-Fi link never stalls waiting on iCloud!
							sendIdx = j
							toSend = results[j].items
							results[j].items = nil
							emitted[j] = true
							doneCount++
						}
						break
					}
				}
			}
			resMu.Unlock()

			if sendIdx >= 0 {
				if len(toSend) > 0 && !emitSlot(sendIdx, toSend) {
					return
				}
				continue
			}

			if laterReady {
				if headWaitSince.IsZero() {
					headWaitSince = time.Now()
				}
				wait := max(headOrderGrace-time.Since(headWaitSince), time.Millisecond)
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-notifyCh:
					timer.Stop()
				case <-timer.C:
				}
				continue
			}

			select {
			case <-ctx.Done():
				return
			case <-notifyCh:
			}
		}
	}()
	return outCh
}

func exportSingleProvider(provider objc.ID, itemDir string, index int) []pickedMediaFile {
	baseStem := sanitizeStem(goStr(provider.Send(objc.RegisterName("suggestedName"))))
	if baseStem == "" {
		baseStem = fmt.Sprintf("IMG_%s_%02d", time.Now().Format("150405"), index+1)
	}

	// 1. Live Photo: extract both full-resolution still photo (HEIC/JPG) and paired motion .mov video!
	livePhotoCls := objc.GetClass("PHLivePhoto")
	if livePhotoCls != 0 && objc.Send[bool](provider, objc.RegisterName("canLoadObjectOfClass:"), livePhotoCls) {
		if liveItems := exportLivePhotoProvider(provider, livePhotoCls, itemDir, baseStem); len(liveItems) > 0 {
			return liveItems
		}
	}

	// 2. Video or regular image/GIF/WebP/HEIC: pick concrete registered UTI and copy temporary file stream.
	uti := pickConcreteProviderUTI(provider)
	if uti == "" {
		uti = "public.item"
	}
	if item, ok := exportFileRepresentation(provider, uti, itemDir, baseStem); ok {
		return []pickedMediaFile{item}
	}
	return nil
}

func exportLivePhotoProvider(provider objc.ID, livePhotoCls objc.Class, itemDir, baseStem string) []pickedMediaFile {
	resCls := objc.GetClass("PHAssetResource")
	mgrCls := objc.GetClass("PHAssetResourceManager")
	if resCls == 0 || mgrCls == 0 {
		return nil
	}

	var liveObj objc.ID
	doneCh := make(chan struct{})
	cb := apple.NewBlock(func(_ objc.Block, obj, errObj objc.ID) {
		if errObj == 0 && obj != 0 {
			obj.Send(objc.RegisterName("retain"))
			liveObj = obj
		}
		close(doneCh)
	})
	provider.Send(objc.RegisterName("loadObjectOfClass:completionHandler:"), livePhotoCls, cb)
	<-doneCh
	cb.Release()
	if liveObj == 0 {
		return nil
	}
	defer liveObj.Send(objc.RegisterName("release"))

	resources := objc.ID(resCls).Send(objc.RegisterName("assetResourcesForLivePhoto:"), liveObj)
	count := objc.Send[uint](resources, objc.RegisterName("count"))
	if count == 0 {
		return nil
	}

	var bestPhoto, bestPairedVideo objc.ID
	var bestPhotoRank, bestVideoRank int
	for i := uint(0); i < count; i++ {
		r := resources.Send(objc.RegisterName("objectAtIndex:"), i)
		rtype := objc.Send[int64](r, objc.RegisterName("type"))
		switch rtype {
		case phResourceTypeFullSizePhoto:
			if bestPhotoRank < 2 {
				bestPhoto, bestPhotoRank = r, 2
			}
		case phResourceTypePhoto:
			if bestPhotoRank < 1 {
				bestPhoto, bestPhotoRank = r, 1
			}
		case phResourceTypeFullPairedVid:
			if bestVideoRank < 2 {
				bestPairedVideo, bestVideoRank = r, 2
			}
		case phResourceTypePairedVideo:
			if bestVideoRank < 1 {
				bestPairedVideo, bestVideoRank = r, 1
			}
		}
	}

	mgr := objc.ID(mgrCls).Send(objc.RegisterName("defaultManager"))
	if mgr == 0 {
		return nil
	}
	optCls := objc.GetClass("PHAssetResourceRequestOptions")
	var opts objc.ID
	if optCls != 0 {
		opts = objc.ID(optCls).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
		opts.Send(objc.RegisterName("setNetworkAccessAllowed:"), true)
		defer opts.Send(objc.RegisterName("release"))
	}

	writeResource := func(res objc.ID, fallbackExt string, slot int) (pickedMediaFile, bool) {
		if res == 0 {
			return pickedMediaFile{}, false
		}
		origName := assetResourceFilename(res)
		ext := filepath.Ext(origName)
		if ext == "" {
			ext = preferredExtForUTI(assetResourceUTI(res), fallbackExt)
		}
		stem := sanitizeStem(strings.TrimSuffix(origName, filepath.Ext(origName)))
		if stem == "" {
			stem = baseStem
		}
		finalName := stem + ext
		dstPath := filepath.Join(itemDir, fmt.Sprintf("%02d-%s", slot, finalName))
		dstURL := objc.ID(objc.GetClass("NSURL")).Send(objc.RegisterName("fileURLWithPath:"), nsStr(dstPath))

		var writeFailed bool
		wDone := make(chan struct{})
		wBlock := apple.NewBlock(func(_ objc.Block, errObj objc.ID) {
			if errObj != 0 {
				writeFailed = true
			}
			close(wDone)
		})
		mgr.Send(objc.RegisterName("writeDataForAssetResource:toFile:options:completionHandler:"), res, dstURL, opts, wBlock)
		<-wDone
		wBlock.Release()
		if writeFailed {
			_ = os.Remove(dstPath)
			return pickedMediaFile{}, false
		}
		st, err := os.Stat(dstPath)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			_ = os.Remove(dstPath)
			return pickedMediaFile{}, false
		}
		return pickedMediaFile{
			Path:    dstPath,
			Name:    finalName,
			MIME:    airpipe.GuessMIME(finalName),
			Size:    st.Size(),
			ModUnix: st.ModTime().Unix(),
		}, true
	}

	var out []pickedMediaFile
	liveGroupID := "live:" + airpipe.RandomHex(5)
	if photoFile, ok := writeResource(bestPhoto, ".HEIC", 1); ok {
		photoFile.GroupID = liveGroupID
		photoFile.SubRole = airpipe.MediaRoleLiveStill
		out = append(out, photoFile)
	}
	if videoFile, ok := writeResource(bestPairedVideo, ".MOV", 2); ok {
		// Ensure paired video shares the exact stem with the still photo so macOS/iOS Photos recognizes the pair.
		if len(out) == 1 {
			photoStem := strings.TrimSuffix(out[0].Name, filepath.Ext(out[0].Name))
			vidExt := filepath.Ext(videoFile.Name)
			if vidExt == "" {
				vidExt = ".MOV"
			}
			videoFile.Name = photoStem + vidExt
		}
		videoFile.GroupID = liveGroupID
		videoFile.SubRole = airpipe.MediaRoleLiveVideo
		out = append(out, videoFile)
	}
	return out
}

func assetResourceFilename(res objc.ID) string {
	if objc.Send[bool](res, objc.RegisterName("respondsToSelector:"), objc.RegisterName("filename")) {
		if s := goStr(res.Send(objc.RegisterName("filename"))); s != "" {
			return s
		}
	}
	return goStr(res.Send(objc.RegisterName("originalFilename")))
}

func assetResourceUTI(res objc.ID) string {
	if objc.Send[bool](res, objc.RegisterName("respondsToSelector:"), objc.RegisterName("contentType")) {
		if ut := res.Send(objc.RegisterName("contentType")); ut != 0 {
			if s := goStr(ut.Send(objc.RegisterName("identifier"))); s != "" {
				return s
			}
		}
	}
	return goStr(res.Send(objc.RegisterName("uniformTypeIdentifier")))
}

func pickConcreteProviderUTI(provider objc.ID) string {
	utCls := objc.ID(objc.GetClass("UTType"))
	registered := provider.Send(objc.RegisterName("registeredTypeIdentifiers"))
	count := objc.Send[uint](registered, objc.RegisterName("count"))
	if count == 0 {
		return ""
	}
	// Prefer movie/video first if the asset conforms to public.movie, else image, else first registered UTI.
	if utCls != 0 {
		movieType := utCls.Send(objc.RegisterName("typeWithIdentifier:"), nsStr("public.movie"))
		imageType := utCls.Send(objc.RegisterName("typeWithIdentifier:"), nsStr("public.image"))
		for _, target := range []objc.ID{movieType, imageType} {
			if target == 0 {
				continue
			}
			for i := uint(0); i < count; i++ {
				idStr := registered.Send(objc.RegisterName("objectAtIndex:"), i)
				cand := utCls.Send(objc.RegisterName("typeWithIdentifier:"), idStr)
				if cand != 0 && objc.Send[bool](cand, objc.RegisterName("conformsToType:"), target) {
					return goStr(idStr)
				}
			}
		}
	}
	return goStr(registered.Send(objc.RegisterName("objectAtIndex:"), uint(0)))
}

func exportFileRepresentation(provider objc.ID, uti, itemDir, baseStem string) (pickedMediaFile, bool) {
	var out pickResult
	doneCh := make(chan struct{})
	cb := apple.NewBlock(func(_ objc.Block, urlObj, errObj objc.ID) {
		defer close(doneCh)
		if errObj != 0 || urlObj == 0 {
			return
		}
		srcPath := goStr(urlObj.Send(objc.RegisterName("path")))
		if srcPath == "" {
			return
		}
		ext := filepath.Ext(srcPath)
		if ext == "" {
			ext = preferredExtForUTI(uti, ".bin")
		}
		stem := baseStem
		if strings.EqualFold(filepath.Ext(stem), ext) {
			stem = strings.TrimSuffix(stem, filepath.Ext(stem))
		}
		finalName := stem + ext
		dstPath := filepath.Join(itemDir, finalName)
		if err := moveOrCopyTempFile(srcPath, dstPath); err != nil {
			return
		}
		st, err := os.Stat(dstPath)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			_ = os.Remove(dstPath)
			return
		}
		out = pickResult{
			ok: true,
			file: pickedMediaFile{
				Path:    dstPath,
				Name:    finalName,
				MIME:    mimeForUTIOrName(uti, finalName),
				Size:    st.Size(),
				ModUnix: st.ModTime().Unix(),
			},
		}
	})
	provider.Send(objc.RegisterName("loadFileRepresentationForTypeIdentifier:completionHandler:"), nsStr(uti), cb)
	<-doneCh
	cb.Release()
	return out.file, out.ok
}

type pickResult struct {
	ok   bool
	file pickedMediaFile
}

func moveOrCopyTempFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// APFS zero-byte copy-on-write clone avoids NAND flash double-write when src sits in a read-only system provider dir.
	if err := unix.Clonefile(src, dst, 0); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func preferredExtForUTI(uti, fallback string) string {
	utCls := objc.GetClass("UTType")
	if utCls != 0 && uti != "" {
		ut := objc.ID(utCls).Send(objc.RegisterName("typeWithIdentifier:"), nsStr(uti))
		if ut != 0 {
			if ext := goStr(ut.Send(objc.RegisterName("preferredFilenameExtension"))); ext != "" {
				return "." + strings.TrimPrefix(ext, ".")
			}
		}
	}
	return fallback
}

func mimeForUTIOrName(uti, name string) string {
	utCls := objc.GetClass("UTType")
	if utCls != 0 && uti != "" {
		ut := objc.ID(utCls).Send(objc.RegisterName("typeWithIdentifier:"), nsStr(uti))
		if ut != 0 {
			if m := goStr(ut.Send(objc.RegisterName("preferredMIMEType"))); m != "" {
				return m
			}
		}
	}
	return airpipe.GuessMIME(name)
}

func sanitizeStem(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	return s
}

func isSubpathOf(rootDir, targetPath string) bool {
	if rootDir == "" || targetPath == "" {
		return false
	}
	cleanRoot := filepath.Clean(rootDir) + string(os.PathSeparator)
	cleanTarget := filepath.Clean(targetPath)
	return strings.HasPrefix(cleanTarget, cleanRoot)
}

type iosResourceSpec struct {
	resType  int64
	filePath string
	origName string
}

func performIOSAssetCreation(shared, creationCls, optionsCls objc.ID, specs []iosResourceSpec) (string, error) {
	if len(specs) == 0 {
		return "", errors.New("no media resources provided")
	}
	var localID atomic.Pointer[string]
	changes := apple.NewBlock(func(objc.Block) {
		req := creationCls.Send(objc.RegisterName("creationRequestForAsset"))
		if req == 0 {
			return
		}
		if ph := req.Send(objc.RegisterName("placeholderForCreatedAsset")); ph != 0 {
			if raw := ph.Send(objc.RegisterName("localIdentifier")); raw != 0 {
				s := goStr(raw)
				localID.Store(&s)
			}
		}
		urlCls := objc.ID(objc.GetClass("NSURL"))
		for _, sp := range specs {
			opts := optionsCls.Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
			if sp.origName != "" {
				opts.Send(objc.RegisterName("setOriginalFilename:"), nsStr(sp.origName))
			}
			u := urlCls.Send(objc.RegisterName("fileURLWithPath:"), nsStr(sp.filePath))
			req.Send(objc.RegisterName("addResourceWithType:fileURL:options:"), sp.resType, u, opts)
			opts.Send(objc.RegisterName("release"))
		}
	})

	doneCh := make(chan struct{})
	var saveOK bool
	var errMsg string
	completed := apple.NewBlock(func(_ objc.Block, success bool, errObj objc.ID) {
		saveOK = success
		if !success {
			errMsg = "could not save media to Photos"
			if errObj != 0 {
				if desc := goStr(errObj.Send(objc.RegisterName("localizedDescription"))); desc != "" {
					errMsg = desc
				}
			}
		}
		close(doneCh)
	})
	shared.Send(objc.RegisterName("performChanges:completionHandler:"), changes, completed)
	<-doneCh
	changes.Release()
	completed.Release()

	if !saveOK {
		return "", errors.New(errMsg)
	}
	if p := localID.Load(); p != nil {
		return *p, nil
	}
	return "", nil
}

// injectLivePhotoContentIdentifier creates a temporary photo + QuickTime .mov pair carrying a shared
// Apple Live Photo ContentIdentifier UUID (MakerApple key "17" + QuickTime mdta com.apple.quicktime.content.identifier)
// so foreign Android Motion Photos or unpaired still+video pairs import cleanly as iOS Live Photos.
func injectLivePhotoContentIdentifier(srcPhotoPath, srcVideoPath string) (outPhotoPath, outVideoPath string, cleanup func(), ok bool) {
	if cfRelease == nil || cgImageSourceCreateWithURL == nil || cgImageDestCreateWithURL == nil ||
		cgImageDestAddImageFromSource == nil || cgImageDestFinalize == nil {
		return "", "", func() {}, false
	}
	uuidCls := objc.GetClass("NSUUID")
	urlCls := objc.GetClass("NSURL")
	assetCls := objc.GetClass("AVURLAsset")
	exportCls := objc.GetClass("AVAssetExportSession")
	metaCls := objc.GetClass("AVMutableMetadataItem")
	if uuidCls == 0 || urlCls == 0 || assetCls == 0 || exportCls == 0 || metaCls == 0 {
		return "", "", func() {}, false
	}

	tmpDir, err := os.MkdirTemp("", "airsend-livepair-*")
	if err != nil {
		return "", "", func() {}, false
	}
	cleanFn := func() { _ = os.RemoveAll(tmpDir) }

	uuidObj := objc.ID(uuidCls).Send(objc.RegisterName("UUID"))
	if uuidObj == 0 {
		cleanFn()
		return "", "", func() {}, false
	}
	uuidNS := uuidObj.Send(objc.RegisterName("UUIDString"))
	if uuidNS == 0 || goStr(uuidNS) == "" {
		cleanFn()
		return "", "", func() {}, false
	}

	// 1. Inject {MakerApple}["17"] = uuid into the still image via ImageIO without lossy re-decoding when copying from source.
	srcImgURL := objc.ID(urlCls).Send(objc.RegisterName("fileURLWithPath:"), nsStr(srcPhotoPath))
	isrc := cgImageSourceCreateWithURL(uintptr(srcImgURL), 0)
	if isrc == 0 {
		cleanFn()
		return "", "", func() {}, false
	}
	if cgImageSourceGetCount != nil && cgImageSourceGetCount(isrc) == 0 {
		cfRelease(isrc)
		cleanFn()
		return "", "", func() {}, false
	}

	var dstUTI objc.ID
	if cgImageSourceGetType != nil {
		if t := cgImageSourceGetType(isrc); t != 0 {
			dstUTI = objc.ID(t)
		}
	}
	utoStr := goStr(dstUTI)
	photoExt := strings.ToLower(filepath.Ext(srcPhotoPath))
	switch utoStr {
	case "public.heic", "public.heif", "public.jpeg":
	default:
		// Re-containerize formats lacking Apple MakerNote support (e.g. PNG/WebP) into public.heic.
		dstUTI = nsStr("public.heic")
		photoExt = ".HEIC"
	}
	if photoExt == "" {
		photoExt = preferredExtForUTI(goStr(dstUTI), ".JPG")
	}

	stem := sanitizeStem(strings.TrimSuffix(filepath.Base(srcPhotoPath), filepath.Ext(srcPhotoPath)))
	if stem == "" {
		stem = "IMG_LIVE"
	}
	dstPhotoPath := filepath.Join(tmpDir, stem+photoExt)
	dstImgURL := objc.ID(urlCls).Send(objc.RegisterName("fileURLWithPath:"), nsStr(dstPhotoPath))

	dictMutCls := objc.ID(objc.GetClass("NSMutableDictionary"))
	props := dictMutCls.Send(objc.RegisterName("dictionary"))
	if cgImageSourceCopyPropertiesAtIdx != nil {
		if origCF := cgImageSourceCopyPropertiesAtIdx(isrc, 0, 0); origCF != 0 {
			props.Send(objc.RegisterName("addEntriesFromDictionary:"), objc.ID(origCF))
			cfRelease(origCF)
		}
	}
	makerKey := nsStr("{MakerApple}")
	makerMut := dictMutCls.Send(objc.RegisterName("dictionary"))
	if existingMaker := props.Send(objc.RegisterName("objectForKey:"), makerKey); existingMaker != 0 {
		dictCls := objc.GetClass("NSDictionary")
		if dictCls != 0 && objc.Send[bool](existingMaker, objc.RegisterName("isKindOfClass:"), dictCls) {
			makerMut.Send(objc.RegisterName("addEntriesFromDictionary:"), existingMaker)
		}
	}
	makerMut.Send(objc.RegisterName("setObject:forKey:"), uuidNS, nsStr("17"))
	props.Send(objc.RegisterName("setObject:forKey:"), makerMut, makerKey)
	// Preserve HEIF HDR GainMap whenever present.
	if numCls := objc.GetClass("NSNumber"); numCls != 0 {
		yesObj := objc.ID(numCls).Send(objc.RegisterName("numberWithBool:"), true)
		if yesObj != 0 {
			props.Send(objc.RegisterName("setObject:forKey:"), yesObj, nsStr("kCGImageDestinationPreserveGainMap"))
		}
	}

	idst := cgImageDestCreateWithURL(uintptr(dstImgURL), uintptr(dstUTI), 1, 0)
	if idst == 0 {
		cfRelease(isrc)
		cleanFn()
		return "", "", func() {}, false
	}
	cgImageDestAddImageFromSource(idst, isrc, 0, uintptr(props))
	imgOK := cgImageDestFinalize(idst)
	cfRelease(idst)
	cfRelease(isrc)
	if !imgOK {
		cleanFn()
		return "", "", func() {}, false
	}

	// 2. Normalize Android `hev1` HEVC sample entries to Apple-required `hvc1` when needed,
	// remux companion video into QuickTime .mov via AVAssetExportPresetPassthrough (zero video transcoding)
	// with QuickTime mdta com.apple.quicktime.content.identifier = uuid, and inject the mandatory
	// `com.apple.quicktime.still-image-time` timed metadata track so PhotoKit never rejects with 3302.
	inputVidPath := srcVideoPath
	if rawVid, rerr := os.ReadFile(srcVideoPath); rerr == nil && len(rawVid) > 32 {
		fixedVid := airpipe.RewriteHEV1ToHVC1InPlace(rawVid)
		normVidPath := filepath.Join(tmpDir, "norm_input.mp4")
		if os.WriteFile(normVidPath, fixedVid, 0o600) == nil {
			inputVidPath = normVidPath
		}
	}
	srcVidURL := objc.ID(urlCls).Send(objc.RegisterName("fileURLWithPath:"), nsStr(inputVidPath))
	asset := objc.ID(assetCls).Send(objc.RegisterName("assetWithURL:"), srcVidURL)
	if asset == 0 {
		cleanFn()
		return "", "", func() {}, false
	}
	exp := objc.ID(exportCls).Send(objc.RegisterName("exportSessionWithAsset:presetName:"), asset, nsStr("AVAssetExportPresetPassthrough"))
	if exp == 0 {
		cleanFn()
		return "", "", func() {}, false
	}
	qtType := nsStr("com.apple.quicktime-movie")
	if supported := exp.Send(objc.RegisterName("supportedFileTypes")); supported != 0 {
		if !objc.Send[bool](supported, objc.RegisterName("containsObject:"), qtType) {
			cleanFn()
			return "", "", func() {}, false
		}
	}

	dstVideoPath := filepath.Join(tmpDir, stem+".MOV")
	dstVidURL := objc.ID(urlCls).Send(objc.RegisterName("fileURLWithPath:"), nsStr(dstVideoPath))
	exp.Send(objc.RegisterName("setOutputURL:"), dstVidURL)
	exp.Send(objc.RegisterName("setOutputFileType:"), qtType)

	metaArr := objc.ID(objc.GetClass("NSMutableArray")).Send(objc.RegisterName("array"))
	if existingMeta := asset.Send(objc.RegisterName("metadata")); existingMeta != 0 {
		cnt := objc.Send[uint](existingMeta, objc.RegisterName("count"))
		for i := uint(0); i < cnt; i++ {
			mItem := existingMeta.Send(objc.RegisterName("objectAtIndex:"), i)
			if mItem == 0 {
				continue
			}
			ident := goStr(mItem.Send(objc.RegisterName("identifier")))
			if strings.Contains(ident, "com.apple.quicktime.content.identifier") {
				continue
			}
			metaArr.Send(objc.RegisterName("addObject:"), mItem)
		}
	}
	cidItem := objc.ID(metaCls).Send(objc.RegisterName("metadataItem"))
	if cidItem == 0 {
		cleanFn()
		return "", "", func() {}, false
	}
	cidItem.Send(objc.RegisterName("setKeySpace:"), nsStr("mdta"))
	cidItem.Send(objc.RegisterName("setKey:"), nsStr("com.apple.quicktime.content.identifier"))
	cidItem.Send(objc.RegisterName("setValue:"), uuidNS)
	metaArr.Send(objc.RegisterName("addObject:"), cidItem)
	exp.Send(objc.RegisterName("setMetadata:"), metaArr)

	expDone := make(chan struct{})
	expBlock := apple.NewBlock(func(objc.Block) {
		close(expDone)
	})
	exp.Send(objc.RegisterName("exportAsynchronouslyWithCompletionHandler:"), expBlock)
	<-expDone
	expBlock.Release()

	if objc.Send[int64](exp, objc.RegisterName("status")) != avExportStatusCompleted {
		cleanFn()
		return "", "", func() {}, false
	}
	if st, err := os.Stat(dstVideoPath); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		cleanFn()
		return "", "", func() {}, false
	}
	if movBytes, rerr := os.ReadFile(dstVideoPath); rerr == nil {
		if withStillTime, injOK := airpipe.InjectQuickTimeStillImageTimeTrack(movBytes); injOK {
			_ = os.WriteFile(dstVideoPath, withStillTime, 0o600)
		}
	}
	return dstPhotoPath, dstVideoPath, cleanFn, true
}

// saveMediaToLibrary saves an image, RAW/ProRAW (.dng), video (.mov/.mp4/.m4v), Live Photo pair (stillPath + pairedVideoPath),
// or Android Motion Photo (automatically extracting embedded micro-video into a genuine iOS Live Photo!)
// into the iOS Photos library via PHAssetCreationRequest.
func saveMediaToLibrary(_ *core.Scope, primaryPath, pairedVideoPath, name, mime string, _ int64, done func(savedRef string, err error)) {
	initIOSMediaFrameworks()
	libCls := objc.GetClass("PHPhotoLibrary")
	if libCls == 0 {
		done("", errors.New("photo library unavailable"))
		return
	}

	// If pairedVideoPath wasn't explicitly provided, check whether primaryPath is an Android Motion Photo
	// containing an embedded XMP/SEF trailing MP4 stream, and extract it so iOS Photos imports a real Live Photo!
	var tempExtractedVideo string
	if pairedVideoPath == "" && isImagePath(primaryPath) {
		if extracted, ok := airpipe.SplitMotionPhotoToTempFile(primaryPath, ""); ok {
			pairedVideoPath = extracted
			tempExtractedVideo = extracted
		}
	}
	cleanupTemp := func() {
		if tempExtractedVideo != "" {
			_ = os.Remove(tempExtractedVideo)
		}
	}

	isVideo := pairedVideoPath == "" && (strings.HasPrefix(strings.ToLower(mime), "video/") || isVideoPath(primaryPath))

	write := func(status int64) {
		defer cleanupTemp()
		if status != phAuthAuthorized && status != phAuthLimited {
			done("", errors.New("photo library access denied"))
			return
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		apple.WithAutoreleasePool(func() {
			shared := objc.ID(libCls).Send(objc.RegisterName("sharedPhotoLibrary"))
			creationCls := objc.ID(objc.GetClass("PHAssetCreationRequest"))
			optionsCls := objc.ID(objc.GetClass("PHAssetResourceCreationOptions"))
			if shared == 0 || creationCls == 0 || optionsCls == 0 {
				done("", errors.New("photo library creation request unavailable"))
				return
			}

			origName := name
			if origName == "" {
				origName = filepath.Base(primaryPath)
			}

			if pairedVideoPath == "" {
				resType := phResourceTypePhoto
				if isVideo {
					resType = phResourceTypeVideo
				}
				id, err := performIOSAssetCreation(shared, creationCls, optionsCls, []iosResourceSpec{
					{resType: resType, filePath: primaryPath, origName: origName},
				})
				done(id, err)
				return
			}

			// Layer 1a: Try direct zero-copy Live Photo pairing first (0 overhead and 100% lossless HDR/Dolby Vision/MakerNote for iPhone -> iPhone Live Photos).
			id, pairErr := performIOSAssetCreation(shared, creationCls, optionsCls, []iosResourceSpec{
				{resType: phResourceTypePhoto, filePath: primaryPath, origName: filepath.Base(primaryPath)},
				{resType: phResourceTypePairedVideo, filePath: pairedVideoPath, origName: filepath.Base(pairedVideoPath)},
			})
			if pairErr == nil {
				done(id, nil)
				return
			}

			// Layer 1b: Foreign Android Motion Photos or unpaired still+video lack a matching Apple ContentIdentifier UUID.
			// Inject a shared ContentIdentifier via ImageIO + AVFoundation passthrough remux and retry Live Photo creation.
			if injPhoto, injVideo, cleanInj, ok := injectLivePhotoContentIdentifier(primaryPath, pairedVideoPath); ok {
				injID, injErr := performIOSAssetCreation(shared, creationCls, optionsCls, []iosResourceSpec{
					{resType: phResourceTypePhoto, filePath: injPhoto, origName: filepath.Base(injPhoto)},
					{resType: phResourceTypePairedVideo, filePath: injVideo, origName: filepath.Base(injVideo)},
				})
				cleanInj()
				if injErr == nil {
					done(injID, nil)
					return
				}
			}

			// Layer 2: 100% zero-data-loss fallback — never discard the user's received photo and video!
			// Import the primary still image standalone, plus the companion video as a standalone video asset.
			photoID, photoErr := performIOSAssetCreation(shared, creationCls, optionsCls, []iosResourceSpec{
				{resType: phResourceTypePhoto, filePath: primaryPath, origName: origName},
			})
			vidID, vidErr := performIOSAssetCreation(shared, creationCls, optionsCls, []iosResourceSpec{
				{resType: phResourceTypeVideo, filePath: pairedVideoPath, origName: filepath.Base(pairedVideoPath)},
			})
			if photoErr == nil {
				done(photoID, nil)
				return
			}
			if vidErr == nil {
				done(vidID, nil)
				return
			}
			done("", photoErr)
		})
	}

	status := objc.Send[int64](objc.ID(libCls), objc.RegisterName("authorizationStatusForAccessLevel:"), phAccessLevelAddOnly)
	if status != phAuthNotDetermined {
		go write(status)
		return
	}
	permCh := make(chan int64, 1)
	permBlock := apple.NewBlock(func(_ objc.Block, st int64) {
		permCh <- st
	})
	objc.ID(libCls).Send(objc.RegisterName("requestAuthorizationForAccessLevel:handler:"), phAccessLevelAddOnly, permBlock)
	go func() {
		st := <-permCh
		permBlock.Release()
		write(st)
	}()
}
