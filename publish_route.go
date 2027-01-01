package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/internal/airpipe"
	"work.onecat.airsend/locales"
)

// pendingPublish is a draft the user may still act on from the overlay or a
// notification after the initial acknowledgement was sent.
type pendingPublish struct {
	req   airpipe.PublishRequest
	files []string
	timer *time.Timer
	acked bool
}

func (a *airApp) publishByID(id string) *pendingPublish {
	a.publishMu.Lock()
	defer a.publishMu.Unlock()
	return a.pendingPublishes[id]
}

func (a *airApp) registerPending(pp *pendingPublish) {
	a.publishMu.Lock()
	a.pendingPublishes[pp.req.Draft.DraftID] = pp
	a.publishMu.Unlock()
	pp.timer = time.AfterFunc(2*time.Minute, func() {
		a.cx.Post(func() {
			a.finishPublish(pp.req.Draft.DraftID, airpipe.PublishAck{Status: airpipe.PublishClipboardOnly, Via: "clipboard"})
		})
	})
}

// ackPublish records the outcome without dropping the draft, so an overlay or
// notification can still act on it until its timeout.
func (a *airApp) ackPublish(id string, ack airpipe.PublishAck) {
	pp := a.publishByID(id)
	if pp == nil {
		return
	}
	a.publishMu.Lock()
	already := pp.acked
	pp.acked = true
	a.publishMu.Unlock()
	if !already {
		pp.req.Ack(ack)
	}
}

// finishPublish acknowledges if still unacknowledged, removes the draft and
// dismisses its overlay or notification.
func (a *airApp) finishPublish(id string, ack airpipe.PublishAck) {
	a.publishMu.Lock()
	pp := a.pendingPublishes[id]
	delete(a.pendingPublishes, id)
	already := false
	if pp != nil {
		already = pp.acked
		pp.acked = true
	}
	a.publishMu.Unlock()
	if pp == nil {
		return
	}
	pp.timer.Stop()
	a.cx.CloseNotification("publish:" + id)
	if a.publishOverlay != nil {
		a.publishOverlay.Close()
		a.publishOverlay = nil
	}
	if !already {
		pp.req.Ack(ack)
	}
}

// routePublish decides how a staged draft reaches its target app: a web intent
// where one can prefill text, the system share sheet for media on Android, or
// the clipboard alone.
func (a *airApp) routePublish(d airpipe.PublishDraft) {
	id := d.DraftID
	clipboardOnly := func() {
		a.finishPublish(id, airpipe.PublishAck{Status: airpipe.PublishClipboardOnly, Via: "clipboard"})
	}
	if d.Mode == "clipboard" {
		clipboardOnly()
		return
	}
	if d.UserID > 0 {
		a.finishPublish(id, airpipe.PublishAck{
			Status:  airpipe.PublishNeedADBUser,
			Via:     "adb_hint",
			ADBHint: airpipe.ADBLaunchHint(d.Target, d.UserID),
			URIList: a.publishContentURIs(a.publishByID(id)),
		})
		return
	}
	mode := d.Mode
	if mode == "" {
		mode = "auto"
	}
	pp := a.publishByID(id)
	hasMedia := pp != nil && len(pp.files) > 0
	if mode == "auto" || mode == "scheme" {
		// On Android, when media files accompany an X or Threads draft in "auto" mode,
		// prefer native Android share/fill with the attached media instead of opening a
		// text-only web intent URL that discards the staged images/videos.
		if !(mode == "auto" && hasMedia && a.cx.Env().OS() == core.OSAndroid && (d.Target == "threads" || d.Target == "x")) {
			if u := airpipe.PlanPublish(d).OpenURL; u != "" {
				a.cx.OpenURL(u, func(opened bool) {
					if opened {
						a.finishPublish(id, airpipe.PublishAck{Status: airpipe.PublishLaunched, Via: "scheme"})
						return
					}
					clipboardOnly()
				})
				return
			}
		}
		if mode == "scheme" {
			clipboardOnly()
			return
		}
	}
	if a.cx.Env().OS() != core.OSAndroid || pp == nil {
		clipboardOnly()
		return
	}
	if core.Untracked(a.cx, a.cx.Env().Lifecycle) == core.LifecycleActive {
		if mode == "share" {
			a.shareDraft(pp)
		} else {
			a.openDraft(pp)
		}
		return
	}
	mobile.OverlayPermission(a.cx, func(p core.OverlayPermission) {
		if p == core.OverlayGranted {
			a.showPublishOverlay(d)
			a.ackPublish(id, airpipe.PublishAck{Status: airpipe.PublishPendingTap, Via: "overlay"})
			return
		}
		a.notifyPublish(d)
		a.ackPublish(id, airpipe.PublishAck{Status: airpipe.PublishPendingTap, Via: "notification"})
	})
}

// openDraft prefers the host's accessibility fill on Android (unless mode=="share"),
// falling back to the system share sheet.
func (a *airApp) openDraft(pp *pendingPublish) {
	if pp != nil && pp.req.Draft.Mode == "share" {
		a.shareDraft(pp)
		return
	}
	if a.fillViaHost(pp) {
		return
	}
	a.shareDraft(pp)
}

// fillViaHost asks the Android host to open the target app and fill its editor
// through the accessibility service. It returns false when no host is present.
func (a *airApp) fillViaHost(pp *pendingPublish) bool {
	if a.cx.Env().OS() != core.OSAndroid || !a.cx.HasHost() {
		return false
	}
	d := pp.req.Draft
	pkg := airpipe.PublishPackage(d.Target)
	if pkg == "" {
		return false
	}
	payload := map[string]any{
		"draftId": d.DraftID,
		"target":  d.Target,
		"pkg":     pkg,
		"title":   d.Title,
		"body":    d.Body,
		"tags":    d.Tags,
		"text":    airpipe.ComposePublishText(d),
		"files":   slices.Clone(pp.files),
		"rules":   a.publishRuleFor(d.Target),
	}
	a.callHostRoot("publish.fill", payload, func(result any, err error) {
		accepted := false
		if err == nil {
			if m, ok := result.(map[string]any); ok {
				accepted, _ = m["accepted"].(bool)
			}
		}
		if !accepted {
			a.cx.Post(func() { a.shareDraft(pp) })
			return
		}
		// Leave pp.acked false until onPublishFillResult (or the timeout timer) reports
		// the actual accessibility fill outcome back to the waiting CLI / sender!
	})
	return true
}

// onPublishFillResult handles the accessibility service's report.
func (a *airApp) onPublishFillResult(data any) {
	m, ok := data.(map[string]any)
	if !ok {
		return
	}
	id, _ := m["draftId"].(string)
	status, _ := m["status"].(string)
	errStr, _ := m["error"].(string)
	ack := airpipe.PublishAck{DraftID: id, Status: airpipe.PublishLaunched, Via: "a11y"}
	if status != "filled" {
		ack.Status = airpipe.PublishPendingTap
		ack.Error = errStr
	}
	a.finishPublish(id, ack)
}

// shareDraft opens the system share sheet with the staged media and text; the
// runtime serves the files through its FileProvider.
func (a *airApp) shareDraft(pp *pendingPublish) {
	d := pp.req.Draft
	text := airpipe.ComposePublishText(d)
	files := make([]core.SharedFile, 0, len(pp.files))
	for _, p := range pp.files {
		files = append(files, core.SharedFile{Path: p, Name: filepath.Base(p), MIME: airpipe.GuessMIME(p)})
	}
	a.cx.Share(core.ShareOptions{Files: files, Text: text}, func(shown bool, err error) {
		if shown {
			a.finishPublish(d.DraftID, airpipe.PublishAck{Status: airpipe.PublishPendingTap, Via: "share_sheet"})
			return
		}
		a.finishPublish(d.DraftID, airpipe.PublishAck{Status: airpipe.PublishClipboardOnly, Via: "clipboard"})
	})
}

// publishContentURIs maps staged files to NSGo FileProvider URIs for adb reuse.
func (a *airApp) publishContentURIs(pp *pendingPublish) []string {
	if pp == nil {
		return nil
	}
	base := a.cx.DataDir()
	if base == "" {
		return nil
	}
	var out []string
	for _, p := range pp.files {
		rel, err := filepath.Rel(base, p)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		if a.cx.Env().OS() == core.OSAndroid {
			// NSGo's Android FileProvider slot 0 is rooted at context.getDataDir(),
			// one directory above context.getFilesDir() (a.cx.DataDir()).
			relSlash = "files/" + relSlash
		}
		segs := strings.Split(relSlash, "/")
		for i, seg := range segs {
			segs[i] = url.PathEscape(seg)
		}
		out = append(out, "content://work.onecat.airsend.nsgo.files/0/"+strings.Join(segs, "/")+"?type="+url.QueryEscape(airpipe.GuessMIME(p)))
	}
	return out
}

func (a *airApp) showPublishOverlay(d airpipe.PublishDraft) {
	if a.publishOverlay != nil {
		a.publishOverlay.Close()
		a.publishOverlay = nil
	}
	a.publishOverlay = mobile.OpenOverlay(a.cx, core.OverlayOptions{
		Width:  320,
		Height: 210,
		OnEnd:  func(core.OverlayEnd) { a.publishOverlay = nil },
	}, func(cx *core.Scope) core.Node {
		return a.renderPublishCard(cx, d)
	})
}

func (a *airApp) renderPublishCard(cx *core.Scope, d airpipe.PublishDraft) core.Node {
	colors := ui.ColorsOf(cx)
	m := metricsFor(cx, false)
	preview := d.Title
	if preview == "" {
		preview = d.Body
	}
	copyBtn := func(label, text string) core.Node {
		return modernBtn(cx, m, modernBtnSpec{
			Variant:  modernBtnSecondary,
			Text:     label,
			Disabled: func() bool { return text == "" },
			OnPress: func() {
				a.writeLocalClipboardText(text, nil)
				a.haptic(core.HapticSuccess)
			},
		})
	}
	return core.View{
		Style: core.Style{
			Direction:    core.Column,
			Gap:          6,
			Padding:      core.Symmetric(10, 12),
			CornerRadius: 12,
			BorderCurve:  core.BorderCurveContinuous,
		},
		StyleFunc: ui.Filled(colors.Inset),
		Children: []core.Node{
			core.Text{
				Content:   locales.PublishCardTitle(cx),
				MaxLines:  1,
				Style:     core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold},
				StyleFunc: ui.Colored(colors.Text),
			},
			core.Text{
				Content:   singleLinePreview(preview, 60),
				MaxLines:  2,
				Style:     core.Style{FontSize: 12},
				StyleFunc: ui.Colored(colors.Text),
			},
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 6},
				Children: []core.Node{
					copyBtn(locales.PublishCopyTitleBtn(cx), strings.TrimSpace(d.Title)),
					copyBtn(locales.PublishCopyBodyBtn(cx), airpipe.ComposePublishText(airpipe.PublishDraft{Target: d.Target, Body: d.Body, Tags: d.Tags, URL: d.URL})),
				},
			},
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 6},
				Children: []core.Node{
					modernBtn(cx, m, modernBtnSpec{
						Variant: modernBtnPrimary,
						Text:    locales.PublishOpenBtn(cx),
						OnPress: func() {
							if a.publishOverlay != nil {
								a.publishOverlay.Close()
								a.publishOverlay = nil
							}
							if pp := a.publishByID(d.DraftID); pp != nil {
								a.openDraft(pp)
							}
						},
					}),
					modernBtn(cx, m, modernBtnSpec{
						Variant: modernBtnSecondary,
						Text:    locales.PublishCloseBtn(cx),
						OnPress: func() {
							if a.publishOverlay != nil {
								a.publishOverlay.Close()
								a.publishOverlay = nil
							}
						},
					}),
				},
			},
		},
	}
}

func (a *airApp) notifyPublish(d airpipe.PublishDraft) {
	a.ensureNotificationPermission()
	body := singleLinePreview(d.Title+" "+d.Body, 80)
	_ = a.cx.ShowNotification(core.Notification{
		ID:    "publish:" + d.DraftID,
		Title: locales.PublishNotifTitle(a.cx),
		Body:  body,
		Actions: []core.NotificationAction{
			{ID: "copy", Title: locales.PublishCopyBodyBtn(a.cx)},
		},
	}, nil)
}

func (a *airApp) onPublishNotificationPress(id string) {
	draftID := strings.TrimPrefix(id, "publish:")
	if pp := a.publishByID(draftID); pp != nil {
		a.openDraft(pp)
	}
}

func (a *airApp) onPublishNotificationAction(resp core.NotificationResponse) {
	draftID := strings.TrimPrefix(resp.NotificationID, "publish:")
	pp := a.publishByID(draftID)
	if pp == nil || resp.ActionID != "copy" {
		return
	}
	a.writeLocalClipboardText(airpipe.ComposePublishText(pp.req.Draft), nil)
}

// publishDraftID names a draft when the sender left it empty.
func publishDraftID() string {
	return "d" + strconv.FormatInt(time.Now().UnixNano(), 36) + fmt.Sprintf("%d", os.Getpid()%1000)
}
