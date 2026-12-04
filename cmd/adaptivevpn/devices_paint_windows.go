package main

import (
	"fmt"
	"time"
	"unsafe"
)

func invitationFormRight(left, right int) int {
	return left + min(247, (right-left)*2/5)
}

func (app *application) layoutDevices(left, right int) {
	if app.page == invitationPage {
		app.move(idInviteBack, right-134, 31, 134, 38)
		if app.devices.invitation != nil {
			app.move(idInviteCreate, right-303, 31, 156, 38)
			return
		}
		formRight := invitationFormRight(left, right)
		app.move(idInviteName, left+32, 162, formRight-left-64, 24)
		app.move(idInviteTTL, left+32, 251, formRight-left-64, 24)
		app.move(idInviteCreate, left+20, 303, formRight-left-40, 40)
		app.move(idInviteNotice, left+20, 361, formRight-left-40, 69)
		return
	}
	app.layoutVPSTarget(left, right, true)
	app.move(idDeviceRefresh, right-134, 135, 110, 40)
	app.move(idInviteOpen, right-126, 31, 126, 38)
	app.move(idDeviceList, left+24, 288, right-left-48, 240)
	winSendMessage.Call(app.controls[idDeviceList], lbSetItemHeight, 0, uintptr(app.px(43)))
	app.move(idDeviceRevoke, right-161, 561, 161, 40)
	app.move(idDevicesNotice, left, 566, right-left-177, 52)
}

func (app *application) paintDevices(dc uintptr, left, right, bottom int) {
	if app.page == invitationPage {
		app.paintInvitation(dc, left, right, bottom)
		return
	}
	drawText(dc, app.bounds(left, 24, right-140, 76), "Устройства", app.fonts.title, textColor, 0x24)
	app.paintVPSTarget(dc, left, right, true)
	drawShape(dc, app.bounds(left, 208, right, 544), app.px(18), surfaceColor, outlineColor, false)
	drawText(dc, app.bounds(left+24, 222, right-24, 254), "Зарегистрированные устройства", app.fonts.subhead, textColor, 0x24)
	if len(app.devices.list) == 0 {
		message := "Загрузите список с VPS."
		if app.devices.loaded {
			message = "На этом VPS пока нет зарегистрированных устройств."
		}
		drawText(dc, app.bounds(left+24, 268, right-24, 351), message, app.fonts.body, mutedColor, 0x25)
		return
	}
	row := app.bounds(left+24, 253, right-41, 287)
	app.deviceColumns(dc, row, "Устройство", "Адрес в VPN", "Состояние", mutedColor)
}

func (app *application) paintDeviceRow(item *drawItem) {
	fillRect(item.dc, item.bounds, fieldColor)
	if item.item >= uint32(len(app.devices.list)) {
		return
	}
	device := app.devices.list[item.item]
	if item.state&1 != 0 {
		fillRect(item.dc, item.bounds, activeColor)
	}
	stateColor := uintptr(mintColor)
	if device.Revoked {
		stateColor = mutedColor
	}
	app.deviceColumns(item.dc, item.bounds, device.Name, device.IPv4.String(), deviceState(device), stateColor)
	if item.state&0x10 != 0 {
		winDrawFocusRect.Call(item.dc, uintptr(unsafe.Pointer(&item.bounds)))
	}
}

func (app *application) deviceColumns(dc uintptr, row rect, name, address, state string, stateColor uintptr) {
	nameLeft, addressLeft, stateLeft := row.left+int32(app.px(12)), row.right-int32(app.px(294)), row.right-int32(app.px(158))
	const format = 0x8024 // DT_END_ELLIPSIS | DT_SINGLELINE | DT_VCENTER
	drawText(dc, rect{nameLeft, row.top, addressLeft - int32(app.px(10)), row.bottom}, name, app.fonts.body, textColor, format)
	drawText(dc, rect{addressLeft, row.top, stateLeft - int32(app.px(10)), row.bottom}, address, app.fonts.body, mutedColor, format)
	drawText(dc, rect{stateLeft, row.top, row.right - int32(app.px(8)), row.bottom}, state, app.fonts.body, stateColor, format)
}

func (app *application) paintInvitation(dc uintptr, left, right, bottom int) {
	if app.devices.invitation != nil {
		app.paintInvitationQR(dc, left, right, bottom)
		return
	}
	formRight := invitationFormRight(left, right)
	qrLeft := formRight + 16
	cardBottom := min(bottom-26, 644)
	drawText(dc, app.bounds(left, 24, right-150, 76), "Приглашение", app.fonts.title, textColor, 0x24)
	drawShape(dc, app.bounds(left, 92, formRight, 446), app.px(18), surfaceColor, outlineColor, false)
	drawText(dc, app.bounds(left+20, 105, formRight-20, 142), "Имя устройства", app.fonts.subhead, textColor, 0x24)
	drawShape(dc, app.bounds(left+20, 153, formRight-20, 193), app.px(10), fieldColor, outlineColor, false)
	drawText(dc, app.bounds(left+20, 195, formRight-20, 234), "Срок действия, мин", app.fonts.subhead, textColor, 0x24)
	drawShape(dc, app.bounds(left+20, 243, formRight-20, 283), app.px(10), fieldColor, outlineColor, false)
	drawShape(dc, app.bounds(qrLeft, 92, right, cardBottom), app.px(18), surfaceColor, outlineColor, false)
	drawText(dc, app.bounds(qrLeft+22, 107, right-22, 141), "QR для телефона", app.fonts.subhead, textColor, 0x25)
	drawText(dc, app.bounds(qrLeft+24, 154, right-24, cardBottom-24), "QR появится после создания приглашения.", app.fonts.body, mutedColor, 0x25)
}

func (app *application) paintInvitationQR(dc uintptr, left, right, bottom int) {
	invitation := app.devices.invitation
	cardBottom := bottom - 12
	drawText(dc, app.bounds(left, 24, right-315, 76), "Приглашение", app.fonts.title, textColor, 0x8024)
	drawShape(dc, app.bounds(left, 87, right, cardBottom), app.px(18), surfaceColor, outlineColor, false)
	remaining := time.Until(invitation.expiresAt)
	if remaining <= 0 {
		return
	}
	bounds := app.bounds(left+20, 102, right-20, cardBottom-36)
	modules := int(invitation.header.width)
	scale := min(int(bounds.right-bounds.left), int(bounds.bottom-bounds.top)) / modules
	if scale < 1 {
		return
	}
	size := int32(modules * scale)
	x, y := (bounds.left+bounds.right-size)/2, (bounds.top+bounds.bottom-size)/2
	gdiStretchMode.Call(dc, 3) // COLORONCOLOR preserves square QR modules.
	gdiDIB.Call(dc, uintptr(x), uintptr(y), uintptr(size), uintptr(size), 0, 0, uintptr(modules), uintptr(modules),
		uintptr(unsafe.Pointer(&invitation.pixels[0])), uintptr(unsafe.Pointer(&invitation.header)), 0, 0x00CC0020)
	seconds := int((remaining + time.Second - 1) / time.Second)
	expiry := fmt.Sprintf("%s  ·  Действует ещё %02d:%02d:%02d", invitation.name, seconds/3600, seconds/60%60, seconds%60)
	drawText(dc, app.bounds(left+18, cardBottom-35, right-18, cardBottom-4), expiry, app.fonts.body, mintColor, 0x8025)
}
