// Package nm reads which interface carries the default route.
package nm

import (
	"context"
	"strings"

	"breadway.dev/breadpair/internal/executil"
)

// DefaultRouteDev is the interface the kernel sends the default route through.
// Used by status to show that internet did not move onto the P2P interface.
func DefaultRouteDev(ctx context.Context) (string, error) {
	out, err := executil.Output(ctx, "ip", "-4", "route", "show", "default")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			if f == "dev" && i+1 < len(fields) {
				return fields[i+1], nil
			}
		}
	}
	return "", nil
}
