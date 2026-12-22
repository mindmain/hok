package httptrigger_test

import (
	"testing"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
	httptrigger "github.com/mindmain/hok/pkg/stdlib/triggers/http"
	"github.com/mindmain/hok/pkg/store/memory"
)

type stubCompileCtx struct {
	spi.ExprCompiler
	ns string
}

func (c stubCompileCtx) ResolveRef(ns string, _ spi.ResourceKind, ref string) (spi.QualifiedID, error) {
	if ns == "" {
		ns = c.ns
	}
	return spi.QualifiedID{Namespace: ns, ID: ref}, nil
}
func (c stubCompileCtx) Namespace() string { return c.ns }

func TestHTTPTriggerDefaultsAndValidation(t *testing.T) {
	t.Parallel()

	cs, err := exprvm.NewCompilerSet(nil, nil)
	if err != nil {
		t.Fatalf("NewCompilerSet failed: %v", err)
	}
	cctx := stubCompileCtx{ExprCompiler: cs.ForNamespace("global"), ns: "global"}

	raw := memory.NewResource("global", spi.KindRoute, "http", "webhook", httptrigger.Spec{
		Path:     "/webhooks/test",
		EntryRef: "start",
	})
	trig, err := httptrigger.New().Compile(cctx, raw)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if trig.ResponseMode() != "async" {
		t.Fatalf("expected default mode 'async', got %q", trig.ResponseMode())
	}
	ht := trig.(spi.HTTPTrigger)
	if ht.ResponseStatus() != 200 || ht.ResponseBody() != "" {
		t.Fatalf("expected default 200 empty body, got status=%d body=%q", ht.ResponseStatus(), ht.ResponseBody())
	}
	if len(ht.HTTPMethods()) != 1 || ht.HTTPMethods()[0] != "POST" {
		t.Fatalf("expected default method [POST], got %v", ht.HTTPMethods())
	}
	if ht.MaxBodyBytes() != httptrigger.DefaultMaxBodyBytes {
		t.Fatalf("expected default max body bytes %d, got %d", httptrigger.DefaultMaxBodyBytes, ht.MaxBodyBytes())
	}

	// Reject non-string lock_key.
	badLock := memory.NewResource("global", spi.KindRoute, "http", "bad", httptrigger.Spec{
		Path:     "/bad",
		EntryRef: "start",
		LockKey:  "123",
	})
	if _, err := httptrigger.New().Compile(cctx, badLock); err == nil {
		t.Fatalf("expected compile error for non-string lock_key")
	}

	// Reject invalid response mode.
	badMode := memory.NewResource("global", spi.KindRoute, "http", "badmode", httptrigger.Spec{
		Path:     "/badmode",
		EntryRef: "start",
		Response: httptrigger.ResponseSpec{Mode: "stream"},
	})
	if _, err := httptrigger.New().Compile(cctx, badMode); err == nil {
		t.Fatalf("expected compile error for unsupported response.mode")
	}
}
