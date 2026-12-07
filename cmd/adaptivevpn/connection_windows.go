package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"adaptivevpn/internal/vpncontrol"
	"golang.org/x/sys/windows"
)

type statusResult struct {
	generation uint64
	reply      vpncontrol.Reply
	err        error
	profile    string
	profileOK  bool
}

type connectionRequest uint8

const (
	noConnectionRequest connectionRequest = iota
	requestConnect
	requestDisconnect
)

type connectionResult struct {
	id  uint64
	err error
}

func (app *application) refreshStatus() {
	if app.polling {
		return
	}
	app.polling = true
	hwnd, generation := app.hwnd, app.statusGeneration
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		reply, err := vpncontrol.Call(ctx, vpncontrol.Request{Action: "status"})
		profile, profileErr := vpncontrol.SelectedProfile()
		app.statuses <- statusResult{generation: generation, reply: reply, err: err, profile: profile, profileOK: profileErr == nil}
		winPostMessage.Call(hwnd, wmStatus, 0, 0)
	}()
}

// Polls alone establish service state. A poll started across the boundary of a
// connection command or profile change must be repeated.
func (app *application) applyStatus(result statusResult) bool {
	if result.generation != app.statusGeneration {
		return false
	}
	app.awaitingStatus = false
	if result.err == nil && !knownServiceState(result.reply.State) {
		result.err = errors.New("unknown service state")
	}
	app.statusErr = result.err
	if result.err == nil {
		app.status = result.reply
		if app.ignoredFailure != result.reply {
			app.ignoredFailure = vpncontrol.Reply{}
		}
		if (result.reply.State == "connected" && app.issueRequest == requestConnect) ||
			(result.reply.State == "disconnected" && app.issueRequest == requestDisconnect) {
			app.connectionIssue, app.issueRequest = noVPNIssue, noConnectionRequest
		}
	}
	if result.profileOK && app.operation != idChoose && app.operation != idImport && app.profile != result.profile {
		app.profile = result.profile
		app.notice = ""
		app.connectionIssue, app.issueRequest = noVPNIssue, noConnectionRequest
		app.diagnosticMessage = ""
	}
	return true
}

func (app *application) beginConnection(request connectionRequest) uint64 {
	app.commandID++
	app.statusGeneration++
	app.pendingConnection = request
	app.connectionIssue, app.issueRequest = noVPNIssue, noConnectionRequest
	app.notice = ""
	if request == requestConnect {
		app.ignoredFailure = vpncontrol.Reply{}
		app.diagnosticMessage = ""
	}
	return app.commandID
}

func (app *application) startConnection(request connectionRequest) {
	id := app.beginConnection(request)
	profile, hwnd := app.profile, app.hwnd
	app.render()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		var err error
		if request == requestConnect {
			_, err = vpncontrol.Connect(ctx, profile)
		} else {
			_, err = vpncontrol.Call(ctx, vpncontrol.Request{Action: "disconnect"})
		}
		app.connectionResults <- connectionResult{id: id, err: err}
		winPostMessage.Call(hwnd, wmConnectionResult, 0, 0)
	}()
}

func (app *application) applyConnectionResult(result connectionResult) bool {
	if app.pendingConnection == noConnectionRequest || result.id != app.commandID {
		return false
	}
	if result.err != nil {
		app.connectionIssue = classifyVPNError(result.err)
		app.issueRequest = app.pendingConnection
	}
	app.pendingConnection = noConnectionRequest
	app.statusGeneration++
	app.awaitingStatus = true
	return true
}

func (app *application) active() bool {
	switch app.status.State {
	case "connecting", "connected", "reconnecting", "disconnecting":
		return true
	}
	return false
}

func knownServiceState(state string) bool {
	switch state {
	case "connecting", "connected", "reconnecting", "disconnecting", "disconnected", "failed":
		return true
	}
	return false
}

func (app *application) canChangeProfile() bool {
	return !app.active() && !app.awaitingStatus && app.pendingConnection == noConnectionRequest
}

type connectionAction uint8

const (
	addProfileAction connectionAction = iota
	changeProfileAction
	connectAction
	disconnectAction
	checkServiceAction
	waitForConnectAction
	waitForDisconnectAction
	waitForStatusAction
)

func (app *application) primaryAction() (connectionAction, string) {
	switch {
	case app.awaitingStatus:
		return waitForStatusAction, "Проверяем состояние…"
	case app.pendingConnection == requestDisconnect || app.statusErr == nil && app.status.State == "disconnecting":
		return waitForDisconnectAction, "Отключение…"
	case app.statusErr == nil && app.active():
		return disconnectAction, "Отключить"
	case app.pendingConnection == requestConnect:
		return waitForConnectAction, "Подключение…"
	case app.profile == "" && app.canChangeProfile():
		return addProfileAction, "Добавить профиль"
	case app.statusErr != nil:
		return checkServiceAction, "Проверить службу"
	case app.status.State == "":
		return waitForStatusAction, "Проверяем службу…"
	case app.currentIssue() == profileIssue:
		return changeProfileAction, "Сменить профиль…"
	case app.currentIssue() != noVPNIssue:
		return connectAction, "Подключить снова"
	default:
		return connectAction, "Подключить"
	}
}

func (app *application) actionEnabled(action connectionAction) bool {
	switch action {
	case disconnectAction, checkServiceAction:
		return true
	case connectAction, addProfileAction, changeProfileAction:
		return app.operation == 0
	}
	return false
}

func (app *application) commandConnection() {
	action, _ := app.primaryAction()
	if !app.actionEnabled(action) {
		return
	}
	switch action {
	case addProfileAction, changeProfileAction:
		app.openProfileDialog()
	case checkServiceAction:
		app.refreshStatus()
	case disconnectAction:
		app.startConnection(requestDisconnect)
	case connectAction:
		app.startConnection(requestConnect)
	}
}

type vpnIssue uint8

const (
	noVPNIssue vpnIssue = iota
	profileIssue
	authenticationIssue
	accessIssue
	networkIssue
	dnsIssue
	quicTimeoutIssue
	policyUnavailableIssue
	recoveryExhaustedIssue
	serviceAccessIssue
	serviceUnavailableIssue
	unknownIssue
)

func classifyVPNError(err error) vpnIssue {
	switch {
	case errors.Is(err, vpncontrol.ErrInvalidProfile):
		return profileIssue
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return serviceAccessIssue
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, windows.ERROR_TIMEOUT):
		return networkIssue
	case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE):
		return serviceUnavailableIssue
	default:
		return unknownIssue
	}
}

// Older services report a worker error as text. Use fixed explanations for
// known errors and never display arbitrary worker output in the window.
func classifyWorkerFailure(failure string) vpnIssue {
	if start := strings.LastIndex(failure, "avp-client: "); start >= 0 {
		failure = failure[start+len("avp-client: "):]
	}
	switch {
	case strings.HasPrefix(failure, "load TLS certificate and key:"), strings.HasPrefix(failure, "endpoint must be "),
		strings.HasPrefix(failure, "schema_version must be "), strings.HasPrefix(failure, "mtu must be "):
		return profileIssue
	case strings.HasPrefix(failure, "policy authentication failed:"), failure == "server certificate verification failed", failure == "TLS authentication failed":
		return authenticationIssue
	case failure == "device is not authorized (HTTP 403)", failure == "policy server returned HTTP 403":
		return accessIssue
	case strings.HasPrefix(failure, "automatic VPN recovery exhausted"):
		return recoveryExhaustedIssue
	case strings.HasPrefix(failure, "policy unavailable and no valid cache:"):
		return policyUnavailableIssue
	case failure == "QUIC connection timed out":
		return quicTimeoutIssue
	case failure == "could not resolve the VPN server address":
		return dnsIssue
	case failure == "could not establish the CONNECT-IP session":
		return networkIssue
	default:
		return unknownIssue
	}
}

func (issue vpnIssue) explanation() string {
	switch issue {
	case profileIssue:
		return "Проверьте файл профиля и доступ к сертификату и ключу."
	case authenticationIssue:
		return "Сбой проверки TLS. Проверьте сертификаты сервера и устройства."
	case accessIssue:
		return "Сервер отклонил доступ устройства (HTTP 403)."
	case networkIssue:
		return "Проверьте сеть и доступность UDP-порта VPN-сервера."
	case dnsIssue:
		return "DNS не смог определить адрес VPN-сервера."
	case quicTimeoutIssue:
		return "Истекло время ожидания ответа по QUIC. Проверьте сеть и UDP-порт."
	case policyUnavailableIssue:
		return "Сервер не отдал политику маршрутизации, а пригодных сохранённых правил нет."
	case recoveryExhaustedIssue:
		return "Служба исчерпала попытки автоматического переподключения."
	case serviceAccessIssue:
		return "Учётной записи требуется доступ к службе AdaptiveVPN."
	case serviceUnavailableIssue:
		return "Проверьте установку и запуск службы AdaptiveVPN в Windows."
	case unknownIssue:
		return "Не удалось определить причину сбоя. Проверьте связь с VPN-сервером."
	}
	return ""
}

func (app *application) failedSession() bool {
	return app.status.State == "failed" && app.status != app.ignoredFailure &&
		(app.profile == "" || app.status.Profile == "" || strings.EqualFold(app.status.Profile, app.profile))
}

func (app *application) currentIssue() vpnIssue {
	if app.connectionIssue != noVPNIssue {
		return app.connectionIssue
	}
	if app.statusErr == nil && app.pendingConnection == noConnectionRequest && !app.awaitingStatus && app.failedSession() {
		return classifyWorkerFailure(app.status.Failure)
	}
	return noVPNIssue
}
