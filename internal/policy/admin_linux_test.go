//go:build linux

package policy

import (
	"bytes"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPolicyStoreConcurrentEdits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Filename)
	start := Document{SchemaVersion: 1, Revision: 1, RUDate: "2026-11-29",
		RUIPv4: []netip.Prefix{netip.MustParsePrefix("2.56.24.0/23")}, ExcludedApps: []string{}}
	if err := Write(path, start); err != nil {
		t.Fatal(err)
	}
	names := []string{"dev.example.video", "dev.example.bank"}
	results := make(chan error, len(names))
	for _, name := range names {
		go func() { results <- Admin(t.Context(), dir, []string{"add-app", name}, io.Discard) }()
	}
	for range names {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err := Admin(t.Context(), dir, []string{"add-app", names[0]}, io.Discard); err != nil {
		t.Fatal(err)
	}
	doc, err := Read(path)
	if err != nil || doc.Revision != 3 || !slices.Equal(doc.ExcludedApps, []string{names[1], names[0]}) ||
		!slices.Equal(doc.RUIPv4, start.RUIPv4) {
		t.Fatalf("lost or duplicated an edit: %+v, %v", doc, err)
	}
	var apps bytes.Buffer
	if err := Admin(t.Context(), dir, []string{"list-apps"}, &apps); err != nil {
		t.Fatal(err)
	}
	if want := names[1] + "\n" + names[0] + "\n"; apps.String() != want {
		t.Fatalf("list-apps printed %q, want %q", apps.String(), want)
	}
	for _, name := range names {
		if err := Admin(t.Context(), dir, []string{"remove-app", name}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	doc, err = Read(path)
	if err != nil || doc.Revision != 5 || doc.ExcludedApps == nil || len(doc.ExcludedApps) != 0 {
		t.Fatalf("unexpected policy after removals: %+v, %v", doc, err)
	}
	apps.Reset()
	if err := Admin(t.Context(), dir, []string{"list-apps"}, &apps); err != nil || apps.Len() != 0 {
		t.Fatalf("list-apps on an empty list printed %q, error %v", apps.String(), err)
	}
	bad := doc
	bad.RUIPv4 = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}
	if err := Write(path, bad); err == nil {
		t.Fatal("invalid update succeeded")
	}
	retained, err := Read(path)
	if err != nil || retained.Revision != doc.Revision || !retained.SameRules(doc) {
		t.Fatalf("invalid update replaced the active policy: %+v, %v", retained, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected policy permissions: %v, %v", info, err)
	}
}
