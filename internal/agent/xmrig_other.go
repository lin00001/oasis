//go:build !windows

package agent

import (
	"context"

	"github.com/oasis-ops/oasis/pkg/protocol"
)

func externalXmrigMetrics(ctx context.Context) []protocol.MinerInstanceMetrics {
	return nil
}
