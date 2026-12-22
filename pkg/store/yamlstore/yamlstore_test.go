package yamlstore_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mindmain/hok/pkg/spi"
	"github.com/mindmain/hok/pkg/store/yamlstore"
)

func TestLoadGroupedEnvelopeAndOverlay(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	baseDir := filepath.Join(dir, "base")
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}

	baseFile1 := `namespace: clickup
funcs:
  is_ready:
    params: ["s"]
    expr: 's == "ready"'
commands:
  notify:
    type: exec
    spec:
      bin: /bin/echo
steps:
  start:
    spec:
      command_ref: notify
      next_ref: stop
`
	baseFile2 := `---
kind: route
type: http
id: webhook
namespace: clickup
spec:
  path: /webhooks/clickup
  entry_ref: start
---
- kind: transform
  type: custom
  id: norm
  namespace: clickup
  spec:
    field: body
`
	overlayFile := `namespace: clickup
commands:
  notify:
    type: gofunc
    spec:
      handler: mock_notify
`

	if err := os.WriteFile(filepath.Join(baseDir, "01_base.yaml"), []byte(baseFile1), 0o644); err != nil {
		t.Fatalf("write baseFile1 failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(baseDir, "02_extra.yml"), []byte(baseFile2), 0o644); err != nil {
		t.Fatalf("write baseFile2 failed: %v", err)
	}
	overlayPath := filepath.Join(dir, "overlay.yaml")
	if err := os.WriteFile(overlayPath, []byte(overlayFile), 0o644); err != nil {
		t.Fatalf("write overlay failed: %v", err)
	}

	st := yamlstore.New([]string{baseDir}, overlayPath)
	resources, err := st.Load(context.Background())
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	byKey := make(map[spi.ResourceKey]spi.RawResource, len(resources))
	for _, r := range resources {
		byKey[r.Key()] = r
	}

	notify, ok := byKey[spi.ResourceKey{Namespace: "clickup", Kind: spi.KindCommand, ID: "notify"}]
	if !ok {
		t.Fatalf("expected clickup.command.notify")
	}
	if notify.Type != "gofunc" {
		t.Fatalf("expected overlay to replace notify type with gofunc, got %q", notify.Type)
	}

	if _, ok := byKey[spi.ResourceKey{Namespace: "clickup", Kind: spi.ResourceKind("transform"), ID: "norm"}]; !ok {
		t.Fatalf("expected custom transform resource from list document")
	}

	fn := byKey[spi.ResourceKey{Namespace: "clickup", Kind: spi.KindFunc, ID: "is_ready"}]
	var fnSpec struct {
		Params []string `yaml:"params"`
		Expr   string   `yaml:"expr"`
	}
	if err := fn.Spec.Decode(&fnSpec); err != nil {
		t.Fatalf("decode func spec failed: %v", err)
	}
	if fnSpec.Expr != `s == "ready"` {
		t.Fatalf("unexpected func expr: %q", fnSpec.Expr)
	}
}

func TestStrictUnknownFieldsAndDuplicateInSameLayer(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	unknownTop := filepath.Join(dir, "unknown_top.yaml")
	if err := os.WriteFile(unknownTop, []byte("namespace: global\nbogus_key: 123\n"), 0o644); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if _, err := yamlstore.New([]string{unknownTop}).Load(context.Background()); err == nil || !strings.Contains(err.Error(), "bogus_key") {
		t.Fatalf("expected unknown top-level field error, got: %v", err)
	}

	unknownSpec := filepath.Join(dir, "unknown_spec.yaml")
	if err := os.WriteFile(unknownSpec, []byte("commands:\n  c1:\n    type: exec\n    spec:\n      binn: /bin/echo\n"), 0o644); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	items, err := yamlstore.New([]string{unknownSpec}).Load(context.Background())
	if err != nil {
		t.Fatalf("Load unexpected error: %v", err)
	}
	var cmdSpec struct {
		Bin string `yaml:"bin"`
	}
	if err := items[0].Spec.Decode(&cmdSpec); err == nil || !strings.Contains(err.Error(), "binn") {
		t.Fatalf("expected strict KnownFields error on binn, got: %v", err)
	}

	dupFile := filepath.Join(dir, "dup.yaml")
	dupContent := `---
kind: command
type: exec
id: dup_cmd
spec:
  bin: /bin/echo
---
kind: command
type: exec
id: dup_cmd
spec:
  bin: /bin/true
`
	if err := os.WriteFile(dupFile, []byte(dupContent), 0o644); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if _, err := yamlstore.New([]string{dupFile}).Load(context.Background()); err == nil || !strings.Contains(err.Error(), "duplicate resource") {
		t.Fatalf("expected duplicate resource error within same layer, got: %v", err)
	}
}
