package memory_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mindmain/hok/pkg/spi"
	"github.com/mindmain/hok/pkg/store/memory"
)

func TestMemoryStoreChainAndStrictJSONSpec(t *testing.T) {
	t.Parallel()

	base := memory.New(
		memory.NewResource("global", spi.KindCommand, "exec", "notify", map[string]any{"bin": "/bin/echo"}),
		memory.NewResource("global", spi.KindStep, "", "s1", map[string]any{"command_ref": "notify"}),
	)
	overlay := memory.New(
		memory.NewResource("global", spi.KindCommand, "gofunc", "notify", map[string]any{"handler": "mock"}),
	)

	items, err := memory.Chain(base, overlay).Load(context.Background())
	if err != nil {
		t.Fatalf("Chain Load failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 merged resources, got %d", len(items))
	}
	if items[0].Type != "gofunc" {
		t.Fatalf("expected overlay replacement to gofunc, got %q", items[0].Type)
	}

	dec := memory.JSONSpec(json.RawMessage(`{"unknown":1}`))
	var target struct {
		Bin string `json:"bin"`
	}
	if err := dec.Decode(&target); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("expected DisallowUnknownFields error, got: %v", err)
	}
}
