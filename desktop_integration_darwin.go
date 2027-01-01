//go:build darwin && !ios

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	macOSQuickActionName       = "Send with AirSend.workflow"
	macOSLegacyZHActionName    = "用快传发送.workflow"
	macOSQuickActionBundleID   = "work.onecat.airsend"
	macOSServiceMenuEntryTitle = "Send with AirSend"
)

func desktopContextMenuSupported() bool { return true }

func macOSServicesBaseDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Services"), nil
}

func macOSQuickActionDir() (string, error) {
	base, err := macOSServicesBaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, macOSQuickActionName), nil
}

func currentMacOSAppBundlePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	// Walk up `<App>.app/Contents/MacOS/<bin>`
	macosDir := filepath.Dir(exe)
	contentsDir := filepath.Dir(macosDir)
	appDir := filepath.Dir(contentsDir)
	if filepath.Base(macosDir) == "MacOS" && filepath.Base(contentsDir) == "Contents" && strings.HasSuffix(strings.ToLower(appDir), ".app") {
		return appDir
	}
	return ""
}

func desktopContextMenuInstalled() bool {
	dir, err := macOSQuickActionDir()
	if err != nil {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(dir, "Contents", "document.wflow"))
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), "com.apple.Automator.quickAction")
}

func installDesktopContextMenu() error {
	baseDir, err := macOSServicesBaseDir()
	if err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(baseDir, macOSLegacyZHActionName))
	dir := filepath.Join(baseDir, macOSQuickActionName)
	contentsDir := filepath.Join(dir, "Contents")
	if err := os.MkdirAll(contentsDir, 0o755); err != nil {
		return err
	}

	cmdStr := fmt.Sprintf(`/usr/bin/open -b %s "$@"`, macOSQuickActionBundleID)
	if appBundle := currentMacOSAppBundlePath(); appBundle != "" {
		escaped := strings.ReplaceAll(appBundle, `"`, `\"`)
		cmdStr = fmt.Sprintf(`if [ -d "%s" ]; then /usr/bin/open -a "%s" "$@"; else /usr/bin/open -b %s "$@"; fi`, escaped, escaped, macOSQuickActionBundleID)
	}
	xmlEscapedCmd := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
	).Replace(cmdStr)

	if err := os.WriteFile(filepath.Join(contentsDir, "Info.plist"), []byte(macOSQuickActionInfoPlist), 0o644); err != nil {
		return err
	}
	wflow := fmt.Sprintf(macOSQuickActionDocumentFmt, xmlEscapedCmd)
	if err := os.WriteFile(filepath.Join(contentsDir, "document.wflow"), []byte(wflow), 0o644); err != nil {
		return err
	}
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "ja", "ko", "de", "fr", "es"} {
		lprojDir := filepath.Join(contentsDir, "Resources", lang+".lproj")
		if err := os.MkdirAll(lprojDir, 0o755); err != nil {
			return err
		}
		label := contextMenuDisplayLabelForLang(lang)
		svcStrings := fmt.Sprintf("\"Send with AirSend\" = %q;\n", label)
		infoStrings := fmt.Sprintf("CFBundleName = %q;\nCFBundleDisplayName = %q;\n", label, label)
		_ = os.WriteFile(filepath.Join(lprojDir, "ServicesMenu.strings"), []byte(svcStrings), 0o644)
		_ = os.WriteFile(filepath.Join(lprojDir, "InfoPlist.strings"), []byte(infoStrings), 0o644)
	}

	// Explicitly enable the Quick Action in Finder's context menu & preview pane via pbs defaults, then refresh pbs.
	pbsKey := fmt.Sprintf("(null) - %s - runWorkflowAsService", macOSServiceMenuEntryTitle)
	_ = exec.Command("/usr/bin/defaults", "write", "pbs", "NSServicesStatus", "-dict-add", pbsKey,
		`{ "enabled_context_menu" = 1; "enabled_services_menu" = 1; "presentation_modes" = { "ContextMenu" = 1; "FinderPreview" = 1; "ServicesMenu" = 1; }; }`).Run()
	_ = exec.Command("/System/Library/CoreServices/pbs", "-update").Run()
	_ = exec.Command("/System/Library/CoreServices/pbs", "-flush").Run()
	return nil
}

func uninstallDesktopContextMenu() error {
	baseDir, err := macOSServicesBaseDir()
	if err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(baseDir, macOSLegacyZHActionName))
	if err := os.RemoveAll(filepath.Join(baseDir, macOSQuickActionName)); err != nil {
		return err
	}
	_ = exec.Command("/System/Library/CoreServices/pbs", "-update").Run()
	_ = exec.Command("/System/Library/CoreServices/pbs", "-flush").Run()
	return nil
}

const macOSQuickActionInfoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleLocalizations</key>
	<array>
		<string>en</string>
		<string>zh-Hans</string>
		<string>zh-Hant</string>
		<string>ja</string>
		<string>ko</string>
		<string>de</string>
		<string>fr</string>
		<string>es</string>
	</array>
	<key>NSServices</key>
	<array>
		<dict>
			<key>NSBackgroundColorName</key>
			<string>background</string>
			<key>NSIconName</key>
			<string>NSShareTemplate</string>
			<key>NSMenuItem</key>
			<dict>
				<key>default</key>
				<string>Send with AirSend</string>
				<key>zh-Hans</key>
				<string>用快传发送</string>
				<key>zh_CN</key>
				<string>用快传发送</string>
				<key>zh-Hant</key>
				<string>用快傳傳送</string>
				<key>zh_TW</key>
				<string>用快傳傳送</string>
				<key>zh_HK</key>
				<string>用快傳傳送</string>
				<key>ja</key>
				<string>AirSend で送信</string>
				<key>ko</key>
				<string>AirSend로 보내기</string>
				<key>de</key>
				<string>Mit AirSend senden</string>
				<key>fr</key>
				<string>Envoyer avec AirSend</string>
				<key>es</key>
				<string>Enviar con AirSend</string>
			</dict>
			<key>NSMessage</key>
			<string>runWorkflowAsService</string>
			<key>NSRequiredContext</key>
			<dict>
				<key>NSApplicationIdentifier</key>
				<string>com.apple.finder</string>
			</dict>
			<key>NSSendFileTypes</key>
			<array>
				<string>public.item</string>
				<string>public.folder</string>
			</array>
		</dict>
	</array>
</dict>
</plist>
`

const macOSQuickActionDocumentFmt = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>AMApplicationBuild</key>
	<string>523</string>
	<key>AMApplicationVersion</key>
	<string>2.10</string>
	<key>AMDocumentVersion</key>
	<string>2</string>
	<key>actions</key>
	<array>
		<dict>
			<key>action</key>
			<dict>
				<key>AMAccepts</key>
				<dict>
					<key>Container</key>
					<string>List</string>
					<key>Optional</key>
					<true/>
					<key>Types</key>
					<array>
						<string>com.apple.cocoa.path</string>
					</array>
				</dict>
				<key>AMActionVersion</key>
				<string>2.0.3</string>
				<key>AMApplication</key>
				<array>
					<string>Automator</string>
				</array>
				<key>AMParameterProperties</key>
				<dict>
					<key>COMMAND_STRING</key>
					<dict/>
					<key>CheckedForUserDefaultShell</key>
					<dict/>
					<key>inputMethod</key>
					<dict/>
					<key>shell</key>
					<dict/>
					<key>source</key>
					<dict/>
				</dict>
				<key>AMProvides</key>
				<dict>
					<key>Container</key>
					<string>List</string>
					<key>Types</key>
					<array>
						<string>com.apple.cocoa.string</string>
					</array>
				</dict>
				<key>ActionBundlePath</key>
				<string>/System/Library/Automator/Run Shell Script.action</string>
				<key>ActionName</key>
				<string>Run Shell Script</string>
				<key>ActionParameters</key>
				<dict>
					<key>COMMAND_STRING</key>
					<string>%s</string>
					<key>CheckedForUserDefaultShell</key>
					<true/>
					<key>inputMethod</key>
					<integer>1</integer>
					<key>shell</key>
					<string>/bin/zsh</string>
					<key>source</key>
					<string></string>
				</dict>
				<key>BundleIdentifier</key>
				<string>com.apple.RunShellScript</string>
				<key>CFBundleVersion</key>
				<string>2.0.3</string>
				<key>CanShowSelectedItemsWhenRun</key>
				<false/>
				<key>CanShowWhenRun</key>
				<false/>
				<key>Category</key>
				<array>
					<string>AMCategoryUtilities</string>
				</array>
				<key>Class Name</key>
				<string>RunShellScriptAction</string>
				<key>InputUUID</key>
				<string>8D2A7D43-6120-4C61-8B88-1E9A4E2F1001</string>
				<key>OutputUUID</key>
				<string>8D2A7D43-6120-4C61-8B88-1E9A4E2F1002</string>
				<key>UUID</key>
				<string>8D2A7D43-6120-4C61-8B88-1E9A4E2F1003</string>
			</dict>
		</dict>
	</array>
	<key>workflowMetaData</key>
	<dict>
		<key>applicationBundleID</key>
		<string>com.apple.finder</string>
		<key>applicationBundleIDsByPath</key>
		<dict>
			<key>/System/Library/CoreServices/Finder.app</key>
			<string>com.apple.finder</string>
		</dict>
		<key>applicationPath</key>
		<string>/System/Library/CoreServices/Finder.app</string>
		<key>applicationPaths</key>
		<array>
			<string>/System/Library/CoreServices/Finder.app</string>
		</array>
		<key>customImageFileData</key>
		<data></data>
		<key>inputTypeIdentifier</key>
		<string>com.apple.Automator.fileSystemObject</string>
		<key>outputTypeIdentifier</key>
		<string>com.apple.Automator.nothing</string>
		<key>presentationMode</key>
		<integer>15</integer>
		<key>processesInput</key>
		<integer>0</integer>
		<key>serviceApplicationBundleID</key>
		<string>com.apple.finder</string>
		<key>serviceApplicationPath</key>
		<string>/System/Library/CoreServices/Finder.app</string>
		<key>serviceInputTypeIdentifier</key>
		<string>com.apple.Automator.fileSystemObject</string>
		<key>serviceOutputTypeIdentifier</key>
		<string>com.apple.Automator.nothing</string>
		<key>serviceProcessesInput</key>
		<integer>0</integer>
		<key>systemImageName</key>
		<string>NSShareTemplate</string>
		<key>useAutomaticInputType</key>
		<false/>
		<key>workflowTypeIdentifier</key>
		<string>com.apple.Automator.quickAction</string>
	</dict>
</dict>
</plist>
`
