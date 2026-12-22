// Package memcoord implements an in-memory spi.Coordinator providing bounded route
// queues, concurrency semaphores, and reference-counted keyed mutexes.
package memcoord

import (
	"context"
	"fmt"
	"sync"

	"golang.org/x/sync/semaphore"

	"github.com/mindmain/hok/pkg/spi"
)

type routeLimiter struct {
	policy  spi.ConcurrencyPolicy
	admitCh chan struct{}
	sem     *semaphore.Weighted
}

type keyLock struct {
	ch   chan struct{}
	refs int
}

// Coordinator enforces per-route admission, concurrency limits, and keyed locking in memory.
type Coordinator struct {
	routeMu sync.Mutex
	routes  map[spi.QualifiedID]*routeLimiter

	keyMu sync.Mutex
	keys  map[string]*keyLock
}

// New returns an empty in-memory Coordinator.
func New() *Coordinator {
	return &Coordinator{
		routes: make(map[spi.QualifiedID]*routeLimiter),
		keys:   make(map[string]*keyLock),
	}
}

func normalizePolicy(p spi.ConcurrencyPolicy) spi.ConcurrencyPolicy {
	if p.Concurrency <= 0 {
		p.Concurrency = 1
	}
	if p.QueueSize < 0 {
		p.QueueSize = 0
	}
	return p
}

func (c *Coordinator) limiterFor(routeID spi.QualifiedID, policy spi.ConcurrencyPolicy) *routeLimiter {
	norm := normalizePolicy(policy)

	c.routeMu.Lock()
	defer c.routeMu.Unlock()
	if rl, ok := c.routes[routeID]; ok && rl.policy.Concurrency == norm.Concurrency && rl.policy.QueueSize == norm.QueueSize {
		return rl
	}
	rl := &routeLimiter{
		policy:  norm,
		admitCh: make(chan struct{}, norm.Concurrency+norm.QueueSize),
		sem:     semaphore.NewWeighted(int64(norm.Concurrency)),
	}
	c.routes[routeID] = rl
	return rl
}

// Admit performs a non-blocking queue admission check for routeID.
// Returns spi.ErrQueueFull immediately when concurrency + queue_size is saturated.
func (c *Coordinator) Admit(routeID spi.QualifiedID, policy spi.ConcurrencyPolicy) (spi.Ticket, error) {
	rl := c.limiterFor(routeID, policy)
	select {
	case rl.admitCh <- struct{}{}:
		return &ticket{rl: rl}, nil
	default:
		return nil, fmt.Errorf("%w: route %s", spi.ErrQueueFull, routeID)
	}
}

// Acquire takes ownership of ticket, waits for lockKey (if non-empty) and then the
// route concurrency semaphore, honoring ctx cancellation.
// Acquiring lockKey before the concurrency semaphore avoids head-of-line blocking.
func (c *Coordinator) Acquire(
	ctx context.Context,
	routeID spi.QualifiedID,
	policy spi.ConcurrencyPolicy,
	t spi.Ticket,
	lockKey string,
) (spi.Lease, error) {
	if t == nil {
		var err error
		t, err = c.Admit(routeID, policy)
		if err != nil {
			return nil, err
		}
	}

	mt, ok := t.(*ticket)
	if !ok {
		t.Release()
		return nil, fmt.Errorf("memcoord: unexpected ticket type %T", t)
	}

	var kl *keyLock
	if lockKey != "" {
		var err error
		kl, err = c.acquireKey(ctx, lockKey)
		if err != nil {
			mt.Release()
			return nil, err
		}
	}

	if err := mt.rl.sem.Acquire(ctx, 1); err != nil {
		if kl != nil {
			c.releaseKey(lockKey, kl, true)
		}
		mt.Release()
		return nil, err
	}

	return &lease{
		coord:   c,
		rl:      mt.rl,
		ticket:  mt,
		lockKey: lockKey,
		kl:      kl,
	}, nil
}

// ActiveKeyCount returns the number of currently tracked keyed locks.
// After all leases finish, this must return 0.
func (c *Coordinator) ActiveKeyCount() int {
	c.keyMu.Lock()
	defer c.keyMu.Unlock()
	return len(c.keys)
}

func (c *Coordinator) acquireKey(ctx context.Context, key string) (*keyLock, error) {
	c.keyMu.Lock()
	kl, ok := c.keys[key]
	if !ok {
		kl = &keyLock{ch: make(chan struct{}, 1)}
		kl.ch <- struct{}{}
		c.keys[key] = kl
	}
	kl.refs++
	c.keyMu.Unlock()

	select {
	case <-kl.ch:
		return kl, nil
	case <-ctx.Done():
		c.releaseKey(key, kl, false)
		return nil, ctx.Err()
	}
}

func (c *Coordinator) releaseKey(key string, kl *keyLock, held bool) {
	if held {
		kl.ch <- struct{}{}
	}
	c.keyMu.Lock()
	kl.refs--
	if kl.refs == 0 {
		delete(c.keys, key)
	}
	c.keyMu.Unlock()
}

type ticket struct {
	rl   *routeLimiter
	once sync.Once
}

func (t *ticket) Release() {
	t.once.Do(func() {
		<-t.rl.admitCh
	})
}

type lease struct {
	coord   *Coordinator
	rl      *routeLimiter
	ticket  *ticket
	lockKey string
	kl      *keyLock
	once    sync.Once
}

func (l *lease) Release() {
	l.once.Do(func() {
		l.rl.sem.Release(1)
		if l.kl != nil {
			l.coord.releaseKey(l.lockKey, l.kl, true)
		}
		l.ticket.Release()
	})
}
