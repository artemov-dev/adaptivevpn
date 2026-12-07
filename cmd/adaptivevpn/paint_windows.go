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
	gdiSave          = gdi32.NewProc("SaveDC")
	gdiRestore       = gdi32.NewProc("RestoreDC")
	gdiClipRect      = gdi32.NewProc("IntersectClipRect")
	gdiViewport      = gdi32.NewProc("SetViewportOrgEx")
)

const noOutline = ^uintptr(0)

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
	image  image.Image
	header dibHeader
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
		image:  logo,
		header: dibHeader{size: 40, width: int32(bounds.Dx()), height: -int32(bounds.Dy()), planes: 1, bitCount: 32},
	}
}

func blendShieldByte(pixel, background byte) byte {
	return byte((int(pixel) + int(background)) / 2)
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
	fillRect(dc, client, app.colors.background)
	fillRect(dc, rect{0, 0, int32(app.px(sidebarWidth)), client.bottom}, app.colors.sidebar)
	fillRect(dc, rect{int32(app.px(sidebarWidth - 1)), 0, int32(app.px(sidebarWidth)), client.bottom}, app.colors.outline)
	drawShape(dc, app.bounds(20, 25, 55, 62), app.px(12), app.colors.haloOuter, noOutline, false)
	app.drawShield(dc, 28, 33, 19, 22, app.logos.sidebar)
	drawText(dc, app.bounds(65, 24, 178, 62), "AdaptiveVPN", app.fonts.subhead, app.colors.text, 0x24)
	left := sidebarWidth + mainPadding
	right := app.clientWidth() - mainPadding
	saved, _, _ := gdiSave.Call(dc)
	if saved != 0 {
		defer gdiRestore.Call(dc, saved)
		gdiClipRect.Call(dc, uintptr(app.px(sidebarWidth)), 0, uintptr(int(client.right)-app.scroll.width), uintptr(client.bottom))
		gdiViewport.Call(dc, 0, uintptr(-app.scroll.offset), 0)
	}
	if app.page.adminSection() != connectionPage {
		app.paintAdminHeader(dc, left, right)
	}
	switch app.page {
	case devicesPage, invitationPage:
		app.paintDevices(dc, left, right, max(app.contentHeight(), int(client.bottom)*96/app.dpi))
		return
	case serverPage, serverSetupPage, rulesPage:
		app.paintAdmin(dc, left, right)
		return
	case settingsPage:
		drawText(dc, app.bounds(left, 24, right, 76), "Настройки", app.fonts.title, app.colors.text, 0x24)
		drawShape(dc, app.bounds(left, 92, right, 212), app.px(18), app.colors.surface, app.colors.outline, false)
		return
	case profilePage:
		drawText(dc, app.bounds(left, 24, right, 76), "Детали профиля", app.fonts.title, app.colors.text, 0x24)
		drawShape(dc, app.bounds(left, 92, right, 278), app.px(18), app.colors.surface, app.colors.outline, false)
		drawText(dc, app.bounds(left+24, 136, right-24, 168), "Путь к файлу профиля", app.fonts.subhead, app.colors.text, 0x24)
		app.paintField(dc, left+24, 170, right-24, 210)
		return
	}
	app.paintConnection(dc, left, right)
}

func (view connectionView) marker(colors palette) (uintptr, string) {
	switch view.visual {
	case visualConnected:
		return colors.mint, "✓"
	case visualReconnect:
		return colors.warning, "↻"
	case visualWorking:
		return colors.muted, "…"
	case visualError:
		return colors.error, "!"
	default:
		return colors.muted, "–"
	}
}

func (app *application) paintConnection(dc uintptr, left, right int) {
	view := app.connectionView()
	accent, symbol := view.marker(app.colors)
	ink := app.colors.onMint
	if app.colors.contrast {
		accent = app.colors.mint
	} else if !app.colors.dark && view.visual != visualConnected {
		ink = app.colors.surface
	}
	drawText(dc, app.bounds(left, 24, right, 76), "Подключение", app.fonts.title, app.colors.text, 0x24)
	drawShape(dc, app.bounds(left, 92, right, connectionCardBottom), app.px(20), app.colors.surface, app.colors.outline, false)
	if right-left >= 475 {
		drawShape(dc, app.bounds(right-180, 108, right-31, 257), 0, app.colors.haloOuter, accent, true)
		drawShape(dc, app.bounds(right-166, 122, right-45, 243), 0, app.colors.halo, noOutline, true)
		logo := app.logos.dimHero
		if view.visual == visualConnected || view.visual == visualReconnect {
			logo = app.logos.hero
		}
		app.drawShield(dc, right-133, 151, 54, 62, logo)
	}
	marker := app.bounds(left+24, 113, left+44, 133)
	drawShape(dc, marker, 0, accent, noOutline, true)
	drawText(dc, marker, symbol, app.fonts.button, ink, 0x25)
	if view.busy() {
		drawShape(dc, app.bounds(left+24, 251, left+156, 257), app.px(6), app.colors.surface, app.colors.outline, false)
		start := left + 24 + app.progressFrame*14
		drawShape(dc, app.bounds(start, 251, start+34, 257), app.px(6), accent, noOutline, false)
	}
	if app.shownProfile() != "" {
		drawShape(dc, app.bounds(left, profileCardTop, right, profileCardBottom), app.px(18), app.colors.surface, app.colors.outline, false)
		drawText(dc, app.bounds(left+24, profileCardTop+7, right-170, profileCardTop+38), "Профиль", app.fonts.subhead, app.colors.text, 0x24)
	}
	if app.diagnosticsOpen {
		top := app.diagnosticsTop()
		drawShape(dc, app.bounds(left, top, right, top+diagnosticHeight), app.px(18), app.colors.surface, app.colors.outline, false)
		app.paintField(dc, left+24, top+14, right-24, top+92)
	}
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
	var bg, fg, outline uintptr = app.colors.surface, app.colors.text, app.colors.outline
	background := uintptr(app.colors.surface)
	sidebarNav := item.id == idNavConnection || item.id == idNavAdmin || item.id == idNavSettings
	switch item.id {
	case idDiagnostic, idNavConnection, idNavAdmin, idNavSettings:
		background = app.colors.sidebar
	case idNavDevices, idNavServer, idNavRules:
		background = app.colors.background
	}
	fillRect(item.dc, item.bounds, background)
	if item.id == idConnect || item.id == idInviteCreate || item.id == idInviteOpen || item.id == idSetupStart || item.id == idSetupOpen {
		bg, fg, outline = app.colors.mint, app.colors.onMint, app.colors.mint
		if item.state&1 != 0 {
			bg = app.colors.mintDown
		}
	} else if item.state&1 != 0 {
		bg, fg = app.colors.active, app.colors.activeText
	}
	if item.id == idServerUninstall && item.state&5 == 0 {
		fg = app.colors.error
	}
	if item.state&4 != 0 {
		bg, fg, outline = app.colors.surface, app.colors.disabled, app.colors.outline
	}
	section := app.page.adminSection()
	selectedNav := item.id == idNavConnection && (app.page == connectionPage || app.page == profilePage) ||
		item.id == idNavAdmin && section != connectionPage ||
		item.id == idNavDevices && section == devicesPage ||
		item.id == idNavServer && section == serverPage ||
		item.id == idNavRules && section == rulesPage ||
		item.id == idNavSettings && app.page == settingsPage
	if selectedNav {
		bg, fg, outline = app.colors.active, app.colors.accentText, noOutline
	}
	drawShape(item.dc, item.bounds, app.px(12), bg, outline, false)
	label := windowText(item.hwnd)
	bounds := item.bounds
	options := uintptr(0x25) // Single line, centered vertically and horizontally.
	if sidebarNav {
		bounds.left += int32(app.px(14))
		options = 0x24
		if item.id == idNavAdmin {
			label = "Управление\nсервером"
			bounds.top += int32(app.px(6))
			options = 0x10 // DT_WORDBREAK
		}
		if selectedNav {
			middle := (item.bounds.top + item.bounds.bottom) / 2
			fillRect(item.dc, rect{item.bounds.left, middle - int32(app.px(9)), item.bounds.left + int32(app.px(3)), middle + int32(app.px(9))}, app.colors.accentText)
		}
	}
	drawText(item.dc, bounds, label, app.fonts.button, fg, options)
	if item.state&0x10 != 0 {
		app.drawFocus(item.dc, item.bounds)
	}
}

func (app *application) drawFocus(dc uintptr, bounds rect) {
	inset := int32(app.px(3))
	bounds.left, bounds.top = bounds.left+inset, bounds.top+inset
	bounds.right, bounds.bottom = bounds.right-inset, bounds.bottom-inset
	winDrawFocusRect.Call(dc, uintptr(unsafe.Pointer(&bounds)))
}

func fillRect(dc uintptr, bounds rect, color uintptr) {
	brush, _, _ := gdiCreateBrush.Call(color)
	winFillRect.Call(dc, uintptr(unsafe.Pointer(&bounds)), brush)
	gdiDelete.Call(brush)
}

func drawShape(dc uintptr, bounds rect, radius int, fill, outline uintptr, ellipse bool) {
	if outline != noOutline {
		drawShape(dc, bounds, radius, outline, noOutline, ellipse)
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
	color := uintptr(app.colors.muted)
	if hwnd == app.controls[idState] || hwnd == app.controls[idAutoConnect] || hwnd == app.controls[idAdminTargetSummary] {
		color = app.colors.text
	}
	if hwnd == app.controls[idConnectionWarning] {
		color = app.colors.warning
	}
	if hwnd == app.controls[idConnectionNotice] && app.currentIssue() != noVPNIssue {
		color = app.colors.error
	}
	gdiBgMode.Call(dc, 2)
	gdiTextColor.Call(dc, color)
	if hwnd == app.controls[idServerOutput] || hwnd == app.controls[idProfilePath] || hwnd == app.controls[idDiagnosticText] {
		return app.editColors(dc)
	}
	if hwnd == app.controls[idDevicesNotice] || hwnd == app.controls[idServerNotice] || hwnd == app.controls[idRulesNotice] {
		gdiBgColor.Call(dc, app.colors.background)
		return app.brushes.background
	}
	gdiBgColor.Call(dc, app.colors.surface)
	return app.brushes.surface
}

func (app *application) editColors(dc uintptr) uintptr {
	gdiTextColor.Call(dc, app.colors.text)
	gdiBgColor.Call(dc, app.colors.field)
	return app.brushes.field
}
