package metrics_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mindmain/hok/pkg/observe/metrics"
	"github.com/mindmain/hok/pkg/spi"
)

func TestCollectorTracksEventsAndServesJSON(t *testing.T) {
	t.Parallel()

	c := metrics.New()
	ctx := context.Background()
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventRunAccepted})
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventRunStarted})
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventNodeExecuted})
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventActionExecuted})
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventRunCompleted})
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventRunRejected})
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventReloadSucceeded})
	c.OnEvent(ctx, spi.RunEvent{Type: spi.EventReloadFailed})

	rec := httptest.NewRecorder()
	c.HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var snap metrics.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal metrics failed: %v", err)
	}
	if snap.RunsAccepted != 1 || snap.RunsCompleted != 1 || snap.InFlight != 0 || snap.RunsRejected != 1 || snap.ReloadsSucceeded != 1 || snap.ReloadsFailed != 1 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}
