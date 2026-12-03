package windowsnet

import (
	"errors"
	"fmt"
	"io"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
)

// BlockOutboundIPv6 uses a dynamic WFP session, so closing the worker also
// releases the filter when its normal cleanup cannot run.
func BlockOutboundIPv6() (_ io.Closer, err error) {
	layer, err := windows.GenerateGUID()
	if err != nil {
		return nil, err
	}
	filter, err := windows.GenerateGUID()
	if err != nil {
		return nil, err
	}
	session, err := wf.New(&wf.Options{Name: "AdaptiveVPN IPv6 guard", Dynamic: true})
	if err != nil {
		return nil, fmt.Errorf("open the IPv6 firewall session: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, session.Close())
		}
	}()
	sublayer := wf.SublayerID(layer)
	if err := session.AddSublayer(&wf.Sublayer{ID: sublayer, Name: "AdaptiveVPN IPv6", Weight: 0xffff}); err != nil {
		return nil, fmt.Errorf("create the IPv6 firewall sublayer: %w", err)
	}
	if err := session.AddRule(&wf.Rule{
		ID: wf.RuleID(filter), Name: "AdaptiveVPN block outbound IPv6", Layer: wf.LayerOutboundIPPacketV6,
		Sublayer: sublayer, Action: wf.ActionBlock, HardAction: true,
		Conditions: []*wf.Match{{Field: wf.FieldFlags, Op: wf.MatchTypeFlagsNoneSet, Value: wf.ConditionFlagIsLoopback}},
	}); err != nil {
		return nil, fmt.Errorf("block outbound IPv6: %w", err)
	}
	return session, nil
}
