package exprvm_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
)

func TestBuiltinsAndSafeJoin(t *testing.T) {
	t.Parallel()

	cs, err := exprvm.NewCompilerSet(nil, nil)
	if err != nil {
		t.Fatalf("NewCompilerSet failed: %v", err)
	}
	c := cs.ForNamespace("global")

	secret := "top-secret"
	payload := `{"ok":true}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	wantHex := hex.EncodeToString(mac.Sum(nil))

	env := spi.EvalEnv{
		Trigger: spi.TriggerData{
			RawBody: payload,
			Headers: map[string]string{
				"x-signature": "sha256=" + wantHex,
			},
		},
		Env: map[string]string{"SECRET": secret},
	}

	prog, err := c.CompileBool(`hmacEqual(hmacSHA256(trigger.raw_body, env["SECRET"]), trimPrefix(trigger.headers["x-signature"], "sha256="))`)
	if err != nil {
		t.Fatalf("CompileBool failed: %v", err)
	}
	ok, err := exprvm.EvalBool(prog, env)
	if err != nil || !ok {
		t.Fatalf("expected valid HMAC verification, got ok=%v err=%v", ok, err)
	}

	jsonProg, err := c.CompileString(`sprintf("%s:%s:%s", lower("AbC"), upper("de"), trimSuffix(toJSON(fromJSON(trigger.raw_body)), "}"))`)
	if err != nil {
		t.Fatalf("CompileString failed: %v", err)
	}
	got, err := exprvm.EvalString(jsonProg, env)
	if err != nil {
		t.Fatalf("EvalString failed: %v", err)
	}
	if got != `abc:DE:{"ok":true` {
		t.Fatalf("unexpected string output: %q", got)
	}

	base := filepath.Join(t.TempDir(), "workspaces")
	joined, err := exprvm.SafeJoin(base, "repo/subdir")
	if err != nil {
		t.Fatalf("SafeJoin valid path failed: %v", err)
	}
	if joined != filepath.Join(base, "repo", "subdir") {
		t.Fatalf("unexpected joined path: %q", joined)
	}

	badPaths := []string{
		"",
		".",
		"..",
		"../secret",
		"repo/../../secret",
		"/etc/passwd",
		`repo\..\..\secret`,
		"repo\x00bad",
	}
	for _, bad := range badPaths {
		if _, err := exprvm.SafeJoin(base, bad); err == nil {
			t.Fatalf("expected SafeJoin to reject %q", bad)
		}
	}
}

func TestCustomFuncsTopologicalAndNamespaceShadowing(t *testing.T) {
	t.Parallel()

	funcs := []exprvm.FuncResource{
		{
			ID: spi.QualifiedID{Namespace: "global", ID: "strip_sig"},
			Spec: exprvm.FuncSpec{
				Params: []string{"h"},
				Expr:   `trimPrefix(h, "sha256=")`,
			},
		},
		{
			ID: spi.QualifiedID{Namespace: "global", ID: "verify_sig"},
			Spec: exprvm.FuncSpec{
				Params: []string{"raw", "header", "secret"},
				Expr:   `hmacEqual(hmacSHA256(raw, secret), strip_sig(header))`,
			},
		},
		{
			ID: spi.QualifiedID{Namespace: "team", ID: "strip_sig"},
			Spec: exprvm.FuncSpec{
				Params: []string{"h"},
				Expr:   `trimPrefix(h, "v1=")`,
			},
		},
		{
			ID: spi.QualifiedID{Namespace: "team", ID: "team_verify"},
			Spec: exprvm.FuncSpec{
				Params: []string{"header"},
				Expr:   `strip_sig(header)`,
			},
		},
	}

	cs, err := exprvm.NewCompilerSet(funcs, nil)
	if err != nil {
		t.Fatalf("NewCompilerSet failed: %v", err)
	}

	// Global namespace uses global.verify_sig -> bool.
	gc := cs.ForNamespace("global")
	boolProg, err := gc.CompileBool(`verify_sig("body", "sha256=deadbeef", "secret")`)
	if err != nil {
		t.Fatalf("CompileBool using chained global func failed: %v", err)
	}
	ok, err := exprvm.EvalBool(boolProg, spi.EvalEnv{})
	if err != nil || ok {
		t.Fatalf("expected false, got ok=%v err=%v", ok, err)
	}

	// Verify compile-time return type check: verify_sig returns bool, not string.
	if _, err := gc.CompileString(`verify_sig("body", "sha256=deadbeef", "secret")`); err == nil {
		t.Fatalf("expected compile-time error when bool func is compiled as string")
	}

	// Verify compile-time arity check.
	if _, err := gc.CompileBool(`verify_sig("only-one")`); err == nil {
		t.Fatalf("expected compile-time arity error")
	}

	// Team namespace shadows strip_sig.
	tc := cs.ForNamespace("team")
	teamProg, err := tc.CompileString(`team_verify("v1=abc")`)
	if err != nil {
		t.Fatalf("CompileString using team func failed: %v", err)
	}
	out, err := exprvm.EvalString(teamProg, spi.EvalEnv{})
	if err != nil || out != "abc" {
		t.Fatalf("expected shadowed strip_sig result 'abc', got %q err=%v", out, err)
	}
}

func TestCustomFuncsCycleDetection(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		funcs []exprvm.FuncResource
	}{
		{
			name: "self cycle",
			funcs: []exprvm.FuncResource{
				{
					ID:   spi.QualifiedID{Namespace: "global", ID: "self"},
					Spec: exprvm.FuncSpec{Params: []string{"x"}, Expr: "self(x)"},
				},
			},
		},
		{
			name: "mutual cycle",
			funcs: []exprvm.FuncResource{
				{
					ID:   spi.QualifiedID{Namespace: "global", ID: "a"},
					Spec: exprvm.FuncSpec{Params: []string{"x"}, Expr: "b(x)"},
				},
				{
					ID:   spi.QualifiedID{Namespace: "global", ID: "b"},
					Spec: exprvm.FuncSpec{Params: []string{"x"}, Expr: "c(x)"},
				},
				{
					ID:   spi.QualifiedID{Namespace: "global", ID: "c"},
					Spec: exprvm.FuncSpec{Params: []string{"x"}, Expr: "a(x)"},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := exprvm.NewCompilerSet(tc.funcs, nil)
			if err == nil || !strings.Contains(err.Error(), "cyclic func dependency") {
				t.Fatalf("expected cyclic dependency error, got: %v", err)
			}
		})
	}
}
