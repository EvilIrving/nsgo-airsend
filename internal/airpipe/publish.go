package airpipe

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// PublishDraft is a structured post handed to a peer. Media files travel first as
// StreamPublishMedia streams keyed by Ref; the draft then names them in Media.
type PublishDraft struct {
	DraftID   string   `json:"draftId,omitempty"`
	Target    string   `json:"target"`
	Mode      string   `json:"mode,omitempty"`   // auto | scheme | share | clipboard
	UserID    int      `json:"userId,omitempty"` // Android user; 999 targets a cloned app space
	Title     string   `json:"title,omitempty"`
	Body      string   `json:"body,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	URL       string   `json:"url,omitempty"`
	Media     []string `json:"media,omitempty"`
	CopyField string   `json:"copyField,omitempty"` // title | body | both (default)
}

// PublishAck reports what the receiving device did with a draft.
type PublishAck struct {
	DraftID string   `json:"draftId,omitempty"`
	Status  string   `json:"status"`
	Via     string   `json:"via,omitempty"`
	URIList []string `json:"uriList,omitempty"` // content URIs of staged media, for adb reuse
	ADBHint string   `json:"adbHint,omitempty"` // ready-to-run adb command for cloned app spaces
	Error   string   `json:"error,omitempty"`
}

const (
	PublishLaunched      = "launched"
	PublishPendingTap    = "pending_tap"
	PublishClipboardOnly = "clipboard_only"
	PublishNeedADBUser   = "need_adb_user"
	PublishMissingApp    = "missing_app"
	PublishFailed        = "failed"
)

// PublishRequest is delivered to the receiving app. Ack must be called exactly once
// (extra calls are ignored); Files are the locally stored media in draft order.
type PublishRequest struct {
	Draft PublishDraft
	Files []string
	Ack   func(PublishAck)
}

var publishTargets = map[string]bool{
	"xhs":             true,
	"douyin":          true,
	"threads":         true,
	"x":               true,
	"ig":              true,
	"jike":            true,
	"reddit":          true,
	"wechat_timeline": true,
}

// PublishPlan is the device-side action derived from a draft.
type PublishPlan struct {
	Text    string // copied to the system clipboard
	OpenURL string // empty when no web intent can prefill the post
	Via     string
}

func (d PublishDraft) Validate() error {
	if !publishTargets[d.Target] {
		return fmt.Errorf("unknown publish target %q", d.Target)
	}
	switch d.Mode {
	case "", "auto", "scheme", "share", "clipboard":
	default:
		return fmt.Errorf("unknown publish mode %q", d.Mode)
	}
	switch d.CopyField {
	case "", "both", "title", "body":
	default:
		return fmt.Errorf("unknown copy field %q", d.CopyField)
	}
	if strings.TrimSpace(d.Title+d.Body+d.URL) == "" && len(d.Tags) == 0 && len(d.Media) == 0 {
		return errors.New("empty publish draft")
	}
	for _, t := range d.Tags {
		if strings.TrimSpace(t) == "" {
			return errors.New("empty publish tag")
		}
	}
	if len(mustJSON(d)) > MaxFramePayload {
		return fmt.Errorf("publish draft exceeds %d bytes", MaxFramePayload)
	}
	return nil
}

// ComposePublishText joins title, body, tags and URL into one clipboard string,
// restricted by CopyField when set.
func ComposePublishText(d PublishDraft) string {
	var parts []string
	if d.CopyField != "body" {
		if t := strings.TrimSpace(d.Title); t != "" {
			parts = append(parts, t)
		}
	}
	if d.CopyField != "title" {
		if b := strings.TrimSpace(d.Body); b != "" {
			parts = append(parts, b)
		}
	}
	var tags []string
	for _, t := range d.Tags {
		t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t != "" {
			tags = append(tags, "#"+t)
		}
	}
	if len(tags) > 0 {
		parts = append(parts, strings.Join(tags, " "))
	}
	if u := strings.TrimSpace(d.URL); u != "" {
		parts = append(parts, u)
	}
	return strings.Join(parts, "\n\n")
}

// PlanPublish picks the best device action. Only targets with a documented web
// intent that accepts prefilled text are opened; everything else falls back to the
// clipboard, and the receiving app places media in the gallery or Finder clipboard.
func PlanPublish(d PublishDraft) PublishPlan {
	plan := PublishPlan{Text: ComposePublishText(d), Via: "clipboard"}
	if d.Target == "threads" || d.Target == "x" {
		plan.OpenURL = webIntentURL(d.Target, plan.Text)
		plan.Via = "scheme"
	}
	return plan
}

func webIntentURL(target, text string) string {
	// Threads does not decode "+" as a space, so encode spaces as %20.
	enc := strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
	switch target {
	case "threads":
		return "https://www.threads.net/intent/post?text=" + enc
	case "x":
		return "https://x.com/intent/post?text=" + enc
	}
	return ""
}

// publishPackages maps targets to their Android package names.
var publishPackages = map[string]string{
	"xhs":             "com.xingin.xhs",
	"douyin":          "com.ss.android.ugc.aweme",
	"threads":         "com.instagram.barcelona",
	"x":               "com.twitter.android",
	"ig":              "com.instagram.android",
	"jike":            "com.ruguoapp.jike",
	"reddit":          "com.reddit.frontpage",
	"wechat_timeline": "com.tencent.mm",
}

// PublishPackage returns the Android package a target maps to, or "".
func PublishPackage(target string) string { return publishPackages[target] }

// ADBLaunchHint builds the adb command that opens a target's composer in a
// specific Android user space (cloned apps live outside user 0).
func ADBLaunchHint(target string, userID int) string {
	pkg := publishPackages[target]
	if pkg == "" || userID <= 0 {
		return ""
	}
	user := "--user " + strconv.Itoa(userID)
	switch target {
	case "xhs":
		return "adb shell am start " + user + " -a android.intent.action.VIEW -d xhsdiscover://post_note " + pkg
	case "threads", "x":
		return "adb shell am start " + user + " -a android.intent.action.VIEW -d " + webIntentURL(target, "") + " " + pkg
	default:
		return "adb shell monkey " + user + " -p " + pkg + " -c android.intent.category.LAUNCHER 1"
	}
}
