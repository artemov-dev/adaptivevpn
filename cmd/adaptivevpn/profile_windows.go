package main

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/vpncontrol"
	"adaptivevpn/internal/windialog"
	"golang.org/x/sys/windows"
)

const (
	wmInitDialog        = 0x0110
	dialogOK            = 1
	dialogCancel        = 2
	activeProfileNotice = "Отключите VPN, чтобы сменить профиль."
)

var (
	winDialogBox  = user32.NewProc("DialogBoxIndirectParamW")
	winEndDialog  = user32.NewProc("EndDialog")
	winGetDlgItem = user32.NewProc("GetDlgItem")
)

func (app *application) shownProfile() string {
	if app.active() && app.status.Profile != "" {
		return app.status.Profile
	}
	return app.profile
}

func (app *application) displayName(path string) string {
	if path != app.namedProfile {
		app.namedProfile = path
		app.profileName = profileDisplayName(path)
	}
	return app.profileName
}

func profileDisplayName(path string) string {
	if path == "" {
		return ""
	}
	file := filepath.Base(path)
	if !strings.EqualFold(file, "client.json") {
		if name := strings.TrimSuffix(file, filepath.Ext(file)); name != "" {
			return name
		}
		return file
	}
	dir := filepath.Dir(path)
	name := filepath.Base(dir)
	if digest, ok := strings.CutPrefix(name, "invite-"); ok && len(digest) == 64 {
		if _, err := hex.DecodeString(digest); err == nil {
			if profile, err := config.LoadClient(path); err == nil {
				return profile.Endpoint.Hostname()
			}
			return "Профиль AdaptiveVPN"
		}
	}
	if name == "." || dir == filepath.VolumeName(dir)+string(filepath.Separator) {
		return "Профиль AdaptiveVPN"
	}
	return name
}

func (app *application) renderProfileDetails() {
	path := app.shownProfile()
	setText(app.controls[idProfilePath], path)
	notice := app.displayName(path)
	if app.active() {
		notice = activeProfileNotice
	}
	setText(app.controls[idProfileDetailsNotice], notice)
	enable(app.controls[idChangeProfile], app.operation == 0 && app.canChangeProfile())
}

func profileDialogTemplate() []byte {
	return windialog.Template("Добавить профиль", 282, 151, []windialog.Item{
		{ID: 0xffff, Class: windialog.Static, X: 12, Y: 12, Width: 258, Height: 10, Text: "Ссылка &приглашения"},
		{ID: idInvitation, Class: windialog.Edit, Extended: windialog.EditEdge, Style: windialog.TabStop | windialog.AutoScroll, X: 12, Y: 25, Width: 258, Height: 15},
		{ID: idPaste, Class: windialog.Button, Style: windialog.TabStop, X: 12, Y: 46, Width: 67, Height: 16, Text: "Вставить"},
		{ID: idImport, Class: windialog.Button, Style: windialog.TabStop | 1, X: 84, Y: 46, Width: 98, Height: 16, Text: "Принять приглашение"},
		{ID: idChoose, Class: windialog.Button, Style: windialog.TabStop, X: 12, Y: 72, Width: 110, Height: 16, Text: "Выбрать &файл client.json…"},
		{ID: idImportNotice, Class: windialog.Static, X: 12, Y: 94, Width: 258, Height: 29},
		{ID: dialogCancel, Class: windialog.Button, Style: windialog.TabStop, X: 201, Y: 125, Width: 69, Height: 16, Text: "Отмена"},
	})
}

func (app *application) openProfileDialog() {
	if !app.canChangeProfile() || app.profileDialog != 0 {
		return
	}
	var module windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &module); err != nil {
		showMessage(app.hwnd, "Не удалось открыть окно добавления профиля.", messageError)
		return
	}
	if app.profileDialogCallback == 0 {
		app.profileDialogCallback = windows.NewCallback(app.profileDialogProc)
	}
	app.profileImportNotice = ""
	template := profileDialogTemplate()
	focus, _, _ := winGetFocus.Call()
	result, _, _ := winDialogBox.Call(uintptr(module), uintptr(unsafe.Pointer(&template[0])), app.hwnd, app.profileDialogCallback, 0)
	runtime.KeepAlive(template)
	app.profileDialog = 0
	switch result {
	case dialogOK:
		app.switchPage(connectionPage)
		winSetFocus.Call(app.controls[idConnect])
	case ^uintptr(0):
		showMessage(app.hwnd, "Не удалось открыть окно добавления профиля.", messageError)
	default:
		if app.canFocus(focus) {
			winSetFocus.Call(focus)
		}
	}
}

func (app *application) profileDialogProc(hwnd, message, wParam, _ uintptr) uintptr {
	switch message {
	case wmInitDialog:
		app.profileDialog = hwnd
		applyWindowTheme(hwnd, app.colors)
		winSendMessage.Call(hwnd, wmChangeUIState, 0x00010002, 0) // UIS_CLEAR, UISF_HIDEFOCUS
		edit := app.profileDialogControl(idInvitation)
		winSendMessage.Call(edit, emSetLimitText, enrollment.MaxLinkLength, 0)
		app.renderProfileDialog()
		winSetFocus.Call(edit)
		return 0
	case wmEditColor:
		return app.editColors(wParam)
	case wmStaticColor, 0x0136: // WM_CTLCOLORDLG
		gdiTextColor.Call(wParam, app.colors.text)
		gdiBgColor.Call(wParam, app.colors.surface)
		return app.brushes.surface
	case wmClose:
		if app.operation == 0 {
			winEndDialog.Call(hwnd, 0)
		}
		return 1
	case wmCommand:
		if uint16(wParam>>16) != 0 || app.operation != 0 {
			return 0
		}
		id := int(uint16(wParam))
		if id == dialogCancel {
			winEndDialog.Call(hwnd, 0)
			return 1
		}
		if !app.canChangeProfile() {
			return 0
		}
		switch id {
		case idChoose:
			app.chooseProfile()
		case idPaste:
			edit := app.profileDialogControl(idInvitation)
			winSendMessage.Call(edit, emSetSel, 0, ^uintptr(0))
			winSendMessage.Call(edit, wmPaste, 0, 0)
			winSetFocus.Call(edit)
		case dialogOK, idImport:
			app.importInvitation()
		default:
			return 0
		}
		return 1
	}
	return 0
}

func (app *application) profileDialogControl(id int) uintptr {
	hwnd, _, _ := winGetDlgItem.Call(app.profileDialog, uintptr(id))
	return hwnd
}

func (app *application) renderProfileDialog() {
	if app.profileDialog == 0 {
		return
	}
	idle := app.operation == 0
	for _, id := range []int{idInvitation, idPaste, idImport, idChoose} {
		enable(app.profileDialogControl(id), idle && app.canChangeProfile())
	}
	enable(app.profileDialogControl(dialogCancel), idle)
	notice := app.profileImportNotice
	if app.active() {
		notice = activeProfileNotice
	}
	setText(app.profileDialogControl(idImportNotice), notice)
}

func (app *application) chooseProfile() {
	path, err := pickProfile(app.profileDialog)
	if err != nil {
		app.profileImportNotice = "Не удалось открыть окно выбора файла."
		app.renderProfileDialog()
		return
	}
	if path == "" || !app.canChangeProfile() {
		return
	}
	app.profileImportNotice = "Проверяем файл профиля…"
	app.run(idChoose, func(context.Context) operationResult { return selectProfile(path) })
}

func selectProfile(path string) operationResult {
	if _, err := config.LoadClient(path); err != nil {
		return operationResult{message: "Не удалось прочитать профиль. Проверьте файл и связанные с ним сертификаты и ключ.", err: err}
	}
	if err := vpncontrol.SaveProfile(path, false); err != nil {
		return operationResult{message: "Не удалось сохранить выбор профиля.", err: err}
	}
	return operationResult{profile: path}
}

func (app *application) importInvitation() {
	edit := app.profileDialogControl(idInvitation)
	link := strings.TrimSpace(windowText(edit))
	if link == "" {
		app.profileImportNotice = "Вставьте ссылку приглашения AdaptiveVPN."
		app.renderProfileDialog()
		winSetFocus.Call(edit)
		return
	}
	app.profileImportNotice = "Регистрируем устройство по приглашению…"
	app.run(idImport, func(ctx context.Context) operationResult {
		path, err := vpncontrol.ImportProfile(ctx, link)
		if err != nil {
			// An enrollment error may contain the invitation URL.
			message := "Не удалось принять приглашение. Проверьте сеть и срок действия ссылки."
			if errors.Is(err, enrollment.ErrInvalidInvitation) {
				message = "Ссылка приглашения недействительна. Вставьте полную ссылку AdaptiveVPN."
			}
			return operationResult{message: message, err: err}
		}
		return selectProfile(path)
	})
}

func (app *application) finishProfileImport(operation int, result operationResult) {
	if result.err != nil {
		app.profileImportNotice = result.message
		app.renderProfileDialog()
		focus := idChoose
		if operation == idImport {
			focus = idInvitation
		}
		winSetFocus.Call(app.profileDialogControl(focus))
		return
	}
	app.profile = result.profile
	app.namedProfile = ""
	app.statusGeneration++
	app.ignoredFailure = app.status
	app.connectionIssue, app.issueRequest = noVPNIssue, noConnectionRequest
	app.notice, app.diagnosticMessage = "", ""
	hwnd := app.profileDialog
	app.profileDialog = 0
	winEndDialog.Call(hwnd, dialogOK)
}
