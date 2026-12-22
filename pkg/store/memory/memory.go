// Package memory provides thread-safe in-memory RawResourceStore implementations
// and overlay chaining for Go library consumers and unit tests.
package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/mindmain/hok/pkg/spi"
)

// Store is a thread-safe in-memory implementation of spi.RawResourceStore.
type Store struct {
	mu        sync.RWMutex
	resources []spi.RawResource
}

// New returns a Store initialized with copies of resources.
func New(resources ...spi.RawResource) *Store {
	s := &Store{}
	s.Replace(resources...)
	return s
}

// Add appends resources to the store.
func (s *Store) Add(resources ...spi.RawResource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range resources {
		s.resources = append(s.resources, cloneResource(r))
	}
}

// Replace atomically replaces all resources held by the store.
func (s *Store) Replace(resources ...spi.RawResource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resources = make([]spi.RawResource, len(resources))
	for i, r := range resources {
		s.resources[i] = cloneResource(r)
	}
}

// Load returns a defensive copy of all stored resources.
func (s *Store) Load(ctx context.Context) ([]spi.RawResource, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("memory store load aborted: %w", err)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]spi.RawResource, len(s.resources))
	for i, r := range s.resources {
		out[i] = cloneResource(r)
	}
	return out, nil
}

// Chain merges multiple RawResourceStore layers in order so later stores replace
// matching (Namespace, Kind, ID) entries from earlier stores.
func Chain(stores ...spi.RawResourceStore) spi.RawResourceStore {
	return &chainStore{stores: slices.Clone(stores)}
}

type chainStore struct {
	stores []spi.RawResourceStore
}

func (c *chainStore) Load(ctx context.Context) ([]spi.RawResource, error) {
	merged := make(map[spi.ResourceKey]spi.RawResource)
	order := make([]spi.ResourceKey, 0)

	for i, st := range c.stores {
		if st == nil {
			continue
		}
		items, err := st.Load(ctx)
		if err != nil {
			return nil, fmt.Errorf("load store layer %d: %w", i, err)
		}
		seen := make(map[spi.ResourceKey]string, len(items))
		for _, res := range items {
			key := res.Key()
			if prev, dup := seen[key]; dup {
				return nil, fmt.Errorf("duplicate resource %s in store layer %d (first: %s, duplicate: %s)", key, i, prev, res.Source)
			}
			seen[key] = res.Source
			if _, exists := merged[key]; !exists {
				order = append(order, key)
			}
			merged[key] = cloneResource(res)
		}
	}

	out := make([]spi.RawResource, 0, len(order))
	for _, k := range order {
		out = append(out, merged[k])
	}
	return out, nil
}

// NewResource constructs a RawResource encoding spec via strict JSON marshaling.
func NewResource(namespace string, kind spi.ResourceKind, driverType, id string, spec any) spi.RawResource {
	if namespace == "" {
		namespace = spi.DefaultNamespace
	}
	return spi.RawResource{
		Namespace: namespace,
		Kind:      kind,
		Type:      driverType,
		ID:        id,
		Spec:      ValueSpec(spec),
		Source:    fmt.Sprintf("memory:%s.%s.%s", namespace, kind, id),
	}
}

// JSONSpec wraps raw JSON bytes as a strict SpecDecoder (DisallowUnknownFields).
func JSONSpec(raw json.RawMessage) spi.SpecDecoder {
	return jsonSpecDecoder{raw: slices.Clone(raw)}
}

// ValueSpec wraps a Go struct or map by serializing it lazily as strict JSON during Decode.
func ValueSpec(v any) spi.SpecDecoder {
	return valueSpecDecoder{val: v}
}

type jsonSpecDecoder struct {
	raw json.RawMessage
}

func (d jsonSpecDecoder) Decode(target any) error {
	if len(bytes.TrimSpace(d.raw)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(d.raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return fmt.Errorf("decode JSON spec: %w", err)
	}
	return nil
}

type valueSpecDecoder struct {
	val any
}

func (d valueSpecDecoder) Decode(target any) error {
	if d.val == nil {
		return nil
	}
	data, err := json.Marshal(d.val)
	if err != nil {
		return fmt.Errorf("marshal value spec: %w", err)
	}
	return (jsonSpecDecoder{raw: data}).Decode(target)
}

func cloneResource(r spi.RawResource) spi.RawResource {
	r.Labels = maps.Clone(r.Labels)
	return r
}
