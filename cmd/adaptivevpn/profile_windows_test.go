package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"adaptivevpn/internal/vpncontrol"
)

func TestPrimaryConnectionAction(t *testing.T) {
	selected := `C:\Profiles\Home\client.json`
	active := `C:\Profiles\Work\client.json`
	serviceErr := errors.New("service unavailable")
	tests := []struct {
		name, state, selected, active string
		statusErr                     error
		action                        connectionAction
		shown                         string
	}{
		{name: "first launch", action: addProfileAction},
		{name: "first launch without service", statusErr: serviceErr, action: addProfileAction},
		{name: "checking service with selected profile", selected: selected, action: waitForStatusAction, shown: selected},
		{name: "selected profile", state: "disconnected", selected: selected, action: connectAction, shown: selected},
		{name: "selected profile without service", selected: selected, statusErr: serviceErr, action: checkServiceAction, shown: selected},
		{name: "active CLI profile", state: "connected", selected: selected, active: active, action: disconnectAction, shown: active},
		{name: "reconnecting without saved profile", state: "reconnecting", active: active, action: disconnectAction, shown: active},
		{name: "disconnecting", state: "disconnecting", selected: selected, active: active, action: waitForDisconnectAction, shown: active},
		{name: "previous profile after disconnect", state: "disconnected", selected: selected, active: active, action: connectAction, shown: selected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := application{profile: tt.selected, status: vpncontrol.Reply{State: tt.state, Profile: tt.active}, statusErr: tt.statusErr}
			if action, _ := app.primaryAction(); action != tt.action {
				t.Errorf("primary action = %v, want %v", action, tt.action)
			}
			if path := app.shownProfile(); path != tt.shown {
				t.Errorf("shown profile = %q, want %q", path, tt.shown)
			}
		})
	}
}

func TestProfileDisplayName(t *testing.T) {
	for path, want := range map[string]string{
		`C:\Profiles\Home.json`:                 "Home",
		`C:\Profiles\Work & office\CLIENT.JSON`: "Work & office",
		`C:\client.json`:                        "Профиль AdaptiveVPN",
		`C:\Profiles\invite-home\client.json`:   "invite-home",
		filepath.Join(t.TempDir(), "invite-"+strings.Repeat("a", 64), "client.json"): "Профиль AdaptiveVPN",
	} {
		if name := profileDisplayName(path); name != want {
			t.Errorf("display name for %q = %q, want %q", path, name, want)
		}
	}
}
