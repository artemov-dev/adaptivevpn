// Package splitroute calculates destination-based VPN route sets.
package splitroute

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"math/bits"
	"net/netip"
	"slices"
)

type IPv4Plan struct {
	Direct []netip.Prefix `json:"direct"`
	Tunnel []netip.Prefix `json:"tunnel"`
}

// PlanIPv4 returns minimal, disjoint CIDR covers of the exceptions and their
// complement. The input must contain canonical IPv4 prefixes.
func PlanIPv4(exceptions []netip.Prefix) (IPv4Plan, error) {
	ranges := make([]addressRange, 0, len(exceptions))
	for i, prefix := range exceptions {
		if !prefix.Addr().Is4() || prefix != prefix.Masked() {
			return IPv4Plan{}, fmt.Errorf("exception %d: expected a canonical IPv4 prefix, got %v", i+1, prefix)
		}
		addr := prefix.Addr().As4()
		start := uint64(binary.BigEndian.Uint32(addr[:]))
		ranges = append(ranges, addressRange{start, start + 1<<(32-prefix.Bits())})
	}
	slices.SortFunc(ranges, func(a, b addressRange) int {
		return cmp.Compare(a.start, b.start)
	})

	merged := ranges[:0]
	for _, current := range ranges {
		if len(merged) == 0 || current.start > merged[len(merged)-1].end {
			merged = append(merged, current)
		} else {
			last := &merged[len(merged)-1]
			last.end = max(last.end, current.end)
		}
	}

	plan := IPv4Plan{Direct: []netip.Prefix{}, Tunnel: []netip.Prefix{}}
	var next uint64
	for _, direct := range merged {
		plan.Tunnel = appendCIDRs(plan.Tunnel, next, direct.start)
		plan.Direct = appendCIDRs(plan.Direct, direct.start, direct.end)
		next = direct.end
	}
	plan.Tunnel = appendCIDRs(plan.Tunnel, next, 1<<32)
	return plan, nil
}

// end is exclusive and can equal 2^32.
type addressRange struct {
	start, end uint64
}

func appendCIDRs(dst []netip.Prefix, start, end uint64) []netip.Prefix {
	for start < end {
		aligned := bits.TrailingZeros64(start)
		fits := bits.Len64(end-start) - 1
		hostBits := min(aligned, fits)
		var addr [4]byte
		binary.BigEndian.PutUint32(addr[:], uint32(start))
		dst = append(dst, netip.PrefixFrom(netip.AddrFrom4(addr), 32-hostBits))
		start += 1 << hostBits
	}
	return dst
}
