package splitroute

import (
	"net/netip"
	"slices"
	"testing"
)

func TestPlanIPv4(t *testing.T) {
	tests := []struct {
		name       string
		input      []string
		wantDirect []string
		wantTunnel []string
	}{
		{
			name:       "empty exceptions",
			wantDirect: []string{},
			wantTunnel: []string{"0.0.0.0/0"},
		},
		{
			name:       "complete address space",
			input:      []string{"128.0.0.0/1", "0.0.0.0/1"},
			wantDirect: []string{"0.0.0.0/0"},
			wantTunnel: []string{},
		},
		{
			name:       "overlaps and adjacency",
			input:      []string{"64.0.0.0/2", "0.0.0.0/3", "0.0.0.0/2", "64.0.0.0/2", "192.0.0.0/2"},
			wantDirect: []string{"0.0.0.0/1", "192.0.0.0/2"},
			wantTunnel: []string{"128.0.0.0/2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := PlanIPv4(parsePrefixes(tt.input))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(plan.Direct, parsePrefixes(tt.wantDirect)) {
				t.Errorf("direct = %v, want %v", plan.Direct, tt.wantDirect)
			}
			if !slices.Equal(plan.Tunnel, parsePrefixes(tt.wantTunnel)) {
				t.Errorf("tunnel = %v, want %v", plan.Tunnel, tt.wantTunnel)
			}
		})
	}
}

func TestPlanIPv4RoundTripAtAddressSpaceEdges(t *testing.T) {
	input := parsePrefixes([]string{"0.0.0.0/32", "255.255.255.255/32"})
	plan, err := PlanIPv4(input)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Direct, input) || len(plan.Tunnel) != 62 {
		t.Fatalf("unexpected cover: %+v", plan)
	}
	inverse, err := PlanIPv4(plan.Tunnel)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(inverse.Tunnel, input) {
		t.Errorf("plan complement round trip = %v, want %v", inverse.Tunnel, input)
	}
}

func TestPlanIPv4RejectsInvalidInput(t *testing.T) {
	for _, prefix := range []netip.Prefix{
		{},
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("::ffff:192.0.2.0/120"),
		netip.MustParsePrefix("192.0.2.1/24"),
	} {
		if _, err := PlanIPv4([]netip.Prefix{prefix}); err == nil {
			t.Errorf("PlanIPv4 accepted %v", prefix)
		}
	}
}

func parsePrefixes(values []string) []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	return prefixes
}
