package setup

import (
	"fmt"
	"strings"
	"testing"
	"text/tabwriter"
)

func TestParseDeviceTable(t *testing.T) {
	var output strings.Builder
	table := tabwriter.NewWriter(&output, 0, 0, 2, ' ', 0)
	firstID, secondID := strings.Repeat("a", 64), strings.Repeat("b", 64)
	fmt.Fprintln(table, "ID\tNAME\tIPV4\tSTATE\tREVOKED_AT_UTC")
	fmt.Fprintf(table, "%s\tДомашний  Android\t10.73.1.1\tregistered\t-\n", firstID)
	fmt.Fprintf(table, "%s\tСтарый телефон\t10.73.1.2\trevoked\t2026-12-04T10:20:30Z\n", secondID)
	if err := table.Flush(); err != nil {
		t.Fatal(err)
	}
	list, err := parseDeviceTable(strings.NewReader(strings.ReplaceAll(output.String(), "\n", "\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != firstID || list[0].Name != "Домашний  Android" || list[0].IPv4.String() != "10.73.1.1" || list[0].Revoked || list[1].ID != secondID || !list[1].Revoked {
		t.Fatalf("unexpected records: %+v", list)
	}
	if _, err := parseDeviceTable(strings.NewReader(strings.Replace(output.String(), secondID, firstID, 1))); err == nil {
		t.Fatal("duplicate ID was accepted")
	}
	if _, err := parseDeviceTable(strings.NewReader(strings.Replace(output.String(), "revoked ", "unknown ", 1))); err == nil {
		t.Fatal("unknown state was accepted")
	}
}
