package main

import (
	"context"
	"io"
	"log"
	"os"
	"runtime"
	"time"

	"adaptivevpn/internal/setup"
	"adaptivevpn/internal/vpncontrol"
	"adaptivevpn/internal/wininstall"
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
	idNavSettings
	idAutoConnectNotice
	idProfileDetails
	idProfilePath
	idChangeProfile
	idProfileDetailsNotice
	idImportNotice
	idConnectionWarning
	idConnectionNotice
	idCheckService
	idDiagnosticText
	idRunDiagnostic
	idNavAdmin
	idAdminTargetSummary
	idPageScroll
)

type operationResult struct {
	profile    string
	message    string
	devices    []setup.RegisteredDevice
	invitation *invitationQR
	revokedID  string
	admin      adminResult
	err        error
}

type application struct {
	hwnd                  uintptr
	controls              map[int]uintptr
	fonts                 windowFonts
	colors                palette
	brushes               themeBrushes
	logos                 themeLogos
	dpi                   int
	scroll                pageScroll
	focusCallback         uintptr
	profile               string
	profileName           string
	namedProfile          string
	profileDialog         uintptr
	profileDialogCallback uintptr
	status                vpncontrol.Reply
	statusErr             error
	statusGeneration      uint64
	awaitingStatus        bool
	commandID             uint64
	pendingConnection     connectionRequest
	connectionIssue       vpnIssue
	issueRequest          connectionRequest
	ignoredFailure        vpncontrol.Reply
	notice                string
	operation             int
	polling               bool
	diagnosticsOpen       bool
	diagnosticMessage     string
	animationRunning      bool
	progressFrame         int
	autoConnect           bool
	autoConnectNotice     string
	profileImportNotice   string
	results               chan operationResult
	statuses              chan statusResult
	connectionResults     chan connectionResult
	page                  appPage
	devices               deviceView
	admin                 adminView
}

func main() {
	log.SetOutput(io.Discard)
	_ = wininstall.MigrateUser()
	if len(os.Args) == 2 && os.Args[1] == autoConnectFlag {
		if connectAtLogon() != nil {
			os.Exit(1)
		}
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	app := &application{
		controls:          make(map[int]uintptr),
		results:           make(chan operationResult, 1),
		statuses:          make(chan statusResult, 1),
		connectionResults: make(chan connectionResult, 2),
	}
	var err error
	app.profile, err = vpncontrol.SelectedProfile()
	if err != nil {
		app.notice = "Не удалось прочитать выбранный профиль. Выберите файл заново."
	}
	app.autoConnect, err = autoConnectEnabled()
	if err != nil {
		app.autoConnectNotice = "Не удалось прочитать настройку автоподключения."
	}
	app.admin.target, err = setup.DefaultTarget()
	if err != nil {
		app.admin.notice = "Не удалось прочитать сохранённый VPS. Укажите адрес вручную."
	}
	if err := app.show(); err != nil {
		showMessage(0, "Не удалось открыть окно AdaptiveVPN.", messageError)
		os.Exit(1)
	}
}

func (app *application) run(operation int, work func(context.Context) operationResult) {
	app.operation = operation
	app.render()
	hwnd := app.hwnd
	go func() {
		timeout := time.Minute
		if operation >= idServerStatus && operation <= idRulesNotice {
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
	if operation >= idServerStatus && operation <= idRulesNotice {
		app.finishAdminOperation(operation, result.admin)
		app.render()
		app.refreshStatus()
		return
	}
	if operation == idChoose || operation == idImport {
		app.finishProfileImport(operation, result)
		app.render()
		app.refreshStatus()
		return
	}
	if operation == idRunDiagnostic && result.profile == app.shownProfile() {
		app.diagnosticMessage = result.message
	}
	app.render()
	app.refreshStatus()
}

func (app *application) command(id int) {
	switch id {
	case idConnect:
		app.commandConnection()
		return
	case idCheckService:
		app.refreshStatus()
		return
	case idDiagnostic:
		app.diagnosticsOpen = !app.diagnosticsOpen
		app.layout()
		app.render()
		return
	}
	if app.operation != 0 {
		return
	}
	switch id {
	case idNavConnection:
		app.switchPage(connectionPage)
	case idNavSettings:
		app.switchPage(settingsPage)
	case idProfileDetails:
		app.switchPage(profilePage)
		winSetFocus.Call(app.controls[idProfilePath])
	case idChangeProfile:
		app.openProfileDialog()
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
	case idNavAdmin, idNavServer, idNavRules, idSetupOpen, idSetupBack, idSetupStart, idSetupProfile,
		idServerStatus, idServerLogs, idServerStart, idServerStop, idServerRestart, idServerUpdate, idServerInvites, idServerUninstall,
		idRulesStatus, idRulesRefresh, idRulesEnable, idRulesDisable, idRulesAdd, idRulesRemove:
		app.adminCommand(id)
	case idAutoConnect:
		if app.profile != "" || app.autoConnect {
			app.toggleAutoConnect()
		}
	case idRunDiagnostic:
		if app.shownProfile() != "" {
			app.diagnostic()
		}
	}
}

func (app *application) toggleAutoConnect() {
	checked, _, _ := winSendMessage.Call(app.controls[idAutoConnect], bmGetCheck, 0, 0)
	enabled := checked == 1
	if err := setAutoConnect(enabled); err != nil {
		app.autoConnectNotice = "Не удалось сохранить настройку. Попробуйте ещё раз."
	} else {
		app.autoConnect, app.autoConnectNotice = enabled, ""
	}
	app.renderSettings()
}

func (app *application) renderSettings() {
	var check uintptr
	if app.autoConnect {
		check = 1 // BST_CHECKED
	}
	winSendMessage.Call(app.controls[idAutoConnect], bmSetCheck, check, 0)
	enable(app.controls[idAutoConnect], app.operation == 0 && (app.profile != "" || app.autoConnect))
	notice := app.autoConnectNotice
	if notice == "" && app.profile == "" {
		notice = "Сначала добавьте профиль в разделе «Подключение»."
	}
	setText(app.controls[idAutoConnectNotice], notice)
}

func (app *application) render() {
	idle := app.operation == 0
	for _, id := range []int{idNavConnection, idNavAdmin, idNavSettings, idNavDevices, idNavServer, idNavRules} {
		enable(app.controls[id], idle)
	}
	app.renderProfileDialog()
	if app.page != connectionPage {
		app.updateConnectionAnimation(false)
	}
	if app.page.adminSection() != connectionPage {
		app.renderAdminHeader(idle)
	}
	switch app.page {
	case settingsPage:
		app.renderSettings()
		return
	case profilePage:
		app.renderProfileDetails()
		return
	case devicesPage, invitationPage:
		app.renderDevices()
		return
	case serverPage, serverSetupPage, rulesPage:
		app.renderAdmin()
		return
	}
	app.renderConnection()
}
