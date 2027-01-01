package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"work.onecat.airsend/locales"
)

// agentSkillDir is where the bundled skill is installed for agents to pick up.
func agentSkillDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".agents", "skills", "airsend"), nil
}

// installAgentKit copies the bundled CLI and skill out of the app into the
// user's agent skills directory and ~/.local/bin.
func (a *airApp) installAgentKit() {
	a.installAgentKitAndThen(nil)
}

func (a *airApp) installAgentKitAndThen(after func(skillDir string)) {
	skillDir, err := agentSkillDir()
	if err != nil {
		a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
		return
	}
	a.cx.ReadAsset("asset:airsend-skill/SKILL.md", func(skill []byte, err error) {
		if err != nil {
			a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
			return
		}
		a.cx.ReadAsset("asset:airsend-skill/scripts/airsend-ctl", func(cli []byte, err error) {
			if err != nil {
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
				return
			}
			home, err := os.UserHomeDir()
			if err != nil {
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
				return
			}
			binDir := filepath.Join(home, ".local", "bin")
			if err := writeAgentKit(skillDir, binDir, skill, cli); err != nil {
				a.toaster.Show(ui.ToastContent{Type: ui.ToastError, Title: locales.ErrFailed(a.cx)})
				return
			}
			a.haptic(core.HapticSuccess)
			a.toaster.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: locales.AgentInstalledToast(a.cx, skillDir)})
			if after != nil {
				after(skillDir)
			}
		})
	})
}

func writeAgentKit(skillDir, binDir string, skill, cli []byte) error {
	if len(skill) == 0 || len(cli) == 0 {
		return errors.New("empty agent kit asset")
	}
	scripts := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scripts, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), skill, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scripts, "airsend-ctl"), cli, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(binDir, "airsend-ctl"), cli, 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.WriteFile(filepath.Join(scripts, "airsend-ctl.py"), cli, 0o644)
		_ = os.WriteFile(filepath.Join(binDir, "airsend-ctl.py"), cli, 0o644)
		cmdLauncher := []byte("@echo off\r\npython \"%~dp0airsend-ctl.py\" %*\r\n")
		_ = os.WriteFile(filepath.Join(binDir, "airsend-ctl.cmd"), cmdLauncher, 0o755)
	}
	return nil
}

// revealAgentKit opens the installed skill folder, or installs and opens it
// automatically on platforms where assets are embedded in the binary.
func (a *airApp) revealAgentKit() {
	dir, err := agentSkillDir()
	if err == nil {
		if _, statErr := os.Stat(filepath.Join(dir, "SKILL.md")); statErr == nil {
			a.cx.OpenFile(core.SharedFile{Path: dir}, nil)
			return
		}
	}
	if bundled := bundledAgentKitDir(); bundled != "" {
		a.cx.OpenFile(core.SharedFile{Path: bundled}, nil)
		return
	}
	a.installAgentKitAndThen(func(installedDir string) {
		a.cx.OpenFile(core.SharedFile{Path: installedDir}, nil)
	})
}

// bundledAgentKitDir returns the on-disk skill folder inside desktop app packages when present.
func bundledAgentKitDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	exe, _ = filepath.EvalSymlinks(exe)
	dir := filepath.Dir(exe)
	candidates := []string{
		filepath.Join(filepath.Dir(dir), "Resources", "airsend-skill"),
		filepath.Join(dir, "resources", "airsend-skill"),
		filepath.Join(dir, "airsend-skill"),
		filepath.Join(filepath.Dir(dir), "share", "airsend", "airsend-skill"),
	}
	for _, cand := range candidates {
		if _, err := os.Stat(filepath.Join(cand, "SKILL.md")); err == nil {
			return cand
		}
	}
	return ""
}
