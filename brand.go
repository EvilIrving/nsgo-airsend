package main

import (
	_ "embed"

	"github.com/nsgo-dev/nsgo/core"
)

var (
	//go:embed brand/logo.png
	brandLogoPNG []byte

	//go:embed brand/tray_lightbar.png
	trayLightBarPNG []byte

	//go:embed brand/tray_darkbar.png
	trayDarkBarPNG []byte
)

func brandTheme() *core.Theme {
	t := core.DefaultTheme()
	t.Radius = 12
	light, dark := &t.Light, &t.Dark

	paper := core.RGB(0xfaf8f6)
	surfaceLight := core.RGB(0xffffff)
	ink := core.RGB(0x181615)

	light.Background = paper
	light.Surface = surfaceLight
	light.SurfaceHover = ink.Faded(0.045)
	light.SurfacePressed = ink.Faded(0.085)
	light.Border = ink.Faded(0.11)
	light.Text = ink
	light.TextMuted = ink.Faded(0.60)
	light.Accent = core.RGB(0xf04414)
	light.AccentHover = core.RGB(0xdc3b0e)
	light.AccentPressed = core.RGB(0xc4320a)
	light.AccentText = core.RGB(0xffffff)
	light.Selection = core.RGBA(0xf04414, 0.18)
	light.Focus = core.RGBA(0xf04414, 0.48)
	light.Scrollbar = ink.Faded(0.26)
	light.SetColor("line", ink.Faded(0.08))
	light.SetColor("faint", ink.Faded(0.38))
	light.SetColor("track", ink.Faded(0.18))
	light.SetColor("inset", ink.Faded(0.045).Over(paper))
	light.SetColor("raised", surfaceLight)
	light.SetColor("field", surfaceLight)
	light.SetColor("fieldBorder", ink.Faded(0.14))
	light.SetColor("accentFill", light.Accent)
	light.SetColor("knob", surfaceLight)

	darkBg := core.RGB(0x11100f)
	darkSurf := core.RGB(0x1b1918)
	warmWhite := core.RGB(0xf5f2ef)

	dark.Background = darkBg
	dark.Surface = darkSurf
	dark.SurfaceHover = warmWhite.Faded(0.06)
	dark.SurfacePressed = warmWhite.Faded(0.10)
	dark.Border = warmWhite.Faded(0.12)
	dark.Text = warmWhite
	dark.TextMuted = warmWhite.Faded(0.58)
	dark.Accent = core.RGB(0xff5a26)
	dark.AccentHover = core.RGB(0xff6f42)
	dark.AccentPressed = core.RGB(0xe64a19)
	dark.AccentText = core.RGB(0xffffff)
	dark.Selection = core.RGBA(0xff5a26, 0.24)
	dark.Focus = core.RGBA(0xff5a26, 0.68)
	dark.Scrollbar = warmWhite.Faded(0.30)
	dark.SetColor("line", warmWhite.Faded(0.08))
	dark.SetColor("faint", warmWhite.Faded(0.36))
	dark.SetColor("track", warmWhite.Faded(0.22))
	dark.SetColor("inset", warmWhite.Faded(0.045).Over(darkSurf))
	dark.SetColor("raised", warmWhite.Faded(0.075).Over(darkSurf))
	dark.SetColor("field", warmWhite.Faded(0.03).Over(darkBg))
	dark.SetColor("fieldBorder", warmWhite.Faded(0.15))
	dark.SetColor("accentFill", dark.Accent)
	dark.SetColor("knob", warmWhite)

	return t
}
