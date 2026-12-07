package main

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmCreate           = 0x0001
	wmDestroy          = 0x0002
	wmClose            = 0x0010
	wmSize             = 0x0005
	wmPaint            = 0x000F
	wmEraseBackground  = 0x0014
	wmMinMax           = 0x0024
	wmDrawItem         = 0x002B
	wmSetFont          = 0x0030
	wmKeyDown          = 0x0100
	wmChangeUIState    = 0x0127
	wmCommand          = 0x0111
	wmTimer            = 0x0113
	wmEditColor        = 0x0133
	wmListColor        = 0x0134
	wmButtonColor      = 0x0135
	wmStaticColor      = 0x0138
	wmPaste            = 0x0302
	wmPrintClient      = 0x0318
	wmDPIChanged       = 0x02E0
	wmOperation        = 0x8001
	wmStatus           = 0x8002
	wmConnectionResult = 0x8003

	styleWindow      = 0x02CF0000 // WS_OVERLAPPEDWINDOW | WS_CLIPCHILDREN
	styleChild       = 0x50000000
	styleTab         = 0x00010000
	styleOwnerDraw   = 0x0000000B
	styleAutoCheck   = 0x00000003
	styleAutoHScroll = 0x00000080
	styleEllipsis    = 0x00004000
	styleNoPrefix    = 0x00000080 // SS_NOPREFIX
	bmGetCheck       = 0x00F0
	bmSetCheck       = 0x00F1
	emSetSel         = 0x00B1
	emSetLimitText   = 0x00C5
	emSetCueBanner   = 0x1501
	messageError     = 0x10
	messageInfo      = 0x40
	initialWidth     = 964
	initialHeight    = 692
	sidebarWidth     = 190
	mainPadding      = 32
)

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	gdi32               = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi              = windows.NewLazySystemDLL("dwmapi.dll")
	comdlg32            = windows.NewLazySystemDLL("comdlg32.dll")
	comctl32            = windows.NewLazySystemDLL("comctl32.dll")
	winRegisterClass    = user32.NewProc("RegisterClassExW")
	winCreateWindow     = user32.NewProc("CreateWindowExW")
	winDefWindow        = user32.NewProc("DefWindowProcW")
	winShowWindow       = user32.NewProc("ShowWindow")
	winUpdateWindow     = user32.NewProc("UpdateWindow")
	winGetMessage       = user32.NewProc("GetMessageW")
	winDialogMessage    = user32.NewProc("IsDialogMessageW")
	winTranslateMessage = user32.NewProc("TranslateMessage")
	winDispatchMessage  = user32.NewProc("DispatchMessageW")
	winPostMessage      = user32.NewProc("PostMessageW")
	winPostQuit         = user32.NewProc("PostQuitMessage")
	winSendMessage      = user32.NewProc("SendMessageW")
	winEnableWindow     = user32.NewProc("EnableWindow")
	winSetFocus         = user32.NewProc("SetFocus")
	winSetText          = user32.NewProc("SetWindowTextW")
	winGetText          = user32.NewProc("GetWindowTextW")
	winGetTextLength    = user32.NewProc("GetWindowTextLengthW")
	winGetClientRect    = user32.NewProc("GetClientRect")
	winSetWindowPos     = user32.NewProc("SetWindowPos")
	winMoveWindow       = user32.NewProc("MoveWindow")
	winSetTimer         = user32.NewProc("SetTimer")
	winKillTimer        = user32.NewProc("KillTimer")
	winInvalidate       = user32.NewProc("InvalidateRect")
	winLoadCursor       = user32.NewProc("LoadCursorW")
	winMessageBox       = user32.NewProc("MessageBoxW")
	winSetDPIAwareness  = user32.NewProc("SetProcessDpiAwarenessContext")
	winGetDPI           = user32.NewProc("GetDpiForWindow")
	winGetSystemDPI     = user32.NewProc("GetDpiForSystem")
	winSetDWMAttribute  = dwmapi.NewProc("DwmSetWindowAttribute")
	winOpenFile         = comdlg32.NewProc("GetOpenFileNameW")
	winDialogError      = comdlg32.NewProc("CommDlgExtendedError")
)

type point struct{ x, y int32 }
type rect struct{ left, top, right, bottom int32 }
type windowClass struct {
	size, style                        uint32
	procedure                          uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	smallIcon                          uintptr
}
type windowMessage struct {
	hwnd           uintptr
	code           uint32
	wParam, lParam uintptr
	time           uint32
	point          point
	private        uint32
}
type minMaxInfo struct {
	reserved, maxSize, maxPosition, minTrack, maxTrack point
}

func wide(text string) *uint16 { return windows.StringToUTF16Ptr(text) }

func (app *application) show() error {
	if winSetDPIAwareness.Find() == nil {
		winSetDPIAwareness.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	}
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &instance); err != nil {
		return err
	}
	cursor, _, _ := winLoadCursor.Call(0, 32512)
	icon := newBrandIcon()
	if icon != 0 {
		defer winDestroyIcon.Call(icon)
	}
	class := windowClass{
		instance: uintptr(instance), cursor: cursor, icon: icon, smallIcon: icon,
		procedure: windows.NewCallback(app.windowProc), className: wide("AdaptiveVPNDesktop"),
	}
	class.size = uint32(unsafe.Sizeof(class))
	if registered, _, err := winRegisterClass.Call(uintptr(unsafe.Pointer(&class))); registered == 0 {
		return err
	}
	dpi, _, _ := winGetSystemDPI.Call()
	app.dpi = max(int(dpi), 96)
	hwnd, _, err := winCreateWindow.Call(
		0, uintptr(unsafe.Pointer(class.className)), uintptr(unsafe.Pointer(wide("AdaptiveVPN"))),
		styleWindow, 0x80000000, 0x80000000, uintptr(app.px(initialWidth)), uintptr(app.px(initialHeight)),
		0, 0, uintptr(instance), 0,
	)
	runtime.KeepAlive(class)
	if hwnd == 0 {
		return err
	}
	var bounds rect
	if ok, _, _ := winGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&bounds))); ok != 0 {
		monitor, _, _ := winMonitorFromWindow.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
		bounds.right = bounds.left + int32(app.px(initialWidth))
		bounds.bottom = bounds.top + int32(app.px(initialHeight))
		placeInWorkArea(hwnd, bounds, monitor)
	}
	winShowWindow.Call(hwnd, 1)
	winSendMessage.Call(hwnd, wmChangeUIState, 0x00010002, 0) // UIS_CLEAR, UISF_HIDEFOCUS
	if primary := app.controls[idConnect]; app.canFocus(primary) {
		winSetFocus.Call(primary)
	} else {
		winSetFocus.Call(hwnd)
	}
	winUpdateWindow.Call(hwnd)
	var message windowMessage
	for {
		next, _, err := winGetMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		switch int32(next) {
		case -1:
			return err
		case 0:
			return nil
		}
		if message.code == wmKeyDown && message.wParam == 9 && app.tabFocus(message.hwnd) {
			continue
		}
		if message.code == wmKeyDown && message.wParam == 13 && app.page == connectionPage &&
			(message.hwnd == hwnd || message.hwnd == app.controls[idConnect]) {
			if message.lParam&0x40000000 == 0 {
				app.commandConnection()
			}
			continue
		}
		handled, _, _ := winDialogMessage.Call(hwnd, uintptr(unsafe.Pointer(&message)))
		if handled == 0 {
			winTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
			winDispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
		}
	}
}

func windowPointer(value uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&value)) }

func (app *application) windowProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch message {
	case wmCreate:
		app.hwnd = hwnd
		dpi, _, _ := winGetDPI.Call(hwnd)
		if dpi != 0 {
			app.dpi = int(dpi)
		}
		app.fonts = newFonts(app.dpi)
		app.refreshTheme()
		if !app.createControls() {
			app.fonts.close()
			app.brushes.close()
			return ^uintptr(0)
		}
		app.layout()
		app.render()
		winSetTimer.Call(hwnd, 1, 1000, 0)
		app.refreshStatus()
		return 0
	case wmSize:
		if len(app.controls) != 0 && wParam != 1 {
			app.layout()
			app.revealFocus()
		}
		return 0
	case wmMinMax:
		info := (*minMaxInfo)(windowPointer(lParam))
		monitor, _, _ := winMonitorFromWindow.Call(hwnd, 2)
		width, height := int32(app.px(800)), int32(app.px(350))
		if work, ok := monitorWorkArea(monitor); ok {
			width = min(width, work.right-work.left)
			height = min(height, work.bottom-work.top)
		}
		info.minTrack = point{width, height}
		return 0
	case wmDPIChanged:
		app.dpi = int(uint16(wParam))
		old := app.fonts
		app.fonts = newFonts(app.dpi)
		app.updateFonts()
		old.close()
		bounds := (*rect)(windowPointer(lParam))
		monitor, _, _ := winMonitorFromRect.Call(lParam, 2)
		placeInWorkArea(hwnd, *bounds, monitor)
		app.layout()
		app.revealFocus()
		return 0
	case wmThemeChanged, wmSystemColorChange, wmSettingChange:
		app.refreshTheme()
	case wmPaint:
		app.paint()
		return 0
	case wmPrintClient:
		var client rect
		winGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client)))
		app.paintSurface(wParam, client)
		return 0
	case wmEraseBackground:
		return 1
	case wmDrawItem:
		item := (*drawItem)(windowPointer(lParam))
		switch item.id {
		case idDeviceList:
			app.paintDeviceRow(item)
		case idRulesList:
			app.paintRuleRow(item)
		default:
			app.paintButton(item)
		}
		return 1
	case wmEditColor, wmListColor:
		return app.editColors(wParam)
	case wmStaticColor:
		return app.controlColors(wParam, lParam)
	case wmButtonColor:
		if lParam == app.controls[idAutoConnect] {
			return app.controlColors(wParam, lParam)
		}
	case wmCommand:
		if lParam == 0 && uint16(wParam) == dialogOK && app.page == connectionPage {
			app.commandConnection()
			return 0
		}
		if lParam != 0 {
			id, notification := int(uint16(wParam)), uint16(wParam>>16)
			switch {
			case (id == idVPSTarget || id == idAdminSSHPort) && notification == 0x0300: // EN_CHANGE
				app.updateTarget()
			case id == idDeviceList && notification == 1: // LBN_SELCHANGE
				app.renderDevices()
			case id == idRulesList && notification == 1:
				app.renderAdmin()
			case notification == 0:
				app.command(id)
			}
		}
		return 0
	case wmRevealFocus:
		app.revealFocus()
		return 0
	case wmVScroll:
		if lParam != 0 && lParam == app.controls[idPageScroll] {
			app.pageScrollCommand(uint16(wParam))
			return 0
		}
	case wmMouseWheel:
		if app.scroll.limit > 0 {
			app.scrollWheel(int(int16(wParam >> 16)))
			return 0
		}
	case wmOperation:
		app.finishOperation(<-app.results)
		return 0
	case wmStatus:
		result := <-app.statuses
		app.polling = false
		if app.applyStatus(result) {
			app.render()
			focus, _, _ := winGetFocus.Call()
			if primary := app.controls[idConnect]; app.page == connectionPage && focus == hwnd && app.canFocus(primary) {
				winSetFocus.Call(primary)
			}
		} else {
			app.refreshStatus()
		}
		return 0
	case wmConnectionResult:
		if app.applyConnectionResult(<-app.connectionResults) {
			app.render()
			app.refreshStatus()
		}
		return 0
	case wmTimer:
		if wParam == progressTimer {
			if app.animationRunning {
				app.tickConnectionAnimation()
			}
			return 0
		}
		app.updateInvitationClock()
		app.refreshStatus()
		return 0
	case wmClose:
		if app.operation != 0 || app.pendingConnection != noConnectionRequest {
			showMessage(app.hwnd, "Дождитесь завершения текущей операции.", messageInfo)
			return 0
		}
	case wmDestroy:
		winKillTimer.Call(hwnd, 1)
		winKillTimer.Call(hwnd, progressTimer)
		app.fonts.close()
		app.brushes.close()
		winPostQuit.Call(0)
		return 0
	}
	result, _, _ := winDefWindow.Call(hwnd, message, wParam, lParam)
	return result
}

func (app *application) createControls() bool {
	controls := []struct {
		id          int
		class, text string
		style       uint32
	}{
		{idNavConnection, "BUTTON", "Подключение", styleTab | styleOwnerDraw},
		{idNavAdmin, "BUTTON", "Управление сервером", styleTab | styleOwnerDraw},
		{idNavSettings, "BUTTON", "Настройки", styleTab | styleOwnerDraw},
		{idDiagnostic, "BUTTON", "Диагностика", styleTab | styleOwnerDraw},
		{idState, "STATIC", "", 0},
		{idNotice, "STATIC", "", 0},
		{idConnectionWarning, "STATIC", "", 0},
		{idConnect, "BUTTON", "Добавить профиль", styleTab | styleOwnerDraw},
		{idCheckService, "BUTTON", "Проверить службу", styleTab | styleOwnerDraw},
		{idConnectionNotice, "STATIC", "", 0},
		{idProfile, "STATIC", "", styleEllipsis | styleNoPrefix},
		{idProfileDetails, "BUTTON", "Детали профиля", styleTab | styleOwnerDraw},
		{idDiagnosticText, "EDIT", "", styleTab | 0x00200844}, // WS_VSCROLL, ES_READONLY, ES_AUTOVSCROLL, ES_MULTILINE
		{idRunDiagnostic, "BUTTON", "Проверить связь", styleTab | styleOwnerDraw},
		{idProfileDetailsNotice, "STATIC", "", styleEllipsis | styleNoPrefix},
		{idProfilePath, "EDIT", "", styleTab | styleAutoHScroll | 0x0800}, // ES_READONLY
		{idChangeProfile, "BUTTON", "Сменить профиль…", styleTab | styleOwnerDraw},
		{idAutoConnect, "BUTTON", "Подключать VPN при входе в Windows", styleTab | styleAutoCheck},
		{idAutoConnectNotice, "STATIC", "", 0},
		{idSetupOpen, "BUTTON", "Установить VPS", styleTab | styleOwnerDraw},
		{idSetupBack, "BUTTON", "К серверу", styleTab | styleOwnerDraw},
		{idInviteOpen, "BUTTON", "Пригласить", styleTab | styleOwnerDraw},
		{idInviteBack, "BUTTON", "К устройствам", styleTab | styleOwnerDraw},
		{idNavServer, "BUTTON", "Сервер", styleTab | styleOwnerDraw},
		{idNavDevices, "BUTTON", "Устройства и приглашения", styleTab | styleOwnerDraw},
		{idNavRules, "BUTTON", "Серверные правила", styleTab | styleOwnerDraw},
		{idAdminTargetSummary, "STATIC", "", styleEllipsis | styleNoPrefix},
		{idVPSTarget, "EDIT", "", styleTab | styleAutoHScroll},
		{idAdminSSHPort, "EDIT", "", styleTab | 0x2000},
		{idServerStatus, "BUTTON", "Статус", styleTab | styleOwnerDraw},
		{idDeviceRefresh, "BUTTON", "Обновить", styleTab | styleOwnerDraw},
		{idRulesStatus, "BUTTON", "Проверить", styleTab | styleOwnerDraw},
		{idServerStart, "BUTTON", "Запустить", styleTab | styleOwnerDraw},
		{idServerStop, "BUTTON", "Остановить", styleTab | styleOwnerDraw},
		{idServerRestart, "BUTTON", "Перезапустить", styleTab | styleOwnerDraw},
		{idServerLogs, "BUTTON", "Журнал", styleTab | styleOwnerDraw},
		{idServerVersion, "EDIT", "", styleTab | styleAutoHScroll},
		{idServerUpdate, "BUTTON", "Обновить сервер", styleTab | styleOwnerDraw},
		{idServerInvites, "BUTTON", "Включить приглашения", styleTab | styleOwnerDraw},
		{idServerOutput, "EDIT", "", styleTab | 0x00200844}, // WS_VSCROLL, ES_READONLY, ES_AUTOVSCROLL, ES_MULTILINE
		{idServerNotice, "STATIC", "", 0},
		{idServerUninstall, "BUTTON", "Удалить сервер", styleTab | styleOwnerDraw},
		{idSetupVPNPort, "EDIT", "443", styleTab | 0x2000},
		{idSetupStart, "BUTTON", "Начать установку", styleTab | styleOwnerDraw},
		{idSetupNotice, "STATIC", "", 0},
		{idSetupProfile, "BUTTON", "Папка профиля", styleTab | styleOwnerDraw},
		{idDeviceList, "LISTBOX", "", styleTab | 0x00200151}, // WS_VSCROLL, LBS_NOTIFY, LBS_OWNERDRAWFIXED, LBS_HASSTRINGS, LBS_NOINTEGRALHEIGHT
		{idDeviceRevoke, "BUTTON", "Отозвать доступ", styleTab | styleOwnerDraw},
		{idDevicesNotice, "STATIC", "", 0},
		{idInviteName, "EDIT", "", styleTab | styleAutoHScroll},
		{idInviteTTL, "EDIT", "", styleTab | 0x2000}, // ES_NUMBER
		{idInviteCreate, "BUTTON", "Создать QR-код", styleTab | styleOwnerDraw},
		{idInviteNotice, "STATIC", "", 0},
		{idRulesDate, "EDIT", "", styleTab | styleAutoHScroll},
		{idRulesRefresh, "BUTTON", "Обновить RU", styleTab | styleOwnerDraw},
		{idRulesEnable, "BUTTON", "Включить", styleTab | styleOwnerDraw},
		{idRulesDisable, "BUTTON", "Отключить", styleTab | styleOwnerDraw},
		{idRulesList, "LISTBOX", "", styleTab | 0x00200151},
		{idRulesPackage, "EDIT", "", styleTab | styleAutoHScroll},
		{idRulesAdd, "BUTTON", "Добавить", styleTab | styleOwnerDraw},
		{idRulesRemove, "BUTTON", "Убрать", styleTab | styleOwnerDraw},
		{idRulesNotice, "STATIC", "", 0},
		{idPageScroll, "SCROLLBAR", "Прокрутка страницы", 1}, // SBS_VERT
	}
	app.focusCallback = windows.NewCallback(app.focusProc)
	for _, control := range controls {
		hwnd, _, _ := winCreateWindow.Call(0, uintptr(unsafe.Pointer(wide(control.class))), uintptr(unsafe.Pointer(wide(control.text))),
			uintptr(styleChild|control.style), 0, 0, 0, 0, app.hwnd, uintptr(control.id), 0, 0)
		if hwnd == 0 {
			return false
		}
		app.controls[control.id] = hwnd
		if control.style&styleTab != 0 {
			winSetWindowSubclass.Call(hwnd, app.focusCallback, 1, 0)
		}
	}
	winSendMessage.Call(app.controls[idVPSTarget], emSetLimitText, 253, 0)
	winSendMessage.Call(app.controls[idVPSTarget], emSetCueBanner, 1, uintptr(unsafe.Pointer(wide("SSH-алиас или user@адрес"))))
	winSendMessage.Call(app.controls[idInviteName], emSetLimitText, 128, 0)
	winSendMessage.Call(app.controls[idInviteName], emSetCueBanner, 1, uintptr(unsafe.Pointer(wide("Например, мой телефон"))))
	winSendMessage.Call(app.controls[idInviteTTL], emSetLimitText, 4, 0)
	for _, field := range []struct {
		id, limit int
		hint      string
	}{
		{idAdminSSHPort, 5, "SSH-порт"}, {idSetupVPNPort, 5, "443"}, {idServerVersion, 32, "Версия"},
		{idRulesDate, 10, "ГГГГ-ММ-ДД"}, {idRulesPackage, 255, "com.example.app"},
	} {
		winSendMessage.Call(app.controls[field.id], emSetLimitText, uintptr(field.limit), 0)
		winSendMessage.Call(app.controls[field.id], emSetCueBanner, 1, uintptr(unsafe.Pointer(wide(field.hint))))
	}
	winSendMessage.Call(app.controls[idServerOutput], emSetLimitText, 65536, 0)
	setText(app.controls[idVPSTarget], app.admin.target)
	app.showPageControls()
	app.updateFonts()
	return true
}

func (app *application) updateFonts() {
	for id, control := range app.controls {
		font := app.fonts.body
		if id == idState {
			font = app.fonts.state
		}
		winSendMessage.Call(control, wmSetFont, font, 1)
	}
}

func (app *application) px(units int) int { return (units*app.dpi + 48) / 96 }

func (app *application) clientWidth() int {
	var bounds rect
	winGetClientRect.Call(app.hwnd, uintptr(unsafe.Pointer(&bounds)))
	return (int(bounds.right) - app.scroll.width) * 96 / app.dpi
}

func (app *application) layout() {
	app.layoutScroll()
	left := sidebarWidth + mainPadding
	right := app.clientWidth() - mainPadding
	app.move(idNavConnection, 20, 94, sidebarWidth-40, 40)
	app.move(idNavAdmin, 20, 143, sidebarWidth-40, 50)
	app.move(idNavSettings, 20, 202, sidebarWidth-40, 40)
	if app.page.adminSection() != connectionPage {
		app.layoutAdminHeader(left, right)
	}
	switch app.page {
	case devicesPage, invitationPage:
		app.layoutDevices(left, right)
	case serverPage, serverSetupPage, rulesPage:
		app.layoutAdmin(left, right)
	case settingsPage:
		app.move(idAutoConnect, left+24, 110, right-left-48, 30)
		app.move(idAutoConnectNotice, left+24, 150, right-left-48, 52)
	case profilePage:
		app.move(idProfileDetailsNotice, left+24, 112, right-left-48, 24)
		app.move(idProfilePath, left+34, 178, right-left-68, 24)
		app.move(idChangeProfile, left+24, 222, 179, 38)
	default:
		app.layoutConnection(left, right)
	}
	winInvalidate.Call(app.hwnd, 0, 0)
}

func (app *application) move(id, x, y, width, height int) {
	top := app.px(y)
	if x >= sidebarWidth {
		top -= app.scroll.offset
	}
	winMoveWindow.Call(app.controls[id], uintptr(app.px(x)), uintptr(top), uintptr(app.px(max(width, 1))), uintptr(app.px(height)), 1)
}

func setText(hwnd uintptr, value string) {
	if windowText(hwnd) != value {
		winSetText.Call(hwnd, uintptr(unsafe.Pointer(wide(value))))
	}
}

func windowText(hwnd uintptr) string {
	n, _, _ := winGetTextLength.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	winGetText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

func enable(hwnd uintptr, enabled bool) {
	var value uintptr
	if enabled {
		value = 1
	}
	winEnableWindow.Call(hwnd, value)
}

func showMessage(hwnd uintptr, message string, style uintptr) {
	winMessageBox.Call(hwnd, uintptr(unsafe.Pointer(wide(message))), uintptr(unsafe.Pointer(wide("AdaptiveVPN"))), style)
}

type openFileName struct {
	size                         uint32
	owner, instance              uintptr
	filter, customFilter         *uint16
	maxCustomFilter, filterIndex uint32
	file                         *uint16
	maxFile                      uint32
	fileTitle                    *uint16
	maxFileTitle                 uint32
	initialDir, title            *uint16
	flags                        uint32
	fileOffset, extensionOffset  uint16
	defaultExt                   *uint16
	data, hook                   uintptr
	template                     *uint16
	reserved                     uintptr
	reservedFlags, flagsEx       uint32
}

func pickProfile(owner uintptr) (string, error) {
	filter, err := windows.UTF16FromString("Профиль AdaptiveVPN (*.json)\n*.json\n\n")
	if err != nil {
		return "", err
	}
	for i, unit := range filter {
		if unit == '\n' {
			filter[i] = 0
		}
	}
	path := make([]uint16, 32768)
	request := openFileName{
		owner: owner, filter: &filter[0], filterIndex: 1, file: &path[0], maxFile: uint32(len(path)),
		title: wide("Выберите профиль AdaptiveVPN"), flags: 0x80000 | 0x1000 | 0x800 | 0x8,
	}
	request.size = uint32(unsafe.Sizeof(request))
	selected, _, _ := winOpenFile.Call(uintptr(unsafe.Pointer(&request)))
	runtime.KeepAlive(request)
	if selected != 0 {
		if result := windows.UTF16ToString(path); result != "" {
			return result, nil
		}
		return "", errors.New("file picker returned an empty path")
	}
	if code, _, _ := winDialogError.Call(); code != 0 {
		return "", fmt.Errorf("open file dialog: code %d", code)
	}
	return "", nil
}
