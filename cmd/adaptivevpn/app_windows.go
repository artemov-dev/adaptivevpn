package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"adaptivevpn/internal/config"
	"adaptivevpn/internal/setup"
	"adaptivevpn/internal/transport/connectip"
	"adaptivevpn/internal/vpncontrol"
	"golang.org/x/sys/windows"
)

const (
	idConnect = 100 + iota
	idChoose
	idPaste
	idInvitation
	idImport
	idAutoConnect
	idDiagnostic
	idState
	idNotice
	idProfile
	idNavConnection
	idNavDevices
	idVPSTarget
	idDeviceRefresh
	idInviteOpen
	idDeviceList
	idDeviceRevoke
	idDevicesNotice
	idInviteBack
	idInviteName
	idInviteTTL
	idInviteCreate
	idInviteNotice
	idNavServer
	idNavRules
	idAdminSSHPort
	idServerStatus
	idServerLogs
	idServerStart
	idServerStop
	idServerRestart
	idServerVersion
	idServerUpdate
	idServerInvites
	idServerUninstall
	idServerOutput
	idServerNotice
	idSetupOpen
	idSetupBack
	idSetupVPNPort
	idSetupStart
	idSetupProfile
	idSetupNotice
	idRulesStatus
	idRulesDate
	idRulesRefresh
	idRulesEnable
	idRulesDisable
	idRulesList
	idRulesPackage
	idRulesAdd
	idRulesRemove
	idRulesNotice
)

type operationResult struct {
	generation int
	reply      *vpncontrol.Reply
	profile    string
	message    string
	devices    []setup.RegisteredDevice
	invitation *invitationQR
	revokedID  string
	admin      adminResult
	err        error
}

type application struct {
	hwnd        uintptr
	controls    map[int]uintptr
	fonts       windowFonts
	dpi         int
	profile     string
	status      vpncontrol.Reply
	statusErr   error
	notice      string
	operation   int
	generation  int
	polling     bool
	autoConnect bool
	startupErr  error
	results     chan operationResult
	statuses    chan operationResult
	page        appPage
	devices     deviceView
	admin       adminView
}

func main() {
	log.SetOutput(io.Discard)
	if len(os.Args) == 2 && os.Args[1] == autoConnectFlag {
		if connectAtLogon() != nil {
			os.Exit(1)
		}
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	app := &application{
		controls: make(map[int]uintptr),
		results:  make(chan operationResult, 1),
		statuses: make(chan operationResult, 1),
	}
	var err error
	app.profile, err = vpncontrol.SelectedProfile()
	if err != nil {
		app.notice = "Не удалось прочитать выбранный профиль. Выберите файл заново."
	}
	app.autoConnect, app.startupErr = autoConnectEnabled()
	app.admin.target, err = setup.DefaultTarget()
	if err != nil {
		app.admin.notice = "Не удалось прочитать сохранённый VPS. Укажите адрес вручную."
	}
	if err := app.show(); err != nil {
		showMessage(0, "Не удалось открыть окно AdaptiveVPN.", messageError)
		os.Exit(1)
	}
}

func (app *application) refreshStatus() {
	if app.polling || app.operation != 0 {
		return
	}
	app.polling = true
	hwnd := app.hwnd
	generation := app.generation
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		reply, err := vpncontrol.Call(ctx, vpncontrol.Request{Action: "status"})
		app.statuses <- operationResult{generation: generation, reply: &reply, err: err}
		winPostMessage.Call(hwnd, wmStatus, 0, 0)
	}()
}

func (app *application) run(operation int, work func(context.Context) operationResult) {
	app.generation++
	app.operation = operation
	app.notice = ""
	app.render()
	hwnd := app.hwnd
	go func() {
		timeout := time.Minute
		if operation >= idServerStatus {
			timeout = 5 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		app.results <- work(ctx)
		winPostMessage.Call(hwnd, wmOperation, 0, 0)
	}()
}

func (app *application) finishOperation(result operationResult) {
	operation := app.operation
	app.operation = 0
	switch operation {
	case idDeviceRefresh, idDeviceRevoke, idInviteCreate:
		app.finishDeviceOperation(operation, result)
		app.render()
		app.refreshStatus()
		return
	}
	if operation >= idServerStatus {
		app.finishAdminOperation(operation, result.admin)
		app.render()
		app.refreshStatus()
		return
	}
	if result.reply != nil {
		app.status = *result.reply
	}
	if result.profile != "" {
		app.profile = result.profile
	}
	if result.err != nil {
		app.notice = result.message
		if operation != idImport && result.err.Error() != "" {
			app.notice += " " + result.err.Error()
		}
		if operation == idImport || operation == idDiagnostic {
			showMessage(app.hwnd, app.notice, messageError)
		}
	} else {
		app.notice = result.message
		if operation == idImport {
			setText(app.controls[idInvitation], "")
		}
		if operation == idDiagnostic {
			showMessage(app.hwnd, result.message, messageInfo)
		}
	}
	app.render()
	app.refreshStatus()
}

func (app *application) command(id int) {
	if app.operation != 0 {
		return
	}
	switch id {
	case idNavConnection:
		app.switchPage(connectionPage)
	case idNavDevices, idInviteBack:
		previous := app.page
		app.switchPage(devicesPage)
		if app.admin.canConnect() && (!app.devices.loaded || previous == invitationPage) {
			app.refreshDevices()
		}
	case idDeviceRefresh:
		app.refreshDevices()
	case idDeviceRevoke:
		app.revokeDevice()
	case idInviteOpen:
		app.openInvitation()
	case idInviteCreate:
		if app.devices.invitation == nil {
			app.createInvitation()
		} else {
			app.clearInvitation("")
			winSetFocus.Call(app.controls[idInviteName])
		}
	case idNavServer, idNavRules, idSetupOpen, idSetupBack, idSetupStart, idSetupProfile,
		idServerStatus, idServerLogs, idServerStart, idServerStop, idServerRestart, idServerUpdate, idServerInvites, idServerUninstall,
		idRulesStatus, idRulesRefresh, idRulesEnable, idRulesDisable, idRulesAdd, idRulesRemove:
		app.adminCommand(id)
	case idConnect:
		if app.statusErr != nil {
			app.refreshStatus()
			return
		}
		profile := app.profile
		if app.active() {
			app.run(idConnect, func(ctx context.Context) operationResult {
				reply, err := vpncontrol.Call(ctx, vpncontrol.Request{Action: "disconnect"})
				return connectionResult(reply, err, "Не удалось отключить VPN.")
			})
		} else if profile != "" {
			app.run(idConnect, func(ctx context.Context) operationResult {
				reply, err := vpncontrol.Connect(ctx, profile)
				return connectionResult(reply, err, "Не удалось подключить VPN.")
			})
		}
	case idChoose:
		if !app.active() {
			app.chooseProfile()
		}
	case idPaste:
		edit := app.controls[idInvitation]
		winSendMessage.Call(edit, emSetSel, 0, ^uintptr(0))
		winSendMessage.Call(edit, wmPaste, 0, 0)
		winSetFocus.Call(edit)
	case idImport:
		if !app.active() {
			app.importInvitation()
		}
	case idAutoConnect:
		if app.profile != "" {
			app.toggleAutoConnect()
		}
	case idDiagnostic:
		if app.profile != "" {
			app.diagnostic()
		}
	}
}

func connectionResult(reply vpncontrol.Reply, err error, message string) operationResult {
	result := operationResult{err: err}
	if reply.State != "" {
		result.reply = &reply
	}
	if result.err == nil && reply.Failure != "" {
		result.err = errors.New(reply.Failure)
	}
	if result.err != nil {
		result.message = message
	}
	return result
}

func (app *application) chooseProfile() {
	path, err := pickProfile(app.hwnd)
	if err != nil {
		showMessage(app.hwnd, "Не удалось открыть окно выбора файла.", messageError)
		return
	}
	if path == "" {
		return
	}
	app.run(idChoose, func(context.Context) operationResult { return selectProfile(path) })
}

func selectProfile(path string) operationResult {
	if _, err := config.LoadClient(path); err != nil {
		return operationResult{message: "Не удалось прочитать профиль.", err: err}
	}
	if err := vpncontrol.SaveProfile(path, false); err != nil {
		return operationResult{message: "Не удалось сохранить выбор профиля.", err: err}
	}
	return operationResult{profile: path, message: "Профиль выбран. Можно подключиться."}
}

func (app *application) importInvitation() {
	link := strings.TrimSpace(windowText(app.controls[idInvitation]))
	if !strings.HasPrefix(link, "adaptivevpn://invite#") {
		showMessage(app.hwnd, "Вставьте ссылку приглашения AdaptiveVPN.", messageInfo)
		return
	}
	app.run(idImport, func(ctx context.Context) operationResult {
		path, err := vpncontrol.ImportProfile(ctx, link)
		if err != nil {
			// An error from the enrollment path may include the invitation URL.
			return operationResult{message: "Не удалось принять приглашение. Проверьте сеть и срок действия ссылки.", err: err}
		}
		result := selectProfile(path)
		if result.err == nil {
			result.message = "Профиль добавлен. Можно подключиться."
		}
		return result
	})
}

func (app *application) toggleAutoConnect() {
	enabled := !app.autoConnect
	if err := setAutoConnect(enabled); err != nil {
		showMessage(app.hwnd, "Не удалось изменить настройку автоподключения. "+err.Error(), messageError)
		return
	}
	app.autoConnect, app.startupErr = enabled, nil
	app.render()
}

func (app *application) diagnostic() {
	path, active := app.profile, app.active()
	if active && app.status.Profile != "" {
		path = app.status.Profile
	}
	app.run(idDiagnostic, func(ctx context.Context) operationResult {
		result := operationResult{message: "Проверка соединения не прошла."}
		profile, err := config.LoadClient(path)
		if err != nil {
			result.err = err
			return result
		}
		doc, _, err := connectip.CheckPolicy(ctx, profile, "", nil)
		if err != nil {
			result.err = err
			return result
		}
		result.message = fmt.Sprintf("Политика получена с сервера. Версия %d, IPv4-префиксов %d.", doc.Revision, len(doc.RUIPv4))
		if !active {
			session, err := connectip.Dial(ctx, profile, nil)
			if err != nil {
				return operationResult{message: result.message + " Не удалось открыть тестовую VPN-сессию.", err: err}
			}
			_ = session.Close()
			result.message += "\r\nТестовая VPN-сессия открылась успешно."
		}
		return result
	})
}

func (app *application) active() bool {
	switch app.status.State {
	case "connecting", "connected", "reconnecting", "disconnecting":
		return true
	}
	return false
}

func (app *application) render() {
	enable(app.controls[idNavConnection], app.operation == 0)
	enable(app.controls[idNavDevices], app.operation == 0)
	enable(app.controls[idNavServer], app.operation == 0)
	enable(app.controls[idNavRules], app.operation == 0)
	if app.page == devicesPage || app.page == invitationPage {
		app.renderDevices()
		return
	}
	if app.page != connectionPage {
		app.renderAdmin()
		return
	}
	state, detail := "VPN отключён", "Выберите профиль или добавьте приглашение."
	label := "Подключить"
	if app.profile != "" {
		detail = "Профиль готов к подключению."
	}
	if app.statusErr != nil {
		state, detail, label = "Служба недоступна", "Установите и запустите службу AdaptiveVPN в Windows.", "Проверить службу"
		if errors.Is(app.statusErr, windows.ERROR_ACCESS_DENIED) {
			detail = "Откройте AdaptiveVPN под учётной записью, которой разрешено управление службой."
		}
	} else {
		switch app.status.State {
		case "":
			state, detail = "Проверяем службу…", "Получаем состояние VPN."
		case "connecting":
			state, detail, label = "Подключение…", "Устанавливаем VPN-соединение.", "Отключить"
		case "connected":
			state, detail, label = "VPN подключён", "Трафик идёт по правилам выбранного профиля.", "Отключить"
		case "reconnecting":
			state, detail, label = "Переподключение…", "Служба восстанавливает VPN-соединение.", "Отключить"
		case "disconnecting":
			state, detail, label = "Отключение…", "Служба восстанавливает настройки Windows.", "Отключение…"
		case "failed":
			state, detail = "Ошибка подключения", app.status.Failure
		}
	}
	if app.notice != "" {
		detail = app.notice
	}
	if app.operation == idConnect {
		label = "Подождите…"
		if app.active() {
			state, detail = "Отключение…", "Служба восстанавливает настройки Windows."
		} else {
			state, detail = "Подключение…", "Устанавливаем VPN-соединение."
		}
	} else if app.operation == idImport {
		detail = "Регистрируем устройство по приглашению…"
	} else if app.operation == idDiagnostic {
		detail = "Проверяем связь с VPN-сервером…"
	}
	shownProfile := app.profile
	if app.statusErr == nil && app.active() && app.status.Profile != "" {
		shownProfile = app.status.Profile
	}
	profileText := "Профиль не выбран"
	if shownProfile != "" {
		profileText = shownProfile
		if len([]rune(profileText)) > 63 {
			profileText = "…\\" + filepath.Join(filepath.Base(filepath.Dir(shownProfile)), filepath.Base(shownProfile))
		}
	}
	autoLabel := "Подключать VPN при входе в Windows"
	if app.autoConnect {
		autoLabel += "  ·  Вкл."
	} else {
		autoLabel += "  ·  Выкл."
	}
	if app.startupErr != nil {
		autoLabel += "  ·  Недоступно"
	}
	setText(app.controls[idConnect], label)
	setText(app.controls[idState], state)
	setText(app.controls[idNotice], detail)
	setText(app.controls[idProfile], profileText)
	setText(app.controls[idAutoConnect], autoLabel)
	idle := app.operation == 0
	enable(app.controls[idConnect], idle && (app.statusErr != nil || app.profile != "" || app.active()) && app.status.State != "disconnecting")
	enable(app.controls[idChoose], idle && !app.active())
	enable(app.controls[idInvitation], idle && !app.active())
	enable(app.controls[idPaste], idle && !app.active())
	enable(app.controls[idImport], idle && !app.active())
	enable(app.controls[idDiagnostic], idle && app.profile != "")
	enable(app.controls[idAutoConnect], idle && app.profile != "" && app.startupErr == nil)
}
