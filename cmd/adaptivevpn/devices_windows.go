package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"adaptivevpn/internal/enrollment"
	"adaptivevpn/internal/setup"
	qrcode "github.com/skip2/go-qrcode"
)

type appPage uint8

const (
	connectionPage appPage = iota
	devicesPage
	invitationPage
	serverPage
	serverSetupPage
	rulesPage
	settingsPage
	profilePage
)

const (
	lbAddString     = 0x0180
	lbReset         = 0x0184
	lbSetSelection  = 0x0186
	lbSelection     = 0x0188
	lbSetItemHeight = 0x01A0
)

type deviceView struct {
	list         []setup.RegisteredDevice
	loaded       bool
	notice       string
	invitation   *invitationQR
	inviteNotice string
}

type invitationQR struct {
	name      string
	expiresAt time.Time
	pixels    []byte
	header    dibHeader
}

func (app *application) switchPage(page appPage) {
	if app.page == page {
		return
	}
	if page != invitationPage {
		app.devices.invitation = nil
	}
	app.page = page
	app.scroll.offset, app.scroll.wheelRemainder = 0, 0
	app.showPageControls()
	app.layout()
	app.render()
	winInvalidate.Call(app.controls[idNavConnection], 0, 1)
	winInvalidate.Call(app.controls[idNavAdmin], 0, 1)
	winInvalidate.Call(app.controls[idNavDevices], 0, 1)
	winInvalidate.Call(app.controls[idNavServer], 0, 1)
	winInvalidate.Call(app.controls[idNavRules], 0, 1)
	winInvalidate.Call(app.controls[idNavSettings], 0, 1)
}

func (app *application) showPageControls() {
	for _, id := range []int{idConnect, idDiagnostic, idState, idNotice, idProfile, idProfileDetails, idConnectionWarning, idConnectionNotice, idCheckService, idDiagnosticText, idRunDiagnostic} {
		showControl(app.controls[id], app.page == connectionPage)
	}
	for _, id := range []int{idAutoConnect, idAutoConnectNotice} {
		showControl(app.controls[id], app.page == settingsPage)
	}
	for _, id := range []int{idProfilePath, idChangeProfile, idProfileDetailsNotice} {
		showControl(app.controls[id], app.page == profilePage)
	}
	for id := idDeviceRefresh; id <= idDevicesNotice; id++ {
		showControl(app.controls[id], app.page == devicesPage && (id != idDeviceList || len(app.devices.list) != 0))
	}
	for id := idInviteBack; id <= idInviteNotice; id++ {
		formField := id == idInviteName || id == idInviteTTL || id == idInviteNotice
		showControl(app.controls[id], app.page == invitationPage && (!formField || app.devices.invitation == nil))
	}
	app.showAdminControls()
}

func showControl(hwnd uintptr, visible bool) {
	var command uintptr
	if visible {
		command = 5 // SW_SHOW
	}
	winShowWindow.Call(hwnd, command)
}

func (app *application) refreshDevices() {
	opts, ok := app.admin.options()
	if !ok {
		return
	}
	app.devices.notice = ""
	app.run(idDeviceRefresh, func(ctx context.Context) operationResult {
		list, err := setup.ListRegisteredDevices(ctx, opts)
		return operationResult{devices: list, err: err}
	})
}

func (app *application) selectedDevice() (setup.RegisteredDevice, bool) {
	index, _, _ := winSendMessage.Call(app.controls[idDeviceList], lbSelection, 0, 0)
	if index >= uintptr(len(app.devices.list)) {
		return setup.RegisteredDevice{}, false
	}
	return app.devices.list[index], true
}

func (app *application) setDeviceList(list []setup.RegisteredDevice, selected string) {
	app.devices.list = list
	hwnd := app.controls[idDeviceList]
	winSendMessage.Call(hwnd, lbReset, 0, 0)
	for index, device := range list {
		label := device.Name + ", " + device.IPv4.String() + ", " + deviceState(device)
		winSendMessage.Call(hwnd, lbAddString, 0, uintptr(unsafe.Pointer(wide(label))))
		if device.ID == selected {
			winSendMessage.Call(hwnd, lbSetSelection, uintptr(index), 0)
		}
	}
	showControl(hwnd, app.page == devicesPage && len(list) != 0)
	winInvalidate.Call(app.hwnd, 0, 0)
}

func deviceState(device setup.RegisteredDevice) string {
	if device.Revoked {
		return "Доступ отозван"
	}
	return "Зарегистрировано"
}

func (app *application) revokeDevice() {
	device, selected := app.selectedDevice()
	opts, ok := app.admin.options()
	if !selected || device.Revoked || !ok || !app.devices.loaded {
		return
	}
	action := fmt.Sprintf("Отозвать доступ устройства «%s» (%s)?", device.Name, device.IPv4)
	if !app.confirmAdmin(opts, action, "Если VPN на этом устройстве подключён, его сеанс завершится.") {
		return
	}
	app.devices.notice = ""
	app.run(idDeviceRevoke, func(ctx context.Context) operationResult {
		err := setup.ManageDevices(ctx, opts, "revoke", device.ID, nil, io.Discard, io.Discard)
		return operationResult{revokedID: device.ID, err: err}
	})
}

func (app *application) openInvitation() {
	if !app.admin.canConnect() {
		return
	}
	app.resetInvitationForm()
	app.devices.invitation = nil
	app.devices.inviteNotice = ""
	app.switchPage(invitationPage)
	winSetFocus.Call(app.controls[idInviteName])
}

func (app *application) resetInvitationForm() {
	setText(app.controls[idInviteName], "")
	setText(app.controls[idInviteTTL], strconv.Itoa(int(enrollment.DefaultTTL/time.Minute)))
}

var errInvitationQR = errors.New("the invitation does not fit in a QR code")

func (app *application) createInvitation() {
	name := strings.TrimSpace(windowText(app.controls[idInviteName]))
	if !enrollment.ValidName(name) {
		app.devices.inviteNotice = "Укажите короткое имя устройства."
		app.renderDevices()
		return
	}
	minutes, err := strconv.Atoi(strings.TrimSpace(windowText(app.controls[idInviteTTL])))
	if err != nil || minutes < 1 || minutes > int(enrollment.MaxTTL/time.Minute) {
		app.devices.inviteNotice = "Укажите срок от 1 до 1440 минут."
		app.renderDevices()
		return
	}
	opts, ok := app.admin.options()
	if !ok {
		return
	}
	ttl := time.Duration(minutes) * time.Minute
	app.devices.inviteNotice = ""
	app.devices.invitation = nil
	winInvalidate.Call(app.hwnd, 0, 0)
	app.run(idInviteCreate, func(ctx context.Context) operationResult {
		link, expiresAt, err := setup.IssueInvitation(ctx, opts, name, ttl)
		if err != nil {
			return operationResult{err: err}
		}
		code, err := qrcode.New(link, qrcode.Low)
		if err != nil {
			return operationResult{err: errInvitationQR}
		}
		if !time.Now().Before(expiresAt) {
			return operationResult{err: errors.New("the invitation expired before it could be displayed")}
		}
		return operationResult{invitation: prepareInvitationQR(name, expiresAt, code.Bitmap())}
	})
}

func prepareInvitationQR(name string, expiresAt time.Time, modules [][]bool) *invitationQR {
	size := len(modules)
	pixels := make([]byte, size*size*4)
	for row, line := range modules {
		for column, black := range line {
			if !black {
				i := 4 * (row*size + column)
				pixels[i], pixels[i+1], pixels[i+2] = 255, 255, 255
			}
		}
	}
	return &invitationQR{
		name: name, expiresAt: expiresAt, pixels: pixels,
		header: dibHeader{size: 40, width: int32(size), height: -int32(size), planes: 1, bitCount: 32},
	}
}

func (app *application) finishDeviceOperation(operation int, result operationResult) {
	if result.err != nil {
		if operation == idInviteCreate {
			app.devices.inviteNotice = "Не удалось создать приглашение. Проверьте SSH и регистрацию на VPS."
			if errors.Is(result.err, errInvitationQR) {
				app.devices.inviteNotice = "Ссылка оказалась слишком длинной для QR-кода."
			}
		} else {
			app.devices.loaded = false
			app.setDeviceList(nil, "")
			app.devices.notice = "Команда не выполнена. Проверьте SSH-ключ и права на VPS."
			if operation == idDeviceRevoke {
				app.devices.notice = "Результат отзыва неизвестен. Обновите список устройств."
			}
		}
		return
	}
	switch operation {
	case idDeviceRefresh:
		previous, _ := app.selectedDevice()
		app.devices.loaded = true
		app.setDeviceList(result.devices, previous.ID)
	case idDeviceRevoke:
		for index := range app.devices.list {
			if app.devices.list[index].ID == result.revokedID {
				app.devices.list[index].Revoked = true
			}
		}
		app.setDeviceList(app.devices.list, result.revokedID)
		app.devices.notice = "Доступ отозван."
	case idInviteCreate:
		app.devices.invitation = result.invitation
		app.devices.inviteNotice = ""
		app.showPageControls()
		app.layout()
	}
}

func (app *application) renderDevices() {
	idle := app.operation == 0
	targetSet := app.admin.canConnect()
	if app.page == invitationPage {
		label := "Создать QR-код"
		if app.devices.invitation != nil {
			label = "Новое приглашение"
		}
		setText(app.controls[idInviteCreate], label)
		notice := app.devices.inviteNotice
		if app.operation == idInviteCreate {
			notice = "Создаём приглашение на сервере…"
		} else if notice == "" {
			notice = "Откройте QR-сканер в AdaptiveVPN на телефоне."
		}
		setText(app.controls[idInviteNotice], notice)
		enable(app.controls[idInviteBack], idle)
		enable(app.controls[idInviteName], idle)
		enable(app.controls[idInviteTTL], idle)
		enable(app.controls[idInviteCreate], idle && targetSet)
		return
	}
	notice := app.devices.notice
	switch app.operation {
	case idDeviceRefresh:
		notice = "Загружаем устройства…"
	case idDeviceRevoke:
		notice = "Отзываем доступ устройства…"
	default:
		if notice == "" && !targetSet {
			notice = app.admin.targetHint()
		}
	}
	setText(app.controls[idDevicesNotice], notice)
	enable(app.controls[idDeviceRefresh], idle && targetSet)
	enable(app.controls[idInviteOpen], idle && targetSet)
	enable(app.controls[idDeviceList], idle)
	device, selected := app.selectedDevice()
	enable(app.controls[idDeviceRevoke], idle && app.devices.loaded && selected && !device.Revoked)
}

func (app *application) updateInvitationClock() {
	if app.page != invitationPage || app.devices.invitation == nil {
		return
	}
	if !time.Now().Before(app.devices.invitation.expiresAt) {
		app.clearInvitation("Срок действия истёк. Создайте новое приглашение.")
		return
	}
	winInvalidate.Call(app.hwnd, 0, 0)
}

func (app *application) clearInvitation(notice string) {
	app.devices.invitation = nil
	app.devices.inviteNotice = notice
	app.showPageControls()
	app.layout()
	app.renderDevices()
}
