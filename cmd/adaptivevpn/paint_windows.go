package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"unsafe"
)

// Colors are COLORREF values (BGR). The palette comes from the Android resources.
const (
	backgroundColor = 0x22140B
	sidebarColor    = 0x291A10
	surfaceColor    = 0x332012
	outlineColor    = 0x654D35
	fieldColor      = 0x2B1A0E
	mintColor       = 0xC3E876
	mintDownColor   = 0xA9CE58
	onMintColor     = 0x1F2509
	textColor       = 0xFAF6F1
	mutedColor      = 0xD1C0AB
	disabledColor   = 0xAA9782
	activeColor     = 0x493625
	haloColor       = 0x443425
	haloOuterColor  = 0x3D2B1A
)

var (
	winBeginPaint    = user32.NewProc("BeginPaint")
	winEndPaint      = user32.NewProc("EndPaint")
	winFillRect      = user32.NewProc("FillRect")
	winDrawText      = user32.NewProc("DrawTextW")
	winDrawFocusRect = user32.NewProc("DrawFocusRect")
	winCreateIcon    = user32.NewProc("CreateIcon")
	winDestroyIcon   = user32.NewProc("DestroyIcon")
	gdiCreateDC      = gdi32.NewProc("CreateCompatibleDC")
	gdiDeleteDC      = gdi32.NewProc("DeleteDC")
	gdiCreateBitmap  = gdi32.NewProc("CreateCompatibleBitmap")
	gdiCreateBrush   = gdi32.NewProc("CreateSolidBrush")
	gdiCreateFont    = gdi32.NewProc("CreateFontW")
	gdiSelect        = gdi32.NewProc("SelectObject")
	gdiDelete        = gdi32.NewProc("DeleteObject")
	gdiStock         = gdi32.NewProc("GetStockObject")
	gdiRoundRect     = gdi32.NewProc("RoundRect")
	gdiEllipse       = gdi32.NewProc("Ellipse")
	gdiTextColor     = gdi32.NewProc("SetTextColor")
	gdiBgColor       = gdi32.NewProc("SetBkColor")
	gdiBgMode        = gdi32.NewProc("SetBkMode")
	gdiBlit          = gdi32.NewProc("BitBlt")
	gdiDIB           = gdi32.NewProc("StretchDIBits")
	gdiStretchMode   = gdi32.NewProc("SetStretchBltMode")
)

//go:embed shield.png
var shieldPNG []byte

var shield = loadShield()

type windowFonts struct{ body, button, subhead, title, state uintptr }

type paintState struct {
	dc              uintptr
	erase           int32
	redraw          rect
	restore, update int32
	reserved        [32]byte
}

type drawItem struct {
	controlType, id, item, action, state uint32
	hwnd, dc                             uintptr
	bounds                               rect
	data                                 uintptr
}

type dibHeader struct {
	size                             uint32
	width, height                    int32
	planes, bitCount                 uint16
	compression, sizeImage           uint32
	xPixelsPerMeter, yPixelsPerMeter int32
	colorsUsed, importantColors      uint32
}

type shieldBitmap struct {
	image         image.Image
	hero, sidebar []byte
	header        dibHeader
}

func newFonts(dpi int) windowFonts {
	return windowFonts{
		body: font(15, 400, dpi), button: font(15, 600, dpi), subhead: font(16, 600, dpi),
		title: font(32, 650, dpi), state: font(28, 650, dpi),
	}
}

func font(pixels, weight, dpi int) uintptr {
	height := (pixels*dpi + 48) / 96
	handle, _, _ := gdiCreateFont.Call(uintptr(-height), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(wide("Segoe UI"))))
	return handle
}

func (fonts windowFonts) close() {
	for _, handle := range []uintptr{fonts.body, fonts.button, fonts.subhead, fonts.title, fonts.state} {
		if handle != 0 {
			gdiDelete.Call(handle)
		}
	}
}

func loadShield() shieldBitmap {
	logo, err := png.Decode(bytes.NewReader(shieldPNG))
	if err != nil {
		return shieldBitmap{}
	}
	bounds := logo.Bounds()
	return shieldBitmap{
		image: logo, hero: compositeBGRA(logo, haloColor), sidebar: compositeBGRA(logo, haloOuterColor),
		header: dibHeader{size: 40, width: int32(bounds.Dx()), height: -int32(bounds.Dy()), planes: 1, bitCount: 32},
	}
}

func compositeBGRA(logo image.Image, background uint32) []byte {
	bounds := logo.Bounds()
	flat := image.NewRGBA(bounds)
	fill := color.RGBA{R: byte(background), G: byte(background >> 8), B: byte(background >> 16), A: 255}
	draw.Draw(flat, bounds, image.NewUniform(fill), image.Point{}, draw.Src)
	draw.Draw(flat, bounds, logo, bounds.Min, draw.Over)
	for i := 0; i < len(flat.Pix); i += 4 {
		flat.Pix[i], flat.Pix[i+2] = flat.Pix[i+2], flat.Pix[i]
	}
	return flat.Pix
}

func newBrandIcon() uintptr {
	if shield.image == nil {
		return 0
	}
	const size = 48
	src := shield.image.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.RGBA{R: 18, G: 32, B: 51, A: 255}), image.Point{}, draw.Src)
	for y := 0; y < 36; y++ {
		for x := 0; x < 32; x++ {
			pixel := color.RGBAModel.Convert(shield.image.At(src.Min.X+x*src.Dx()/32, src.Min.Y+y*src.Dy()/36)).(color.RGBA)
			if pixel.A > 128 {
				dst.SetRGBA(x+8, 41-y, color.RGBA{R: 118, G: 232, B: 195, A: 255})
			}
		}
	}
	var mask [size * 6]byte
	for i := 0; i < len(dst.Pix); i += 4 {
		dst.Pix[i], dst.Pix[i+2] = dst.Pix[i+2], dst.Pix[i]
	}
	icon, _, _ := winCreateIcon.Call(0, size, size, 1, 32, uintptr(unsafe.Pointer(&mask[0])), uintptr(unsafe.Pointer(&dst.Pix[0])))
	return icon
}

func (app *application) paint() {
	var state paintState
	dc, _, _ := winBeginPaint.Call(app.hwnd, uintptr(unsafe.Pointer(&state)))
	defer winEndPaint.Call(app.hwnd, uintptr(unsafe.Pointer(&state)))
	var client rect
	winGetClientRect.Call(app.hwnd, uintptr(unsafe.Pointer(&client)))
	if dc == 0 || client.right == 0 || client.bottom == 0 {
		return
	}
	buffer, _, _ := gdiCreateDC.Call(dc)
	bitmap, _, _ := gdiCreateBitmap.Call(dc, uintptr(client.right), uintptr(client.bottom))
	if buffer == 0 || bitmap == 0 {
		if buffer != 0 {
			gdiDeleteDC.Call(buffer)
		}
		if bitmap != 0 {
			gdiDelete.Call(bitmap)
		}
		app.paintSurface(dc, client)
		return
	}
	old, _, _ := gdiSelect.Call(buffer, bitmap)
	app.paintSurface(buffer, client)
	gdiBlit.Call(dc, 0, 0, uintptr(client.right), uintptr(client.bottom), buffer, 0, 0, 0x00CC0020)
	gdiSelect.Call(buffer, old)
	gdiDelete.Call(bitmap)
	gdiDeleteDC.Call(buffer)
}

func (app *application) paintSurface(dc uintptr, client rect) {
	fillRect(dc, client, backgroundColor)
	fillRect(dc, rect{0, 0, int32(app.px(sidebarWidth)), client.bottom}, sidebarColor)
	fillRect(dc, rect{int32(app.px(sidebarWidth - 1)), 0, int32(app.px(sidebarWidth)), client.bottom}, outlineColor)
	drawShape(dc, app.bounds(20, 25, 55, 62), app.px(12), haloOuterColor, 0, false)
	app.drawShield(dc, 28, 33, 19, 22, shield.sidebar)
	drawText(dc, app.bounds(65, 24, 178, 62), "AdaptiveVPN", app.fonts.subhead, textColor, 0x24)
	left := sidebarWidth + mainPadding
	right := app.clientWidth() - mainPadding
	if app.page == devicesPage || app.page == invitationPage {
		app.paintDevices(dc, left, right, int(client.bottom)*96/app.dpi)
		return
	}
	if app.page != connectionPage {
		app.paintAdmin(dc, left, right)
		return
	}
	drawText(dc, app.bounds(left, 24, right, 76), "Подключение", app.fonts.title, textColor, 0x24)
	drawShape(dc, app.bounds(left, 92, right, 304), app.px(20), surfaceColor, outlineColor, false)
	drawShape(dc, app.bounds(right-180, 118, right-31, 267), 0, haloOuterColor, 0, true)
	drawShape(dc, app.bounds(right-166, 132, right-45, 253), 0, haloColor, 0, true)
	app.drawShield(dc, right-133, 161, 54, 62, shield.hero)
	drawShape(dc, app.bounds(left, 320, right, 405), app.px(18), surfaceColor, outlineColor, false)
	drawText(dc, app.bounds(left+24, 333, right-158, 364), "Профиль", app.fonts.subhead, textColor, 0x24)
	drawShape(dc, app.bounds(left, 420, right, 526), app.px(18), surfaceColor, outlineColor, false)
	drawText(dc, app.bounds(left+24, 429, right-24, 460), "Приглашение", app.fonts.subhead, textColor, 0x24)
	drawShape(dc, app.bounds(left+24, 466, right-211, 506), app.px(10), fieldColor, outlineColor, false)
}

func (app *application) bounds(left, top, right, bottom int) rect {
	return rect{int32(app.px(left)), int32(app.px(top)), int32(app.px(right)), int32(app.px(bottom))}
}

func (app *application) drawShield(dc uintptr, x, y, width, height int, pixels []byte) {
	if len(pixels) == 0 {
		return
	}
	gdiStretchMode.Call(dc, 4) // HALFTONE
	gdiDIB.Call(dc, uintptr(app.px(x)), uintptr(app.px(y)), uintptr(app.px(width)), uintptr(app.px(height)),
		0, 0, uintptr(shield.header.width), uintptr(-shield.header.height), uintptr(unsafe.Pointer(&pixels[0])),
		uintptr(unsafe.Pointer(&shield.header)), 0, 0x00CC0020)
}

func (app *application) paintButton(item *drawItem) {
	var bg, fg, outline uintptr = surfaceColor, textColor, outlineColor
	background := uintptr(surfaceColor)
	switch item.id {
	case idAutoConnect:
		background = backgroundColor
	case idDiagnostic, idNavConnection, idNavDevices, idNavServer, idNavRules:
		background = sidebarColor
	}
	fillRect(item.dc, item.bounds, background)
	if item.id == idConnect || item.id == idInviteCreate || item.id == idInviteOpen || item.id == idSetupStart || item.id == idSetupOpen {
		bg, fg, outline = mintColor, onMintColor, mintColor
		if item.state&1 != 0 {
			bg = mintDownColor
		}
	} else if item.state&1 != 0 {
		bg = activeColor
	}
	if item.id == idServerUninstall && item.state&4 == 0 {
		fg = 0xA2A2F6
	}
	if item.state&4 != 0 {
		bg, fg, outline = surfaceColor, disabledColor, outlineColor
	}
	selectedNav := item.id == idNavConnection && app.page == connectionPage ||
		item.id == idNavDevices && (app.page == devicesPage || app.page == invitationPage) ||
		item.id == idNavServer && (app.page == serverPage || app.page == serverSetupPage) ||
		item.id == idNavRules && app.page == rulesPage
	if selectedNav {
		bg, fg, outline = activeColor, mintColor, 0
	}
	drawShape(item.dc, item.bounds, app.px(12), bg, outline, false)
	label := windowText(item.hwnd)
	bounds := item.bounds
	options := uintptr(0x25) // Single line, centered vertically and horizontally.
	if item.id == idNavConnection || item.id == idNavDevices || item.id == idNavServer || item.id == idNavRules {
		bounds.left += int32(app.px(14))
		options = 0x24
		if selectedNav {
			fillRect(item.dc, app.bounds(0, 11, 3, 29), mintColor)
		}
	}
	if item.id == idAutoConnect {
		bounds.left += int32(app.px(54))
		options = 0x24
		box := rect{int32(app.px(23)), int32(app.px(18)), int32(app.px(41)), int32(app.px(36))}
		drawShape(item.dc, box, app.px(5), fieldColor, outlineColor, false)
		if app.autoConnect {
			drawShape(item.dc, box, app.px(5), mintColor, 0, false)
			drawText(item.dc, box, "✓", app.fonts.button, onMintColor, 0x25)
		}
	}
	drawText(item.dc, bounds, label, app.fonts.button, fg, options)
	if item.state&0x10 != 0 {
		focus := item.bounds
		inset := int32(app.px(3))
		focus.left, focus.top = focus.left+inset, focus.top+inset
		focus.right, focus.bottom = focus.right-inset, focus.bottom-inset
		winDrawFocusRect.Call(item.dc, uintptr(unsafe.Pointer(&focus)))
	}
}

func fillRect(dc uintptr, bounds rect, color uintptr) {
	brush, _, _ := gdiCreateBrush.Call(color)
	winFillRect.Call(dc, uintptr(unsafe.Pointer(&bounds)), brush)
	gdiDelete.Call(brush)
}

func drawShape(dc uintptr, bounds rect, radius int, fill, outline uintptr, ellipse bool) {
	if outline != 0 {
		drawShape(dc, bounds, radius, outline, 0, ellipse)
		bounds.left++
		bounds.top++
		bounds.right--
		bounds.bottom--
	}
	brush, _, _ := gdiCreateBrush.Call(fill)
	pen, _, _ := gdiStock.Call(8) // NULL_PEN
	oldBrush, _, _ := gdiSelect.Call(dc, brush)
	oldPen, _, _ := gdiSelect.Call(dc, pen)
	if ellipse {
		gdiEllipse.Call(dc, uintptr(bounds.left), uintptr(bounds.top), uintptr(bounds.right), uintptr(bounds.bottom))
	} else {
		gdiRoundRect.Call(dc, uintptr(bounds.left), uintptr(bounds.top), uintptr(bounds.right), uintptr(bounds.bottom), uintptr(radius), uintptr(radius))
	}
	gdiSelect.Call(dc, oldPen)
	gdiSelect.Call(dc, oldBrush)
	gdiDelete.Call(brush)
}

func drawText(dc uintptr, bounds rect, label string, font, color, flags uintptr) {
	old, _, _ := gdiSelect.Call(dc, font)
	gdiBgMode.Call(dc, 1)
	gdiTextColor.Call(dc, color)
	winDrawText.Call(dc, uintptr(unsafe.Pointer(wide(label))), ^uintptr(0), uintptr(unsafe.Pointer(&bounds)), flags|0x800)
	gdiSelect.Call(dc, old)
}

func (app *application) controlColors(dc, hwnd uintptr) uintptr {
	color := uintptr(mutedColor)
	if hwnd == app.controls[idState] {
		color = textColor
	}
	gdiBgMode.Call(dc, 2)
	gdiTextColor.Call(dc, color)
	if hwnd == app.controls[idServerOutput] {
		return editColors(dc)
	}
	if hwnd == app.controls[idDevicesNotice] || hwnd == app.controls[idServerNotice] || hwnd == app.controls[idRulesNotice] {
		gdiBgColor.Call(dc, backgroundColor)
		return backgroundBrush
	}
	gdiBgColor.Call(dc, surfaceColor)
	return surfaceBrush
}

var editBrush, _, _ = gdiCreateBrush.Call(fieldColor)
var surfaceBrush, _, _ = gdiCreateBrush.Call(surfaceColor)
var backgroundBrush, _, _ = gdiCreateBrush.Call(backgroundColor)

func editColors(dc uintptr) uintptr {
	gdiTextColor.Call(dc, textColor)
	gdiBgColor.Call(dc, fieldColor)
	return editBrush
}
