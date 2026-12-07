package main

import "unsafe"

const (
	wmVScroll     = 0x0115
	wmMouseWheel  = 0x020A
	wmSetFocus    = 0x0007
	wmRevealFocus = 0x8004
)

var (
	winGetWindowRect        = user32.NewProc("GetWindowRect")
	winMonitorFromWindow    = user32.NewProc("MonitorFromWindow")
	winMonitorFromRect      = user32.NewProc("MonitorFromRect")
	winGetMonitorInfo       = user32.NewProc("GetMonitorInfoW")
	winGetMetricsForDPI     = user32.NewProc("GetSystemMetricsForDpi")
	winGetScrollInfo        = user32.NewProc("GetScrollInfo")
	winSetScrollInfo        = user32.NewProc("SetScrollInfo")
	winGetFocus             = user32.NewProc("GetFocus")
	winGetKeyState          = user32.NewProc("GetKeyState")
	winGetNextTabItem       = user32.NewProc("GetNextDlgTabItem")
	winMapWindowPoints      = user32.NewProc("MapWindowPoints")
	winIsWindowVisible      = user32.NewProc("IsWindowVisible")
	winIsWindowEnabled      = user32.NewProc("IsWindowEnabled")
	winGetParent            = user32.NewProc("GetParent")
	winSetWindowSubclass    = comctl32.NewProc("SetWindowSubclass")
	winDefSubclassProc      = comctl32.NewProc("DefSubclassProc")
	winRemoveWindowSubclass = comctl32.NewProc("RemoveWindowSubclass")
)

type monitorInfo struct {
	size          uint32
	monitor, work rect
	flags         uint32
}

func monitorWorkArea(monitor uintptr) (rect, bool) {
	info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := winGetMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	return info.work, ok != 0
}

func fitWindow(bounds, work rect) rect {
	width := min(bounds.right-bounds.left, work.right-work.left)
	height := min(bounds.bottom-bounds.top, work.bottom-work.top)
	x := max(work.left, min(bounds.left, work.right-width))
	y := max(work.top, min(bounds.top, work.bottom-height))
	return rect{x, y, x + width, y + height}
}

func placeInWorkArea(hwnd uintptr, bounds rect, monitor uintptr) {
	if work, ok := monitorWorkArea(monitor); ok {
		bounds = fitWindow(bounds, work)
	}
	winSetWindowPos.Call(hwnd, 0, uintptr(bounds.left), uintptr(bounds.top), uintptr(bounds.right-bounds.left), uintptr(bounds.bottom-bounds.top), 0x0004|0x0010)
}

type pageScroll struct {
	offset, limit, width int // Physical pixels.
	wheelRemainder       int
}

type scrollInfo struct {
	size, mask uint32
	min, max   int32
	page       uint32
	pos, track int32
}

func (app *application) contentHeight() int {
	switch app.page {
	case serverPage, devicesPage:
		return 632
	case rulesPage:
		return 646
	case serverSetupPage:
		return 491
	case invitationPage:
		if app.devices.invitation != nil {
			return 628
		}
		return 575
	case settingsPage:
		return 228
	case profilePage:
		return 294
	default:
		if app.diagnosticsOpen {
			return app.diagnosticsTop() + diagnosticHeight + 12
		}
		if app.shownProfile() != "" {
			return profileCardBottom + 10
		}
		return connectionCardBottom + 10
	}
}

func (app *application) layoutScroll() {
	var client rect
	winGetClientRect.Call(app.hwnd, uintptr(unsafe.Pointer(&client)))
	height := app.px(app.contentHeight())
	app.scroll.limit = max(0, height-int(client.bottom))
	app.scroll.offset = min(app.scroll.offset, app.scroll.limit)
	app.scroll.width = 0
	bar := app.controls[idPageScroll]
	if app.scroll.limit > 0 {
		width, _, _ := winGetMetricsForDPI.Call(2, uintptr(app.dpi)) // SM_CXVSCROLL
		app.scroll.width = int(width)
		winMoveWindow.Call(bar, uintptr(int(client.right)-int(width)), 0, width, uintptr(client.bottom), 1)
		info := scrollInfo{size: uint32(unsafe.Sizeof(scrollInfo{})), mask: 7, max: int32(height - 1), page: uint32(client.bottom), pos: int32(app.scroll.offset)}
		winSetScrollInfo.Call(bar, 2, uintptr(unsafe.Pointer(&info)), 1) // SB_CTL
	}
	showControl(bar, app.scroll.limit > 0)
}

func (app *application) scrollTo(offset int) {
	offset = max(0, min(offset, app.scroll.limit))
	if offset == app.scroll.offset {
		return
	}
	app.scroll.offset = offset
	app.layout()
}

func (app *application) pageScrollCommand(code uint16) {
	var client rect
	winGetClientRect.Call(app.hwnd, uintptr(unsafe.Pointer(&client)))
	screen := max(app.px(32), int(client.bottom)-app.px(32))
	offset := app.scroll.offset
	switch code {
	case 0: // SB_LINEUP
		offset -= app.px(32)
	case 1: // SB_LINEDOWN
		offset += app.px(32)
	case 2: // SB_PAGEUP
		offset -= screen
	case 3: // SB_PAGEDOWN
		offset += screen
	case 4, 5: // SB_THUMBPOSITION, SB_THUMBTRACK
		info := scrollInfo{size: uint32(unsafe.Sizeof(scrollInfo{})), mask: 0x10}
		winGetScrollInfo.Call(app.controls[idPageScroll], 2, uintptr(unsafe.Pointer(&info)))
		offset = int(info.track)
	case 6: // SB_TOP
		offset = 0
	case 7: // SB_BOTTOM
		offset = app.scroll.limit
	}
	app.scrollTo(offset)
}

func (app *application) scrollWheel(delta int) {
	app.scroll.wheelRemainder += delta
	steps := app.scroll.wheelRemainder / 120
	app.scroll.wheelRemainder %= 120
	if steps == 0 {
		return
	}
	lines := uint32(3)
	winSystemParameters.Call(0x0068, 0, uintptr(unsafe.Pointer(&lines)), 0) // SPI_GETWHEELSCROLLLINES
	if lines == ^uint32(0) {
		var client rect
		winGetClientRect.Call(app.hwnd, uintptr(unsafe.Pointer(&client)))
		app.scrollTo(app.scroll.offset - steps*int(client.bottom))
		return
	}
	app.scrollTo(app.scroll.offset - steps*int(lines)*app.px(16))
}

func (app *application) revealFocus() {
	if app.scroll.limit == 0 {
		return
	}
	hwnd, _, _ := winGetFocus.Call()
	if !app.canFocus(hwnd) {
		return
	}
	var bounds, client rect
	winGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&bounds)))
	winMapWindowPoints.Call(0, app.hwnd, uintptr(unsafe.Pointer(&bounds)), 2)
	if int(bounds.left) < app.px(sidebarWidth) {
		return
	}
	winGetClientRect.Call(app.hwnd, uintptr(unsafe.Pointer(&client)))
	if bounds.top < 0 {
		app.scrollTo(app.scroll.offset + int(bounds.top) - app.px(6))
	} else if bounds.bottom > client.bottom {
		app.scrollTo(app.scroll.offset + int(bounds.bottom-client.bottom) + app.px(6))
	}
}

func (app *application) canFocus(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	parent, _, _ := winGetParent.Call(hwnd)
	visible, _, _ := winIsWindowVisible.Call(hwnd)
	enabled, _, _ := winIsWindowEnabled.Call(hwnd)
	return parent == app.hwnd && visible != 0 && enabled != 0
}

func (app *application) tabFocus(current uintptr) bool {
	if !app.canFocus(current) {
		return false
	}
	shift, _, _ := winGetKeyState.Call(0x10) // VK_SHIFT
	previous := (shift >> 15) & 1
	next, _, _ := winGetNextTabItem.Call(app.hwnd, current, previous)
	if next == 0 {
		return false
	}
	winSetFocus.Call(next)
	return true
}

func (app *application) focusProc(hwnd, message, wParam, lParam, id, _ uintptr) uintptr {
	if message == 0x0082 { // WM_NCDESTROY
		winRemoveWindowSubclass.Call(hwnd, app.focusCallback, id)
	}
	result, _, _ := winDefSubclassProc.Call(hwnd, message, wParam, lParam)
	if message == wmSetFocus {
		winPostMessage.Call(app.hwnd, wmRevealFocus, 0, 0)
	}
	return result
}
