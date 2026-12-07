package main

import (
	"strings"
	"testing"

	"adaptivevpn/internal/policy"
	"adaptivevpn/internal/setup"
)

func TestAdminConfirmationUsesCommandTarget(t *testing.T) {
	for _, tt := range []struct {
		destination, port, label string
	}{
		{"lab-a", "02222", "VPS  lab-a · SSH 2222"},
		{"test@lab-b", "", "VPS  test@lab-b"},
	} {
		view := adminView{target: tt.destination, sshPort: tt.port}
		opts, ok := view.options()
		if !ok || adminTargetLabel(opts) != tt.label {
			t.Fatalf("target %q: options = %+v, label = %q", tt.destination, opts, adminTargetLabel(opts))
		}
		confirm := adminConfirmation(opts, "Остановить VPN-сервер?", "Устройства потеряют связь.")
		if !strings.Contains(confirm, "\r\n\r\n"+tt.label+"\r\n\r\n") {
			t.Fatalf("confirmation misses the command target: %q", confirm)
		}
	}
}

func TestAdminTargetChangeClearsResults(t *testing.T) {
	for _, tt := range []struct{ target, port string }{{"lab-b", "2222"}, {"lab-a", "2223"}} {
		app := application{
			admin: adminView{
				target: "lab-a", sshPort: "2222", serverOutput: "old server", profileDir: `C:\profile`,
				rules: policy.Document{Revision: 17}, timer: "enabled", rulesLoaded: true, rulesNotice: "old rules",
			},
			devices: deviceView{
				list: []setup.RegisteredDevice{{ID: "old-device"}}, loaded: true,
				invitation: &invitationQR{name: "old invitation"}, inviteNotice: "old result",
			},
		}
		if app.resetAdminTarget("lab-a", "2222") || app.devices.invitation == nil {
			t.Fatal("an unchanged target cleared its results")
		}
		if !app.resetAdminTarget(tt.target, tt.port) {
			t.Fatal("target change went unnoticed")
		}
		if app.admin.target != tt.target || app.admin.sshPort != tt.port || app.admin.serverOutput != "" ||
			app.admin.profileDir != "" || app.admin.rules.Revision != 0 || app.admin.timer != "" ||
			app.admin.rulesLoaded || app.admin.rulesNotice != "" {
			t.Fatalf("stale server results after changing the target: %+v", app.admin)
		}
		if len(app.devices.list) != 0 || app.devices.loaded || app.devices.invitation != nil || app.devices.inviteNotice != "" {
			t.Fatalf("stale device or invitation after changing the target: %+v", app.devices)
		}
	}
}
