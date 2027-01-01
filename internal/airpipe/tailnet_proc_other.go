//go:build !windows && !ios && !android && !js

package airpipe

import "os/exec"

func hideBackgroundSubprocessWindow(_ *exec.Cmd) {}
