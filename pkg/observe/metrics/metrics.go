// Package metrics implements a lock-free atomic spi.RunObserver exposing JSON snapshots.
package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/mindmain/hok/pkg/spi"
)

// Snapshot is an immutable point-in-time view of engine counters.
type Snapshot struct {
	RunsAccepted     int64 `json:"runs_accepted"`
	RunsRejected     int64 `json:"runs_rejected"`
	RunsCompleted    int64 `json:"runs_completed"`
	RunsFailed       int64 `json:"runs_failed"`
	InFlight         int64 `json:"in_flight"`
	NodesExecuted    int64 `json:"nodes_executed"`
	ActionsExecuted  int64 `json:"actions_executed"`
	ReloadsSucceeded int64 `json:"reloads_succeeded"`
	ReloadsFailed    int64 `json:"reloads_failed"`
}

// Collector tracks engine lifecycle metrics using lock-free atomic counters.
type Collector struct {
	runsAccepted     atomic.Int64
	runsRejected     atomic.Int64
	runsCompleted    atomic.Int64
	runsFailed       atomic.Int64
	inFlight         atomic.Int64
	nodesExecuted    atomic.Int64
	actionsExecuted  atomic.Int64
	reloadsSucceeded atomic.Int64
	reloadsFailed    atomic.Int64
}

// New returns a zeroed metrics Collector.
func New() *Collector {
	return &Collector{}
}

// OnEvent updates counters according to ev.Type.
func (c *Collector) OnEvent(_ context.Context, ev spi.RunEvent) {
	switch ev.Type {
	case spi.EventRunAccepted:
		c.runsAccepted.Add(1)
	case spi.EventRunRejected:
		c.runsRejected.Add(1)
	case spi.EventRunStarted:
		c.inFlight.Add(1)
	case spi.EventRunCompleted:
		c.inFlight.Add(-1)
		c.runsCompleted.Add(1)
	case spi.EventRunFailed:
		c.inFlight.Add(-1)
		c.runsFailed.Add(1)
	case spi.EventNodeExecuted:
		c.nodesExecuted.Add(1)
	case spi.EventActionExecuted:
		c.actionsExecuted.Add(1)
	case spi.EventReloadSucceeded:
		c.reloadsSucceeded.Add(1)
	case spi.EventReloadFailed:
		c.reloadsFailed.Add(1)
	}
}

// Snapshot returns a copy of the current counter values.
func (c *Collector) Snapshot() Snapshot {
	return Snapshot{
		RunsAccepted:     c.runsAccepted.Load(),
		RunsRejected:     c.runsRejected.Load(),
		RunsCompleted:    c.runsCompleted.Load(),
		RunsFailed:       c.runsFailed.Load(),
		InFlight:         c.inFlight.Load(),
		NodesExecuted:    c.nodesExecuted.Load(),
		ActionsExecuted:  c.actionsExecuted.Load(),
		ReloadsSucceeded: c.reloadsSucceeded.Load(),
		ReloadsFailed:    c.reloadsFailed.Load(),
	}
}

// HTTPHandler returns an http.Handler serving Snapshot as application/json.
func (c *Collector) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(c.Snapshot())
	})
}
