package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"adaptivevpn/internal/vpncontrol"
)

func TestConnectionCommandsFenceStatusPolls(t *testing.T) {
	app := application{profile: `C:\Profiles\Home\client.json`, status: vpncontrol.Reply{State: "disconnected"}}
	startedBeforeConnect := app.statusGeneration
	connectID := app.beginConnection(requestConnect)
	if action, _ := app.primaryAction(); action != waitForConnectAction || app.actionEnabled(action) {
		t.Fatalf("unconfirmed connect permits another command: %v", action)
	}
	if app.applyStatus(statusResult{generation: startedBeforeConnect, reply: vpncontrol.Reply{State: "connected"}}) {
		t.Fatal("accepted a poll from before connect")
	}
	if !app.applyStatus(statusResult{generation: app.statusGeneration, reply: vpncontrol.Reply{State: "connecting", Profile: app.profile}}) {
		t.Fatal("ignored the active connection attempt")
	}
	if action, _ := app.primaryAction(); action != disconnectAction || !app.actionEnabled(action) {
		t.Fatalf("confirmed connection attempt cannot be disconnected: %v", action)
	}
	startedBeforeDisconnect := app.statusGeneration
	disconnectID := app.beginConnection(requestDisconnect)
	if app.applyConnectionResult(connectionResult{id: connectID, err: errors.New("late connect error")}) {
		t.Fatal("finished the new command with the old connect result")
	}
	if app.applyStatus(statusResult{generation: startedBeforeDisconnect, reply: vpncontrol.Reply{State: "connected"}}) {
		t.Fatal("accepted a poll from before disconnect")
	}
	startedDuringDisconnect := app.statusGeneration
	if !app.applyConnectionResult(connectionResult{id: disconnectID}) {
		t.Fatal("ignored disconnect completion")
	}
	if action, _ := app.primaryAction(); action != waitForStatusAction || app.actionEnabled(action) {
		t.Fatalf("completed command allows a new command before a fresh poll: %v", action)
	}
	if app.applyStatus(statusResult{generation: startedDuringDisconnect, reply: vpncontrol.Reply{State: "disconnecting"}}) {
		t.Fatal("accepted a poll from before disconnect completion")
	}
	app.applyStatus(statusResult{generation: app.statusGeneration, reply: vpncontrol.Reply{State: "disconnected"}})
	if action, _ := app.primaryAction(); action != connectAction || !app.actionEnabled(action) {
		t.Fatalf("disconnected profile cannot be connected again: %v", action)
	}
}

func TestRecoveryStatusDuringDiagnostics(t *testing.T) {
	app := application{
		profile: `C:\Profiles\Home\client.json`,
		status:  vpncontrol.Reply{State: "connected"}, operation: idRunDiagnostic,
	}
	app.applyStatus(statusResult{reply: vpncontrol.Reply{State: "reconnecting", Profile: app.profile}})
	if view := app.connectionView(); view.warning != reconnectWarning || !view.busy() {
		t.Fatalf("diagnostics obscures reconnect status: %+v", view)
	}
	if action, _ := app.primaryAction(); action != disconnectAction || !app.actionEnabled(action) {
		t.Fatalf("reconnect cannot be cancelled during diagnostics: %v", action)
	}
	if app.connectionNotice(noVPNIssue) == "" {
		t.Fatal("missing separate operation notice")
	}
	app.applyStatus(statusResult{err: errors.New("service pipe closed")})
	if view := app.connectionView(); view.warning != reconnectWarning || app.canChangeProfile() {
		t.Fatalf("failed poll dropped known reconnect state: %+v", view)
	}
	app.applyStatus(statusResult{reply: vpncontrol.Reply{State: "failed", Profile: app.profile, Failure: "avp-client: automatic VPN recovery exhausted"}})
	if issue := app.currentIssue(); issue != recoveryExhaustedIssue {
		t.Fatalf("reconnect exhaustion shown as %v", issue)
	}
	app.applyStatus(statusResult{reply: vpncontrol.Reply{State: "connected", Profile: app.profile}})
	if view := app.connectionView(); view.warning != "" || view.busy() || app.currentIssue() != noVPNIssue {
		t.Fatalf("recovered tunnel still shows error or warning: %+v", view)
	}
}

func TestConnectionErrorRecoveryAndSafeDetails(t *testing.T) {
	app := application{profile: `C:\Profiles\Home\client.json`}
	id := app.beginConnection(requestConnect)
	sensitive := "adaptivevpn://invite#test-secret"
	app.applyConnectionResult(connectionResult{id: id, err: fmt.Errorf("%w: %s", vpncontrol.ErrInvalidProfile, sensitive)})
	app.applyStatus(statusResult{generation: app.statusGeneration, reply: vpncontrol.Reply{State: "disconnected"}})
	if action, _ := app.primaryAction(); action != changeProfileAction {
		t.Fatalf("invalid profile recovery action = %v", action)
	}
	if issue := app.currentIssue(); strings.Contains(app.connectionNotice(issue)+app.diagnosticDetails(issue), sensitive) {
		t.Fatal("profile failure exposed a secret")
	}
	app.connectionIssue, app.issueRequest = noVPNIssue, noConnectionRequest
	app.applyStatus(statusResult{generation: app.statusGeneration, reply: vpncontrol.Reply{State: "failed", Profile: app.profile, Failure: "avp-client: policy authentication failed: " + sensitive}})
	issue := app.currentIssue()
	if issue != authenticationIssue || strings.Contains(app.connectionNotice(issue)+app.diagnosticDetails(issue), sensitive) {
		t.Fatalf("TLS failure must show a safe explanation, got %v", issue)
	}
}
