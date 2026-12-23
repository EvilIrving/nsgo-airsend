package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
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
	return os.WriteFile(filepath.Join(binDir, "airsend-ctl"), cli, 0o755)
}

// revealAgentKit shows the installed skill folder, or the bundled copy inside
// the app when it has not been installed yet.
func (a *airApp) revealAgentKit() {
	dir, err := agentSkillDir()
	if err == nil {
		if _, statErr := os.Stat(filepath.Join(dir, "SKILL.md")); statErr != nil {
			dir = bundledAgentKitDir()
		}
	} else {
		dir = bundledAgentKitDir()
	}
	if dir == "" {
		return
	}
	desktop.RevealFile(a.cx, dir, nil)
}

// bundledAgentKitDir is the skill folder inside the app bundle on macOS.
func bundledAgentKitDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	exe, _ = filepath.EvalSymlinks(exe)
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		return filepath.Join(filepath.Dir(dir), "Resources", "airsend-skill")
	}
	return ""
}
