package main

import (
	"bytes"
	"image"
	"image/color"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

const (
	wmSystemColorChange = 0x0015
	wmSettingChange     = 0x001A
	wmThemeChanged      = 0x031A
)

var (
	winSystemParameters = user32.NewProc("SystemParametersInfoW")
	winGetSystemColor   = user32.NewProc("GetSysColor")
	winRedrawWindow     = user32.NewProc("RedrawWindow")
	winNotifyEvent      = user32.NewProc("NotifyWinEvent")
)

// Color values use the Win32 COLORREF (BGR) order.
type palette struct {
	background, sidebar, surface, outline, field uintptr
	text, muted, disabled, warning, error        uintptr
	mint, mintDown, onMint, accentText           uintptr
	active, activeText, halo, haloOuter          uintptr
	dark, contrast                               bool
}

var darkPalette = palette{
	background: 0x22140B, sidebar: 0x291A10, surface: 0x332012, outline: 0x654D35, field: 0x2B1A0E,
	text: 0xFAF6F1, muted: 0xD1C0AB, disabled: 0xAA9782, warning: 0x87D2FD, error: 0xA2A2F6,
	mint: 0xC3E876, mintDown: 0xA9CE58, onMint: 0x1F2509, accentText: 0xC3E876,
	active: 0x493625, activeText: 0xFAF6F1, halo: 0x443425, haloOuter: 0x3D2B1A,
	dark: true,
}

var lightPalette = palette{
	background: 0xF9F8F5, sidebar: 0xF1F4ED, surface: 0xFFFFFF, outline: 0x867567, field: 0xF6F2EE,
	text: 0x2A2514, muted: 0x5C5344, disabled: 0x746B61, warning: 0x0B4B84, error: 0x2725A2,
	mint: 0xC3E876, mintDown: 0xA9CE58, onMint: 0x1F2509, accentText: 0x475D14,
	active: 0xE2F2DC, activeText: 0x2A2514, halo: 0xD5EDC7, haloOuter: 0xE4F4DF,
}

type highContrast struct {
	size, flags uint32
	scheme      *uint16
}

func systemColor(index uintptr) uintptr {
	value, _, _ := winGetSystemColor.Call(index)
	return value
}

func contrastPalette() palette {
	bg, text := systemColor(5), systemColor(8) // COLOR_WINDOW, COLOR_WINDOWTEXT
	highlight, onHighlight := systemColor(13), systemColor(14)
	return palette{
		background: bg, sidebar: bg, surface: bg, outline: text, field: bg,
		text: text, muted: text, disabled: systemColor(17), warning: text, error: text,
		mint: highlight, mintDown: highlight, onMint: onHighlight, accentText: onHighlight,
		active: highlight, activeText: onHighlight, halo: bg, haloOuter: bg,
		contrast: true,
	}
}

func readPalette() palette {
	contrast := highContrast{size: uint32(unsafe.Sizeof(highContrast{}))}
	if ok, _, _ := winSystemParameters.Call(0x0042, uintptr(contrast.size), uintptr(unsafe.Pointer(&contrast)), 0); ok != 0 && contrast.flags&1 != 0 {
		return contrastPalette()
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		if light, _, err := key.GetIntegerValue("AppsUseLightTheme"); err == nil && light == 0 {
			return darkPalette
		}
	}
	return lightPalette
}

type themeBrushes struct{ field, surface, background uintptr }

func newThemeBrushes(colors palette) themeBrushes {
	field, _, _ := gdiCreateBrush.Call(colors.field)
	surface, _, _ := gdiCreateBrush.Call(colors.surface)
	background, _, _ := gdiCreateBrush.Call(colors.background)
	return themeBrushes{field: field, surface: surface, background: background}
}

func (brushes *themeBrushes) close() {
	for _, brush := range []uintptr{brushes.field, brushes.surface, brushes.background} {
		if brush != 0 {
			gdiDelete.Call(brush)
		}
	}
	*brushes = themeBrushes{}
}

type themeLogos struct{ hero, dimHero, sidebar []byte }

func newThemeLogos(colors palette) themeLogos {
	logo := shield.image
	if logo == nil {
		return themeLogos{}
	}
	if colors.contrast {
		mono := image.NewNRGBA(logo.Bounds())
		ink := color.NRGBA{R: byte(colors.text), G: byte(colors.text >> 8), B: byte(colors.text >> 16), A: 255}
		for y := mono.Bounds().Min.Y; y < mono.Bounds().Max.Y; y++ {
			for x := mono.Bounds().Min.X; x < mono.Bounds().Max.X; x++ {
				r, g, b, a := logo.At(x, y).RGBA()
				if a >= 0x8000 && r+g+b > 3*0x8000 {
					mono.SetNRGBA(x, y, ink)
				}
			}
		}
		logo = mono
	}
	hero := compositeBGRA(logo, uint32(colors.halo))
	dim := hero
	if !colors.contrast {
		dim = bytes.Clone(hero)
		for i := 0; i < len(dim); i += 4 {
			dim[i] = blendShieldByte(hero[i], byte(colors.halo>>16))
			dim[i+1] = blendShieldByte(hero[i+1], byte(colors.halo>>8))
			dim[i+2] = blendShieldByte(hero[i+2], byte(colors.halo))
		}
	}
	return themeLogos{hero: hero, dimHero: dim, sidebar: compositeBGRA(logo, uint32(colors.haloOuter))}
}

func (app *application) refreshTheme() {
	colors := readPalette()
	if colors == app.colors {
		return
	}
	old := app.brushes
	app.colors = colors
	app.brushes = newThemeBrushes(colors)
	app.logos = newThemeLogos(colors)
	applyWindowTheme(app.hwnd, colors)
	winRedrawWindow.Call(app.hwnd, 0, 0, 0x0081) // RDW_INVALIDATE | RDW_ALLCHILDREN
	if app.profileDialog != 0 {
		applyWindowTheme(app.profileDialog, colors)
		winRedrawWindow.Call(app.profileDialog, 0, 0, 0x0085) // Also erase the native dialog background.
	}
	old.close()
}

func applyWindowTheme(hwnd uintptr, colors palette) {
	if winSetDWMAttribute.Find() != nil {
		return
	}
	var dark uint32
	if colors.dark {
		dark = 1
	}
	winSetDWMAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4) // DWMWA_USE_IMMERSIVE_DARK_MODE
	border, caption, text := uint32(colors.outline), uint32(colors.sidebar), uint32(colors.text)
	if colors.contrast {
		border, caption, text = ^uint32(0), ^uint32(0), ^uint32(0) // DWMWA_COLOR_DEFAULT
	}
	winSetDWMAttribute.Call(hwnd, 34, uintptr(unsafe.Pointer(&border)), 4)
	winSetDWMAttribute.Call(hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)
	winSetDWMAttribute.Call(hwnd, 36, uintptr(unsafe.Pointer(&text)), 4)
}
