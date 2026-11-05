package freshness

import (
	"testing"
	"time"

	common "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
)

func TestOf(t *testing.T) {
	const (
		now        = int64(10 * time.Second)
		staleAfter = 500 * time.Millisecond
	)
	tests := []struct {
		name   string
		source int64
		want   common.Freshness
	}{
		{"zero is missing", 0, common.Freshness_FRESHNESS_MISSING},
		{"9.6 s fresh", int64(9600 * time.Millisecond), common.Freshness_FRESHNESS_FRESH},
		{"9.5 s exactly staleAfter is fresh", int64(9500 * time.Millisecond), common.Freshness_FRESHNESS_FRESH},
		{"9.4 s stale", int64(9400 * time.Millisecond), common.Freshness_FRESHNESS_STALE},
		{"10.1 s future is fresh", int64(10100 * time.Millisecond), common.Freshness_FRESHNESS_FRESH},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Of(tc.source, now, staleAfter); got != tc.want {
				t.Fatalf("Of(%d) = %v, want %v", tc.source, got, tc.want)
			}
		})
	}
}
