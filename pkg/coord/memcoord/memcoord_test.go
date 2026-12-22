package memcoord_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mindmain/hok/pkg/coord/memcoord"
	"github.com/mindmain/hok/pkg/spi"
)

func TestQueueFullAndDoubleRelease(t *testing.T) {
	t.Parallel()

	c := memcoord.New()
	route := spi.QualifiedID{Namespace: "global", ID: "r1"}
	policy := spi.ConcurrencyPolicy{Concurrency: 1, QueueSize: 1}

	t1, err := c.Admit(route, policy)
	if err != nil {
		t.Fatalf("first Admit failed: %v", err)
	}
	t2, err := c.Admit(route, policy)
	if err != nil {
		t.Fatalf("second Admit failed: %v", err)
	}
	if _, err := c.Admit(route, policy); !errors.Is(err, spi.ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got: %v", err)
	}

	// Double release must not free another caller's slot.
	t1.Release()
	t1.Release()

	t3, err := c.Admit(route, policy)
	if err != nil {
		t.Fatalf("expected Admit after release to succeed: %v", err)
	}
	if _, err := c.Admit(route, policy); !errors.Is(err, spi.ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull after double release guard, got: %v", err)
	}
	t2.Release()
	t3.Release()
}

func TestKeyedLockSerializationParallelismAndGC(t *testing.T) {
	t.Parallel()

	c := memcoord.New()
	route := spi.QualifiedID{Namespace: "global", ID: "r1"}
	policy := spi.ConcurrencyPolicy{Concurrency: 8, QueueSize: 32}

	// Same key must strictly serialize.
	var activeSame atomic.Int32
	var maxSame atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			tkt, err := c.Admit(route, policy)
			if err != nil {
				t.Errorf("Admit failed: %v", err)
				return
			}
			lease, err := c.Acquire(context.Background(), route, policy, tkt, "task-1")
			if err != nil {
				t.Errorf("Acquire failed: %v", err)
				return
			}
			cur := activeSame.Add(1)
			for {
				prev := maxSame.Load()
				if cur <= prev || maxSame.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			activeSame.Add(-1)
			lease.Release()
			lease.Release() // idempotent
		})
	}
	wg.Wait()

	if maxSame.Load() != 1 {
		t.Fatalf("expected max concurrency 1 for identical lock_key, got %d", maxSame.Load())
	}
	if got := c.ActiveKeyCount(); got != 0 {
		t.Fatalf("expected keyed lock map to be GC'd to 0, got %d", got)
	}

	// Distinct keys must run concurrently.
	bothInside := make(chan struct{}, 2)
	releaseBoth := make(chan struct{})
	for _, key := range []string{"task-A", "task-B"} {
		wg.Go(func() {
			tkt, err := c.Admit(route, policy)
			if err != nil {
				t.Errorf("Admit failed: %v", err)
				return
			}
			lease, err := c.Acquire(context.Background(), route, policy, tkt, key)
			if err != nil {
				t.Errorf("Acquire failed: %v", err)
				return
			}
			bothInside <- struct{}{}
			<-releaseBoth
			lease.Release()
		})
	}

	for range 2 {
		select {
		case <-bothInside:
		case <-time.After(2 * time.Second):
			close(releaseBoth)
			t.Fatalf("distinct lock keys did not run concurrently")
		}
	}
	close(releaseBoth)
	wg.Wait()

	if got := c.ActiveKeyCount(); got != 0 {
		t.Fatalf("expected keyed lock map to be GC'd to 0, got %d", got)
	}
}

func TestAcquireCancellationReleasesTicketAndKeyRef(t *testing.T) {
	t.Parallel()

	c := memcoord.New()
	route := spi.QualifiedID{Namespace: "global", ID: "r1"}
	policy := spi.ConcurrencyPolicy{Concurrency: 1, QueueSize: 1}

	t1, err := c.Admit(route, policy)
	if err != nil {
		t.Fatalf("Admit 1 failed: %v", err)
	}
	l1, err := c.Acquire(context.Background(), route, policy, t1, "k1")
	if err != nil {
		t.Fatalf("Acquire 1 failed: %v", err)
	}

	t2, err := c.Admit(route, policy)
	if err != nil {
		t.Fatalf("Admit 2 failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Acquire(ctx, route, policy, t2, "k1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got: %v", err)
	}

	// Ticket 2 must have been released so a new Admit succeeds immediately.
	t3, err := c.Admit(route, policy)
	if err != nil {
		t.Fatalf("expected Admit after canceled Acquire to succeed: %v", err)
	}
	t3.Release()
	l1.Release()

	if got := c.ActiveKeyCount(); got != 0 {
		t.Fatalf("expected 0 active keys, got %d", got)
	}
}
