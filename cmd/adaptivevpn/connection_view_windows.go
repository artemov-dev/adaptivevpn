package main

import (
	"context"
	"errors"
	"fmt"
	"unsafe"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/transport/connectip"
	"golang.org/x/sys/windows"
)

const reconnectWarning = "IPv4-трафик может временно идти напрямую"

const (
	connectionCardBottom = 350
	profileCardTop       = 364
	profileCardBottom    = 440
	diagnosticHeight     = 151
	progressTimer        = 2
)

type connectionVisual uint8

const (
	visualOff connectionVisual = iota
	visualWorking
	visualConnected
	visualReconnect
	visualError
)

type connectionView struct {
	state, detail, warning string
	visual                 connectionVisual
}

func (view connectionView) busy() bool {
	return view.visual == visualWorking || view.visual == visualReconnect
}

func (app *application) connectionView() connectionView {
	view := connectionView{}
	if app.status.State == "reconnecting" {
		view.warning = reconnectWarning
	}
	if app.statusErr != nil {
		view.state, view.detail, view.visual = "Служба недоступна", serviceUnavailableIssue.explanation(), visualError
		if errors.Is(app.statusErr, windows.ERROR_ACCESS_DENIED) {
			view.detail = serviceAccessIssue.explanation()
		}
		return view
	}
	switch {
	case app.status.State == "connecting" || app.pendingConnection == requestConnect && !app.active():
		view.state, view.detail, view.visual = "Подключение…", "Устанавливаем VPN-соединение.", visualWorking
	case app.status.State == "connected":
		view.state, view.detail, view.visual = "VPN подключён", "Трафик идёт по правилам активного профиля.", visualConnected
	case app.status.State == "reconnecting":
		view.state, view.detail, view.visual = "Переподключение…", "Восстанавливаем VPN-соединение.", visualReconnect
	case app.status.State == "disconnecting":
		view.state, view.detail, view.visual = "Отключение…", "Служба восстанавливает настройки Windows.", visualWorking
	case app.status.State == "":
		view.state, view.detail, view.visual = "Проверяем службу…", "Получаем состояние VPN.", visualWorking
	case app.failedSession() || app.issueRequest == requestConnect:
		view.state, view.detail, view.visual = "Ошибка подключения", "VPN отключён.", visualError
	default:
		view.state, view.detail = "VPN отключён", "Профиль готов к подключению."
		if app.profile == "" {
			view.detail = "Добавьте профиль по ссылке приглашения или из файла."
		}
	}
	return view
}

func (app *application) connectionNotice(issue vpnIssue) string {
	switch {
	case app.awaitingStatus:
		return "Уточняем состояние VPN…"
	case app.pendingConnection == requestDisconnect && app.status.State != "disconnecting":
		return "Запрошено отключение VPN…"
	case issue != noVPNIssue:
		if app.issueRequest == requestDisconnect {
			return "Не удалось отключить VPN. " + issue.explanation()
		}
		return issue.explanation()
	case app.operation == idImport:
		return "Регистрируем устройство по приглашению…"
	case app.operation == idChoose:
		return "Проверяем файл профиля…"
	case app.operation == idRunDiagnostic:
		return "Проверяем связь с VPN-сервером…"
	default:
		return app.notice
	}
}

func (app *application) renderConnection() {
	view := app.connectionView()
	action, label := app.primaryAction()
	issue := app.currentIssue()
	state := app.controls[idState]
	if windowText(state) != view.state {
		setText(state, view.state)
		winNotifyEvent.Call(0x800C, state, uintptr(^uint32(3)), 0) // EVENT_OBJECT_NAMECHANGE, OBJID_CLIENT, CHILDID_SELF
	}
	setText(app.controls[idNotice], view.detail)
	setText(app.controls[idConnectionWarning], view.warning)
	setText(app.controls[idConnectionNotice], app.connectionNotice(issue))
	setText(app.controls[idConnect], label)
	enable(app.controls[idConnect], app.actionEnabled(action))
	showControl(app.controls[idCheckService], action == addProfileAction && app.statusErr != nil)
	profile := app.shownProfile()
	if profile != app.namedProfile {
		app.layout()
	}
	setText(app.controls[idProfile], app.displayName(profile))
	showControl(app.controls[idProfile], profile != "")
	showControl(app.controls[idProfileDetails], profile != "")
	enable(app.controls[idProfileDetails], app.operation == 0)
	label = "Диагностика  ▸"
	if app.diagnosticsOpen {
		label = "Диагностика  ▾"
		setText(app.controls[idDiagnosticText], app.diagnosticDetails(issue))
	}
	setText(app.controls[idDiagnostic], label)
	showControl(app.controls[idDiagnosticText], app.diagnosticsOpen)
	showControl(app.controls[idRunDiagnostic], app.diagnosticsOpen)
	enable(app.controls[idRunDiagnostic], app.operation == 0 && profile != "" && app.pendingConnection == noConnectionRequest && !app.awaitingStatus)
	app.updateConnectionAnimation(view.busy())
	winInvalidate.Call(app.hwnd, 0, 0)
}

func (app *application) diagnosticDetails(issue vpnIssue) string {
	state := "unknown"
	if app.statusErr != nil {
		state = "unavailable"
	} else if knownServiceState(app.status.State) {
		state = app.status.State
	}
	message := "Состояние службы: " + state
	if issue != noVPNIssue {
		message += "\r\n" + issue.explanation()
	}
	if app.statusErr != nil {
		issue := serviceUnavailableIssue
		if errors.Is(app.statusErr, windows.ERROR_ACCESS_DENIED) {
			issue = serviceAccessIssue
		}
		message += "\r\n" + issue.explanation()
	}
	if app.operation == idRunDiagnostic {
		message += "\r\nПроверяем связь с VPN-сервером…"
	} else if app.diagnosticMessage != "" {
		message += "\r\n" + app.diagnosticMessage
	}
	return message
}

func (app *application) diagnostic() {
	path, active := app.shownProfile(), app.active()
	app.run(idRunDiagnostic, func(ctx context.Context) operationResult {
		result := operationResult{profile: path}
		profile, err := config.LoadClient(path)
		if err != nil {
			result.message = profileIssue.explanation()
			return result
		}
		doc, _, err := connectip.CheckPolicy(ctx, profile, "", nil)
		if err != nil {
			result.message = "Проверка политики: " + classifyDiagnosticError(err).explanation()
			return result
		}
		result.message = fmt.Sprintf("Политика получена. Версия %d, IPv4-префиксов %d.", doc.Revision, len(doc.RUIPv4))
		if !active {
			session, err := connectip.Dial(ctx, profile, nil)
			if err != nil {
				result.message += "\r\nТестовая сессия: " + classifyDiagnosticError(err).explanation()
				return result
			}
			_ = session.Close()
			result.message += "\r\nТестовая VPN-сессия открылась успешно."
		}
		return result
	})
}

func classifyDiagnosticError(err error) vpnIssue {
	if issue := classifyWorkerFailure(err.Error()); issue != unknownIssue {
		return issue
	}
	return classifyVPNError(err)
}

func (app *application) diagnosticsTop() int {
	if app.shownProfile() != "" {
		return profileCardBottom + 14
	}
	return profileCardTop
}

func (app *application) layoutConnection(left, right int) {
	descriptionWidth := right - left - 48
	if right-left >= 475 {
		descriptionWidth = right - left - 226
	}
	app.move(idState, left+51, 102, descriptionWidth-18, 40)
	app.move(idNotice, left+24, 152, descriptionWidth, 58)
	app.move(idConnectionWarning, left+24, 208, descriptionWidth, 40)
	primaryWidth := min(212, right-left-214)
	app.move(idConnect, left+24, 262, primaryWidth, 40)
	app.move(idCheckService, left+36+primaryWidth, 262, 154, 40)
	app.move(idConnectionNotice, left+24, 308, right-left-48, 36)
	app.move(idProfile, left+24, profileCardTop+43, right-left-194, 24)
	app.move(idProfileDetails, right-161, profileCardTop+20, 138, 38)
	app.move(idDiagnostic, 20, 258, sidebarWidth-40, 42)
	top := app.diagnosticsTop()
	app.move(idDiagnosticText, left+34, top+20, right-left-68, 66)
	app.move(idRunDiagnostic, left+24, top+102, 160, 38)
}

func (app *application) updateConnectionAnimation(active bool) {
	if active == app.animationRunning {
		return
	}
	app.animationRunning = active
	if active {
		app.progressFrame = 0
		winSetTimer.Call(app.hwnd, progressTimer, 125, 0)
	} else {
		winKillTimer.Call(app.hwnd, progressTimer)
	}
}

func (app *application) tickConnectionAnimation() {
	app.progressFrame = (app.progressFrame + 1) % 8
	left := sidebarWidth + mainPadding
	bar := app.bounds(left+24, 250, left+156, 258)
	bar.top -= int32(app.scroll.offset)
	bar.bottom -= int32(app.scroll.offset)
	winInvalidate.Call(app.hwnd, uintptr(unsafe.Pointer(&bar)), 0)
}
