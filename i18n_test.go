package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"
	"go.yaml.in/yaml/v3"

	"work.onecat.airsend/locales"
)

func TestCatalogEightLanguagesComplete(t *testing.T) {
	wantLangs := []string{"en", "zh-Hans", "zh-Hant", "ja", "ko", "de", "fr", "es"}
	gotLangs := locales.Catalog.Languages()
	for _, want := range wantLangs {
		if !slices.Contains(gotLangs, want) {
			t.Fatalf("locales.Catalog.Languages() = %v, missing %q", gotLangs, want)
		}
	}

	expectedSettingsTitle := map[string]string{
		"en":      "Settings",
		"zh-Hans": "设置",
		"zh-Hant": "設定",
		"ja":      "設定",
		"ko":      "설정",
		"de":      "Einstellungen",
		"fr":      "Réglages",
		"es":      "Ajustes",
	}

	for _, lang := range wantLangs {
		msgs := locales.In(lang)
		if got := msgs.SettingsTitle(); got != expectedSettingsTitle[lang] {
			t.Errorf("locales.In(%q).SettingsTitle() = %q, want %q", lang, got, expectedSettingsTitle[lang])
		}
		samples := []string{
			msgs.AppName(),
			msgs.SearchingPeers(),
			msgs.LanguageLabel(),
			msgs.LanguageSystem(),
			msgs.SendingProgress("photo.heic", "64"),
			msgs.IncomingOfferPhotosTitle("3", "iPhone"),
			msgs.BatchFilesTitle("IMG_01.JPG", "12"),
		}
		for i, s := range samples {
			if strings.TrimSpace(s) == "" {
				t.Errorf("lang %s sample[%d] is empty", lang, i)
			}
			if strings.Contains(s, "{") || strings.Contains(s, "}") {
				t.Errorf("lang %s sample[%d] = %q has unexpanded placeholder", lang, i, s)
			}
		}
	}
}

func TestNormalizePreferredLanguageAndContextMenuLabels(t *testing.T) {
	cases := []struct {
		in       string
		wantLang string
		wantMenu string
	}{
		{"", "", "Send with AirSend"},
		{"zh-CN", "zh-Hans", "用快传发送"},
		{"zh_SG.UTF-8", "zh-Hans", "用快传发送"},
		{"zh-TW", "zh-Hant", "用快傳傳送"},
		{"zh-HK", "zh-Hant", "用快傳傳送"},
		{"zh-Hant-TW", "zh-Hant", "用快傳傳送"},
		{"en-US", "en", "Send with AirSend"},
		{"ja-JP", "ja", "AirSend で送信"},
		{"ko_KR", "ko", "AirSend로 보내기"},
		{"de-DE", "de", "Mit AirSend senden"},
		{"fr-FR", "fr", "Envoyer avec AirSend"},
		{"es-ES", "es", "Enviar con AirSend"},
		{"unknown-XX", "", "Send with AirSend"},
	}
	for _, tc := range cases {
		raw := tc.in
		if idx := strings.IndexByte(raw, '.'); idx >= 0 {
			raw = raw[:idx]
		}
		got := normalizePreferredLanguage(raw)
		if got != tc.wantLang {
			t.Errorf("normalizePreferredLanguage(%q) = %q, want %q", tc.in, got, tc.wantLang)
		}
		if menu := contextMenuDisplayLabelForLang(got); menu != tc.wantMenu {
			t.Errorf("contextMenuDisplayLabelForLang(%q) = %q, want %q", got, menu, tc.wantMenu)
		}
	}
}

func TestInAppLanguageSwitcherLiveUpdateAndSystemRestore(t *testing.T) {
	t.Setenv("AIRSEND_OFFLINE", "1")

	for _, osKind := range []core.OS{core.OSMacOS, core.OSIOS} {
		name := "macos"
		touch := ui.TouchOff
		compact := ui.CompactOff
		if osKind == core.OSIOS {
			name = "ios"
			touch = ui.TouchOn
			compact = ui.CompactOn
		}
		t.Run(name, func(t *testing.T) {
			var inst *airApp
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				ui.SetAdapt(cx, ui.Adapt{Touch: touch, Compact: compact, System: ui.SystemOff})
				inst = newAirApp(cx)
				return inst.renderSurface(cx, false)
			},
				nsgotest.Locale("en-US"),
				nsgotest.Environment(core.Environment{OS: osKind}),
				nsgotest.Size(430, 760),
			)

			app.Post(func() {
				inst.settingsOpen.Set(true)
			})
			app.WaitFor("id:settings-sheet", 2*time.Second)
			app.WaitFor("id:settings-language-row", 2*time.Second)
			app.WaitFor("id:select-app-language", 2*time.Second)

			switches := []struct {
				lang      string
				wantTitle string
			}{
				{"zh-Hans", "设置"},
				{"zh-Hant", "設定"},
				{"ja", "言語"},
				{"ko", "설정"},
				{"de", "Einstellungen"},
				{"fr", "Réglages"},
				{"es", "Ajustes"},
				{"", "Settings"},
			}
			for _, sw := range switches {
				app.Post(func() {
					inst.prefs.Update(func(p prefs) prefs {
						p.Language = sw.lang
						return p
					})
				})
				app.WaitFor("text:"+sw.wantTitle, 2*time.Second)
			}

			raw, ok := inst.cx.Storage().GetItem("prefs_v2")
			if !ok || strings.Contains(raw, `"language":`) {
				t.Fatalf("expected empty system-default language to omit language field in prefs_v2, got: %s", raw)
			}
		})
	}
}

func TestStoreListingsAndSiteDictionariesValid(t *testing.T) {
	if st, err := os.Stat("store"); err == nil && st.IsDir() {
		storeLocales := []string{"en-US", "en-GB", "es-MX", "zh-Hans", "zh-Hant", "ja", "ko", "de-DE", "fr-FR", "es-ES"}
		type storeListing struct {
			Title           string `yaml:"title"`
			Subtitle        string `yaml:"subtitle"`
			PromotionalText string `yaml:"promotional_text"`
			Keywords        string `yaml:"keywords"`
			Description     string `yaml:"description"`
			AppStore        struct {
				Screenshots map[string][]string `yaml:"screenshots"`
			} `yaml:"app_store"`
		}

		for _, loc := range storeLocales {
			p := filepath.Join("store", loc, "listing.yaml")
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			var item storeListing
			if err := yaml.Unmarshal(raw, &item); err != nil {
				t.Fatalf("parse %s: %v", p, err)
			}
			if n := utf8.RuneCountInString(strings.TrimSpace(item.Title)); n == 0 || n > 30 {
				t.Errorf("%s title rune count = %d (%q), want 1..30", p, n, item.Title)
			}
			if n := utf8.RuneCountInString(strings.TrimSpace(item.Subtitle)); n == 0 || n > 30 {
				t.Errorf("%s subtitle rune count = %d (%q), want 1..30", p, n, item.Subtitle)
			}
			if n := utf8.RuneCountInString(strings.TrimSpace(item.PromotionalText)); n == 0 || n > 170 {
				t.Errorf("%s promotional_text rune count = %d, want 1..170", p, n)
			}
			if n := utf8.RuneCountInString(strings.TrimSpace(item.Keywords)); n == 0 || n > 100 {
				t.Errorf("%s keywords rune count = %d (%q), want 1..100", p, n, item.Keywords)
			}
			if n := utf8.RuneCountInString(strings.TrimSpace(item.Description)); n < 100 || n > 4000 {
				t.Errorf("%s description rune count = %d, want 100..4000", p, n)
			}
			for _, shotGroup := range []string{"APP_IPHONE_67", "APP_IPAD_PRO_3GEN_129"} {
				shots := item.AppStore.Screenshots[shotGroup]
				if len(shots) != 5 {
					t.Errorf("%s screenshots[%s] count = %d, want 5", p, shotGroup, len(shots))
				}
				for _, rel := range shots {
					shotPath := filepath.Join("store", loc, rel)
					st, err := os.Stat(shotPath)
					if err != nil || st.Size() < 10_000 {
						t.Errorf("%s screenshot missing or too small: %s (%v)", p, shotPath, err)
					}
				}
			}
		}
	}

	siteLangs := []string{"zh-CN", "zh-TW", "en", "ja", "ko", "de", "fr", "es"}
	attrRe := regexp.MustCompile(`data-i18n="([A-Za-z0-9_]+)"`)
	for _, htmlPath := range []string{filepath.Join("site", "index.html"), filepath.Join("site", "privacy.html")} {
		raw, err := os.ReadFile(htmlPath)
		if err != nil {
			t.Fatalf("read %s: %v", htmlPath, err)
		}
		src := string(raw)
		for _, sl := range siteLangs {
			opt := `<option value="` + sl + `">`
			if !strings.Contains(src, opt) {
				t.Errorf("%s missing language option %s", htmlPath, opt)
			}
		}
		matches := attrRe.FindAllStringSubmatch(src, -1)
		if len(matches) == 0 {
			t.Fatalf("%s found zero data-i18n attributes", htmlPath)
		}
		for _, m := range matches {
			key := m[1]
			needle := key + ":"
			if count := strings.Count(src, needle); count < len(siteLangs) {
				t.Errorf("%s data-i18n key %q appears %d times in JS dict, want >= %d", htmlPath, key, count, len(siteLangs))
			}
		}
	}
}
