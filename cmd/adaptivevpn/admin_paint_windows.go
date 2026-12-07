package main

import "fmt"

func targetBoxes(right int, hasAction bool) (int, int) {
	edge := right - 24
	if hasAction {
		edge -= 120
	}
	return edge - 105, edge
}

func (app *application) adminHeaderHasAction() bool {
	return app.page == serverPage || app.page == devicesPage || app.page == rulesPage
}

func (app *application) layoutAdminHeader(left, right int) {
	width := right - left - 16
	serverWidth, devicesWidth := width/4, width*2/5
	app.move(idNavServer, left, 72, serverWidth, 36)
	app.move(idNavDevices, left+serverWidth+8, 72, devicesWidth, 36)
	app.move(idNavRules, left+serverWidth+devicesWidth+16, 72, width-serverWidth-devicesWidth, 36)
	portLeft, portRight := targetBoxes(right, app.adminHeaderHasAction())
	app.move(idAdminTargetSummary, left+24, 123, right-left-48, 23)
	app.move(idVPSTarget, left+36, 157, portLeft-left-56, 24)
	app.move(idAdminSSHPort, portLeft+10, 157, portRight-portLeft-20, 24)
}

func (app *application) paintAdminHeader(dc uintptr, left, right int) {
	drawText(dc, app.bounds(left, 15, right-158, 66), "Управление сервером", app.fonts.title, app.colors.text, 0x8024)
	portLeft, portRight := targetBoxes(right, app.adminHeaderHasAction())
	drawShape(dc, app.bounds(left, 116, right, 197), app.px(18), app.colors.surface, app.colors.outline, false)
	app.paintField(dc, left+24, 150, portLeft-10, 187)
	app.paintField(dc, portLeft, 150, portRight, 187)
}

func (app *application) paintField(dc uintptr, left, top, right, bottom int) {
	drawShape(dc, app.bounds(left, top, right, bottom), app.px(10), app.colors.field, app.colors.outline, false)
}

func serverUpdateWidths(left, right int) (version, update int) {
	available := right - left - 68
	return min(111, available/4), min(143, available/3)
}

func (app *application) layoutAdmin(left, right int) {
	switch app.page {
	case serverPage:
		app.move(idSetupOpen, right-150, 24, 150, 38)
		app.move(idServerStatus, right-134, 150, 110, 37)
		// Both rows fit the minimum window width without overlapping the VPS status field.
		for index, control := range []int{idServerStart, idServerStop, idServerRestart, idServerLogs} {
			width := (right - left - 69) / 4
			app.move(control, left+24+index*(width+7), 239, width, 38)
		}
		versionWidth, updateWidth := serverUpdateWidths(left, right)
		updateLeft := left + 34 + versionWidth
		inviteLeft := updateLeft + updateWidth + 10
		app.move(idServerVersion, left+36, 335, versionWidth-24, 24)
		app.move(idServerUpdate, updateLeft, 327, updateWidth, 40)
		app.move(idServerInvites, inviteLeft, 327, min(187, right-24-inviteLeft), 40)
		app.move(idServerOutput, left+34, 431, right-left-68, 96)
		app.move(idServerNotice, left, 562, right-left-162, 46)
		app.move(idServerUninstall, right-153, 557, 153, 40)
	case serverSetupPage:
		app.move(idSetupBack, right-124, 24, 124, 38)
		app.move(idSetupVPNPort, left+36, 270, 110, 24)
		app.move(idSetupStart, left+180, 261, 161, 41)
		app.move(idSetupNotice, left+24, 345, right-left-48, 65)
		app.move(idSetupProfile, left+24, 418, 150, 39)
	case rulesPage:
		app.move(idRulesStatus, right-134, 150, 110, 37)
		app.move(idRulesDate, left+35, 260, 145, 23)
		app.move(idRulesRefresh, left+198, 250, 124, 39)
		app.move(idRulesEnable, right-208, 310, 87, 36)
		app.move(idRulesDisable, right-113, 310, 89, 36)
		app.move(idRulesList, left+24, 410, right-left-48, 100)
		winSendMessage.Call(app.controls[idRulesList], lbSetItemHeight, 0, uintptr(app.px(31)))
		app.move(idRulesPackage, left+35, 529, right-left-239, 23)
		app.move(idRulesAdd, right-200, 520, 83, 38)
		app.move(idRulesRemove, right-107, 520, 83, 38)
		app.move(idRulesNotice, left, 588, right-left, 44)
	}
}

func (app *application) paintAdmin(dc uintptr, left, right int) {
	switch app.page {
	case serverPage:
		drawShape(dc, app.bounds(left, 205, right, 291), app.px(18), app.colors.surface, app.colors.outline, false)
		drawText(dc, app.bounds(left+24, 209, right-24, 237), "Управление", app.fonts.subhead, app.colors.text, 0x24)
		drawShape(dc, app.bounds(left, 301, right, 382), app.px(18), app.colors.surface, app.colors.outline, false)
		versionWidth, _ := serverUpdateWidths(left, right)
		app.paintField(dc, left+24, 327, left+24+versionWidth, 367)
		drawShape(dc, app.bounds(left, 393, right, 543), app.px(18), app.colors.surface, app.colors.outline, false)
		drawText(dc, app.bounds(left+24, 396, right-24, 426), "Вывод сервера", app.fonts.subhead, app.colors.text, 0x24)
		app.paintField(dc, left+24, 426, right-24, 533)
	case serverSetupPage:
		drawShape(dc, app.bounds(left, 205, right, 479), app.px(18), app.colors.surface, app.colors.outline, false)
		drawText(dc, app.bounds(left+24, 220, right-24, 258), "UDP-порт VPN", app.fonts.subhead, app.colors.text, 0x24)
		app.paintField(dc, left+24, 261, left+156, 302)
		drawText(dc, app.bounds(left+24, 311, right-24, 339), "Профиль сохранится в каталоге текущего пользователя Windows.", app.fonts.body, app.colors.muted, 0x8024)
	case rulesPage:
		drawShape(dc, app.bounds(left, 205, right, 358), app.px(18), app.colors.surface, app.colors.outline, false)
		summary := "Подсети RU"
		if doc := app.admin.rules; doc.Revision != 0 {
			summary = fmt.Sprintf("Подсети RU  ·  версия %d  ·  %s  ·  %d префиксов", doc.Revision, doc.RUDate, len(doc.RUIPv4))
		}
		drawText(dc, app.bounds(left+24, 211, right-24, 246), summary, app.fonts.subhead, app.colors.text, 0x8024)
		app.paintField(dc, left+24, 250, left+186, 289)
		timerLabel := "Ежедневное обновление"
		switch app.admin.timer {
		case "enabled":
			timerLabel += " включено"
		case "disabled":
			timerLabel += " выключено"
		case "unavailable":
			timerLabel = "Для ежедневного обновления нужен systemd"
		}
		drawText(dc, app.bounds(left+24, 307, right-218, 350), timerLabel, app.fonts.body, app.colors.muted, 0x10)
		drawShape(dc, app.bounds(left, 371, right, 569), app.px(18), app.colors.surface, app.colors.outline, false)
		drawText(dc, app.bounds(left+24, 375, right-24, 407), "Исключения Android", app.fonts.subhead, app.colors.text, 0x24)
		if app.admin.rules.Revision != 0 && len(app.admin.rules.ExcludedApps) == 0 {
			drawText(dc, app.bounds(left+24, 412, right-24, 502), "Нет серверных исключений.", app.fonts.body, app.colors.muted, 0x25)
		}
		app.paintField(dc, left+24, 520, right-211, 558)
	}
}

func (app *application) paintRuleRow(item *drawItem) {
	bg, fg := app.colors.field, app.colors.text
	if item.state&1 != 0 {
		bg, fg = app.colors.active, app.colors.activeText
	}
	fillRect(item.dc, item.bounds, bg)
	if item.item >= uint32(len(app.admin.rules.ExcludedApps)) {
		return
	}
	bounds := item.bounds
	bounds.left += int32(app.px(12))
	drawText(item.dc, bounds, app.admin.rules.ExcludedApps[item.item], app.fonts.body, fg, 0x8024)
	if item.state&0x10 != 0 {
		app.drawFocus(item.dc, item.bounds)
	}
}
