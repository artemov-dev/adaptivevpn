package setup

import (
	"bytes"
	"context"
	"io"

	"adaptivevpn/internal/policy"
)

// ReadPolicy reads the currently installed rules using the administrative SSH path.
func ReadPolicy(ctx context.Context, opts SSHOptions) (policy.Document, error) {
	var output bytes.Buffer
	if err := ManagePolicy(ctx, opts, "show", "", nil, &output, io.Discard); err != nil {
		return policy.Document{}, err
	}
	return policy.Decode(&output)
}
