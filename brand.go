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

	ink := core.RGB(0x1c1917)
	light.Background = core.RGB(0xfaf8f6)
	light.Surface = core.RGB(0xffffff)
	light.SurfaceHover = ink.Faded(0.04)
	light.SurfacePressed = ink.Faded(0.08)
	light.Border = ink.Faded(0.11)
	light.Text = ink
	light.TextMuted = core.RGB(0x78716c)
	light.Accent = core.RGB(0xf25c33)
	light.AccentHover = core.RGB(0xe04d25)
	light.AccentPressed = core.RGB(0xc9411c)
	light.AccentText = core.RGB(0xffffff)
	light.Selection = core.RGBA(0xf25c33, 0.20)
	light.Focus = core.RGBA(0xf25c33, 0.50)
	light.SetColor("inset", core.RGB(0xf3efec))
	light.SetColor("raised", core.RGB(0xffffff))
	light.SetColor("field", core.RGB(0xffffff))
	light.SetColor("fieldBorder", ink.Faded(0.14))
	light.SetColor("accentFill", light.Accent)

	paper := core.RGB(0xf5f2ef)
	dark.Background = core.RGB(0x121110)
	dark.Surface = core.RGB(0x1c1a19)
	dark.SurfaceHover = paper.Faded(0.06)
	dark.SurfacePressed = paper.Faded(0.10)
	dark.Border = paper.Faded(0.12)
	dark.Text = paper
	dark.TextMuted = paper.Faded(0.58)
	dark.Accent = core.RGB(0xff724c)
	dark.AccentHover = core.RGB(0xff8563)
	dark.AccentPressed = core.RGB(0xeb5e38)
	dark.AccentText = core.RGB(0xffffff)
	dark.Selection = core.RGBA(0xff724c, 0.24)
	dark.Focus = core.RGBA(0xff724c, 0.72)
	dark.SetColor("inset", core.RGB(0x252220))
	dark.SetColor("raised", core.RGB(0x292524))
	dark.SetColor("field", core.RGB(0x181615))
	dark.SetColor("fieldBorder", paper.Faded(0.15))
	dark.SetColor("accentFill", dark.Accent)

	return t
}
