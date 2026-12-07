package main

import "testing"

func TestFitWindowToMonitorWorkArea(t *testing.T) {
	for _, tt := range []struct {
		name         string
		bounds, work rect
		want         rect
	}{
		{"Full HD at 200 percent", rect{50, 20, 1978, 1404}, rect{0, 0, 1920, 984}, rect{0, 0, 1920, 984}},
		{"secondary monitor left of primary", rect{-1450, 560, -50, 1450}, rect{-1600, 0, 0, 860}, rect{-1450, 0, -50, 860}},
		{"window already inside work area", rect{40, 100, 1000, 790}, rect{0, 0, 1920, 1040}, rect{40, 100, 1000, 790}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := fitWindow(tt.bounds, tt.work); got != tt.want {
				t.Errorf("window bounds = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestContentHeightIncludesExpandedDiagnostics(t *testing.T) {
	app := application{profile: `C:\Profiles\Office\client.json`}
	closed := app.contentHeight()
	app.diagnosticsOpen = true
	if open := app.contentHeight(); open <= closed || open < app.diagnosticsTop()+diagnosticHeight {
		t.Fatalf("expanded diagnostics height = %d, closed height = %d", open, closed)
	}
}

func TestContrastUsesWindowsColorPairs(t *testing.T) {
	colors := contrastPalette()
	if !colors.contrast || colors.background != systemColor(5) || colors.text != systemColor(8) ||
		colors.mint != systemColor(13) || colors.onMint != systemColor(14) ||
		colors.active != colors.mint || colors.activeText != colors.onMint {
		t.Fatalf("contrast palette does not use Windows color pairs: %+v", colors)
	}
}
