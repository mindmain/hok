// Package multiobs fans out spi.RunObserver events to multiple observers.
package multiobs

import (
	"context"
	"slices"

	"github.com/mindmain/hok/pkg/spi"
)

// Observer forwards every event to each configured child observer in order.
type Observer struct {
	observers []spi.RunObserver
}

// New constructs a composite observer ignoring nil entries.
func New(observers ...spi.RunObserver) *Observer {
	filtered := make([]spi.RunObserver, 0, len(observers))
	for _, obs := range observers {
		if obs != nil {
			filtered = append(filtered, obs)
		}
	}
	return &Observer{observers: slices.Clone(filtered)}
}

// OnEvent delivers ev to every registered observer.
func (o *Observer) OnEvent(ctx context.Context, ev spi.RunEvent) {
	for _, obs := range o.observers {
		obs.OnEvent(ctx, ev)
	}
}
