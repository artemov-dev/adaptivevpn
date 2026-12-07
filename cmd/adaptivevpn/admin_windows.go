package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unsafe"

	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/setup"
	"golang.org/x/sys/windows"
)

type adminView struct {
	target       string
	sshPort      string
	notice       string
	serverOutput string
	profileDir   string
	setupNotice  string
	rulesNotice  string
	rules        policy.Document
	timer        string
	rulesLoaded  bool
}

type adminResult struct {
	output     string
	profileDir string
	rules      policy.Document
	timer      string
	rulesErr   error
	err        error
}

func (admin adminView) options() (setup.SSHOptions, bool) {
	port, valid := setup.DesktopPort(admin.sshPort, 0)
	opts := setup.SSHOptions{Destination: admin.target, SSHPort: port, Executable: os.Getenv("AVP_SSH"), Batch: true, NoWindow: true}
	return opts, valid && admin.target != "" && !strings.HasPrefix(admin.target, "-") && !strings.ContainsAny(admin.target, " \t\r\n")
}

func (admin adminView) canConnect() bool {
	_, ok := admin.options()
	return ok
}

func (admin adminView) targetHint() string {
	if _, valid := setup.DesktopPort(admin.sshPort, 0); !valid {
		return "Укажите SSH-порт от 1 до 65535 или оставьте поле пустым."
	}
	return "Укажите SSH-алиас или адрес VPS."
}

func (app *application) updateTarget() {
	target := strings.TrimSpace(windowText(app.controls[idVPSTarget]))
	sshPort := strings.TrimSpace(windowText(app.controls[idAdminSSHPort]))
	if app.operation != 0 {
		setText(app.controls[idVPSTarget], app.admin.target)
		setText(app.controls[idAdminSSHPort], app.admin.sshPort)
		return
	}
	if !app.resetAdminTarget(target, sshPort) {
		return
	}
	setText(app.controls[idServerOutput], "")
	app.setDeviceList(nil, "")
	app.setRulePackages(nil, "")
	if app.page == invitationPage {
		app.resetInvitationForm()
		app.showPageControls()
		app.layout()
	}
	app.render()
}

func (app *application) resetAdminTarget(target, sshPort string) bool {
	if app.admin.target == target && app.admin.sshPort == sshPort {
		return false
	}
	app.admin = adminView{target: target, sshPort: sshPort}
	app.devices = deviceView{}
	return true
}

func (page appPage) adminSection() appPage {
	switch page {
	case serverPage, serverSetupPage:
		return serverPage
	case devicesPage, invitationPage:
		return devicesPage
	case rulesPage:
		return rulesPage
	default:
		return connectionPage
	}
}

func adminTargetLabel(opts setup.SSHOptions) string {
	label := "VPS  " + opts.Destination
	if opts.SSHPort != 0 {
		label += " · SSH " + strconv.Itoa(opts.SSHPort)
	}
	return label
}

func (app *application) renderAdminHeader(idle bool) {
	for _, id := range []int{idVPSTarget, idAdminSSHPort, idNavServer, idNavDevices, idNavRules} {
		enable(app.controls[id], idle)
	}
	label := "VPS не выбран"
	if opts, ok := app.admin.options(); ok {
		label = adminTargetLabel(opts)
	} else if app.admin.target != "" {
		label = "Проверьте адрес VPS и SSH-порт"
	}
	setText(app.controls[idAdminTargetSummary], label)
}

func (app *application) showAdminControls() {
	inAdmin := app.page.adminSection() != connectionPage
	for _, id := range []int{idVPSTarget, idAdminSSHPort, idAdminTargetSummary, idNavServer, idNavDevices, idNavRules} {
		showControl(app.controls[id], inAdmin)
	}
	for id := idServerStatus; id <= idSetupOpen; id++ {
		showControl(app.controls[id], app.page == serverPage)
	}
	for id := idSetupBack; id <= idSetupNotice; id++ {
		showControl(app.controls[id], app.page == serverSetupPage)
	}
	for id := idRulesStatus; id <= idRulesNotice; id++ {
		visible := app.page == rulesPage && (id != idRulesList || len(app.admin.rules.ExcludedApps) != 0)
		showControl(app.controls[id], visible)
	}
}

func (app *application) adminCommand(id int) {
	switch id {
	case idNavAdmin, idNavServer, idSetupBack:
		previous := app.page
		app.switchPage(serverPage)
		if previous != serverPage && app.admin.canConnect() && app.admin.serverOutput == "" {
			app.serverCommand(idServerStatus)
		}
	case idNavRules:
		previous := app.page
		app.switchPage(rulesPage)
		if previous != rulesPage && app.admin.canConnect() && !app.admin.rulesLoaded {
			app.rulesCommand(idRulesStatus)
		}
	case idSetupOpen:
		if windowText(app.controls[idSetupVPNPort]) == "" {
			setText(app.controls[idSetupVPNPort], "443")
		}
		app.switchPage(serverSetupPage)
	case idSetupStart:
		app.installServer()
	case idSetupProfile:
		if app.admin.profileDir != "" {
			err := windows.ShellExecute(windows.Handle(app.hwnd), wide("open"), wide(app.admin.profileDir), nil, nil, 1)
			if err != nil {
				showMessage(app.hwnd, "Не удалось открыть папку профиля.", messageError)
			}
		}
	case idRulesStatus, idRulesRefresh, idRulesEnable, idRulesDisable, idRulesAdd, idRulesRemove:
		app.rulesCommand(id)
	default:
		app.serverCommand(id)
	}
}

func adminConfirmation(opts setup.SSHOptions, action, consequences string) string {
	return action + "\r\n\r\n" + adminTargetLabel(opts) + "\r\n\r\n" + consequences
}

func (app *application) confirmAdmin(opts setup.SSHOptions, action, consequences string) bool {
	message := adminConfirmation(opts, action, consequences)
	const confirmStyle = 0x134 // MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2
	result, _, _ := winMessageBox.Call(app.hwnd, uintptr(unsafe.Pointer(wide(message))), uintptr(unsafe.Pointer(wide("Управление сервером"))), confirmStyle)
	current, ok := app.admin.options()
	return result == 6 && ok && current == opts && app.operation == 0 // IDYES
}

func (app *application) installServer() {
	opts, ok := app.admin.options()
	if !ok {
		return
	}
	vpnPort, ok := setup.DesktopPort(windowText(app.controls[idSetupVPNPort]), 443)
	if !ok {
		app.admin.setupNotice = "Укажите UDP-порт VPN от 1 до 65535."
		app.renderAdmin()
		return
	}
	if !app.confirmAdmin(opts, "Установить AdaptiveVPN на VPS?", fmt.Sprintf("VPN будет принимать подключения на UDP-порту %d.", vpnPort)) {
		return
	}
	dir, process, err := setup.StartDesktopInstall(opts.Destination, opts.SSHPort, vpnPort)
	if err != nil {
		app.admin.setupNotice = err.Error()
		app.renderAdmin()
		return
	}
	app.admin.profileDir = ""
	app.run(idSetupStart, func(context.Context) operationResult {
		err := setup.WaitDesktopInstall(process)
		return operationResult{admin: adminResult{profileDir: dir, err: err}}
	})
}

func (app *application) serverCommand(id int) {
	opts, ok := app.admin.options()
	if !ok {
		return
	}
	var action, confirm, consequences, version string
	switch id {
	case idServerStatus:
		action = "status"
	case idServerLogs:
		action = "logs"
	case idServerStart:
		action = "start"
	case idServerStop:
		action, confirm, consequences = "stop", "Остановить VPN-сервер?", "Подключённые устройства потеряют связь с ним."
	case idServerRestart:
		action, confirm, consequences = "restart", "Перезапустить VPN-сервер?", "Активные соединения могут временно прерваться."
	case idServerUpdate:
		version = strings.TrimSpace(windowText(app.controls[idServerVersion]))
		if version == "" {
			app.admin.notice = "Укажите версию выпуска, например 0.1.10."
			app.renderAdmin()
			return
		}
		action, confirm, consequences = "update", "Обновить сервер до версии «"+version+"»?", "Активные соединения могут временно прерваться."
	case idServerInvites:
		confirm, consequences = "Включить регистрацию по приглашениям?", "Будут использованы пул 10.73.1.0/29 и DNS 9.9.9.9. Сервер может перезапуститься."
	case idServerUninstall:
		action, confirm, consequences = "uninstall", "Удалить VPN-сервер с этого VPS?", "Сеансы завершатся. Путь к резервной копии появится в выводе сервера."
	}
	if confirm != "" && !app.confirmAdmin(opts, confirm, consequences) {
		return
	}
	app.admin.notice = ""
	app.admin.serverOutput = ""
	app.run(id, func(ctx context.Context) operationResult {
		var output adminOutput
		var err error
		if id == idServerInvites {
			err = setup.EnableEnrollment(ctx, opts, "10.73.1.0/29", "9.9.9.9", nil, &output, &output)
		} else {
			err = setup.Manage(ctx, opts, action, version, nil, &output, &output)
		}
		return operationResult{admin: adminResult{output: output.text(), err: err}}
	})
}

func (app *application) rulesCommand(id int) {
	opts, ok := app.admin.options()
	if !ok {
		return
	}
	var action, argument string
	switch id {
	case idRulesRefresh:
		action = "refresh-ru"
		argument = strings.TrimSpace(windowText(app.controls[idRulesDate]))
		if _, err := time.Parse("2006-01-02", argument); argument != "" && err != nil {
			app.admin.rulesNotice = "Введите дату в формате ГГГГ-ММ-ДД."
			app.renderAdmin()
			return
		}
	case idRulesEnable:
		action = "enable-refresh"
	case idRulesDisable:
		action = "disable-refresh"
	case idRulesAdd:
		action = "add-app"
		argument = strings.TrimSpace(windowText(app.controls[idRulesPackage]))
		if !policy.ValidPackageName(argument) {
			app.admin.rulesNotice = "Укажите имя пакета Android, например com.example.app."
			app.renderAdmin()
			return
		}
	case idRulesRemove:
		action = "remove-app"
		argument = app.selectedRulePackage()
		if argument == "" {
			return
		}
	}
	app.admin.rulesNotice = ""
	app.run(id, func(ctx context.Context) operationResult {
		if action != "" {
			var output adminOutput
			if err := setup.ManagePolicy(ctx, opts, action, argument, nil, &output, &output); err != nil {
				return operationResult{admin: adminResult{output: output.text(), err: err}}
			}
		}
		doc, docErr := setup.ReadPolicy(ctx, opts)
		var timer adminOutput
		timerValue := ""
		if err := setup.ManagePolicy(ctx, opts, "refresh-status", "", nil, &timer, io.Discard); err == nil {
			timerValue = strings.TrimSpace(timer.text())
		}
		return operationResult{admin: adminResult{rules: doc, rulesErr: docErr, timer: timerValue}}
	})
}

func (app *application) finishAdminOperation(id int, result adminResult) {
	if id == idSetupStart {
		if result.err != nil {
			app.admin.setupNotice = "Установка или проверка VPN не завершилась. Посмотрите результат в окне SSH."
		} else {
			app.admin.profileDir = result.profileDir
			app.admin.setupNotice = "Проверка VPN прошла. Профиль владельца готов."
			app.admin.serverOutput = ""
		}
		return
	}
	if id <= idServerUninstall {
		app.admin.serverOutput = result.output
		if result.err != nil {
			app.admin.notice = "Команда не завершилась. Проверьте вывод сервера и состояние VPS."
			if result.output == "" {
				app.admin.notice = "Не удалось выполнить команду. Проверьте SSH и доступ sudo на VPS."
			}
		} else if id != idServerStatus && id != idServerLogs {
			app.admin.notice = "Команда выполнена."
		}
		if id == idServerUninstall && result.err == nil {
			app.devices.loaded = false
			app.setDeviceList(nil, "")
			app.admin.rules = policy.Document{}
			app.admin.rulesLoaded = false
			app.admin.timer = ""
			app.setRulePackages(nil, "")
		}
		return
	}
	if result.err != nil {
		app.admin.rulesNotice = "Команда не завершилась. Обновите состояние правил."
		if result.output != "" {
			showMessage(app.hwnd, result.output, messageError)
		}
		app.admin.rulesLoaded = false
		app.admin.rules = policy.Document{}
		app.admin.timer = ""
		app.setRulePackages(nil, "")
		return
	}
	previous := app.selectedRulePackage()
	app.admin.rules = result.rules
	app.admin.timer = result.timer
	app.admin.rulesLoaded = true
	app.setRulePackages(result.rules.ExcludedApps, previous)
	if result.rulesErr != nil && id == idRulesStatus {
		app.admin.rulesNotice = "Не удалось прочитать правила. Проверьте VPS или загрузите первый снимок RU."
	} else if result.rulesErr != nil {
		app.admin.rulesNotice = "Команда выполнена. Состояние правил пока недоступно."
	} else if id != idRulesStatus {
		app.admin.rulesNotice = "Состояние правил обновлено."
	}
	if id == idRulesAdd {
		setText(app.controls[idRulesPackage], "")
	}
}

func (app *application) selectedRulePackage() string {
	index, _, _ := winSendMessage.Call(app.controls[idRulesList], lbSelection, 0, 0)
	if index >= uintptr(len(app.admin.rules.ExcludedApps)) {
		return ""
	}
	return app.admin.rules.ExcludedApps[index]
}

func (app *application) setRulePackages(packages []string, selected string) {
	hwnd := app.controls[idRulesList]
	winSendMessage.Call(hwnd, lbReset, 0, 0)
	for index, name := range packages {
		winSendMessage.Call(hwnd, lbAddString, 0, uintptr(unsafe.Pointer(wide(name))))
		if name == selected {
			winSendMessage.Call(hwnd, lbSetSelection, uintptr(index), 0)
		}
	}
	showControl(hwnd, app.page == rulesPage && len(packages) != 0)
	winInvalidate.Call(app.hwnd, 0, 0)
}

func (app *application) renderAdmin() {
	idle := app.operation == 0
	ready := app.admin.canConnect()
	switch app.page {
	case serverPage:
		for id := idServerStatus; id <= idServerUninstall; id++ {
			enable(app.controls[id], idle && ready)
		}
		enable(app.controls[idSetupOpen], idle)
		notice := app.admin.notice
		if !idle {
			notice = "Выполняем команду на VPS…"
		} else if notice == "" && !ready {
			notice = app.admin.targetHint()
		}
		setText(app.controls[idServerNotice], notice)
		setText(app.controls[idServerOutput], app.admin.serverOutput)
	case serverSetupPage:
		for id := idSetupBack; id <= idSetupStart; id++ {
			enable(app.controls[id], idle && (id != idSetupStart || ready))
		}
		enable(app.controls[idSetupProfile], idle && app.admin.profileDir != "")
		notice := app.admin.setupNotice
		if !idle {
			notice = "Установка идёт в отдельном окне SSH. Там виден ход работы и запросы OpenSSH."
		} else if notice == "" && !ready {
			notice = app.admin.targetHint()
		}
		setText(app.controls[idSetupNotice], notice)
	case rulesPage:
		for id := idRulesStatus; id <= idRulesRemove; id++ {
			enable(app.controls[id], idle && ready)
		}
		enable(app.controls[idRulesAdd], idle && ready && app.admin.rules.Revision != 0)
		enable(app.controls[idRulesRemove], idle && ready && app.selectedRulePackage() != "")
		enable(app.controls[idRulesEnable], idle && ready && app.admin.timer != "enabled" && app.admin.timer != "unavailable")
		enable(app.controls[idRulesDisable], idle && ready && app.admin.timer != "disabled" && app.admin.timer != "unavailable")
		notice := app.admin.rulesNotice
		if !idle {
			notice = "Выполняем команду на VPS…"
		} else if notice == "" && !ready {
			notice = app.admin.targetHint()
		}
		setText(app.controls[idRulesNotice], notice)
		winInvalidate.Call(app.hwnd, 0, 0)
	}
}

// Keep command output in the window, with a bound even if an SSH host is noisy.
type adminOutput struct{ data []byte }

func (output *adminOutput) Write(p []byte) (int, error) {
	room := 48<<10 - len(output.data)
	output.data = append(output.data, p[:min(room, len(p))]...)
	return len(p), nil
}

func (output adminOutput) text() string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) || r == '\r' || r == '\n' || r == '\t' {
			return r
		}
		return -1
	}, string(output.data))
	return strings.ReplaceAll(strings.TrimSpace(strings.ReplaceAll(cleaned, "\r\n", "\n")), "\n", "\r\n")
}
