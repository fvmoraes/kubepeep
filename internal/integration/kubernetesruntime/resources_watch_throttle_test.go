package kubernetesruntime

import (
	"context"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/throttle"
)

// The initial watch snapshot fan-out must advertise itself as background work
// so the shared unary rate limiter serves the interactive first-page
// collection first (incident PH3-1500).
func TestWatchListContextMarksSnapshotFanOutAsBackground(t *testing.T) {
	if class := throttle.ClassOf(watchListContext(context.Background())); class != throttle.Background {
		t.Fatalf("watch snapshot context class = %v, want background", class)
	}
	if class := throttle.ClassOf(context.Background()); class != throttle.Interactive {
		t.Fatalf("unmarked context class = %v, want interactive", class)
	}
}
