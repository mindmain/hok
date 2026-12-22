package exprvm

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mindmain/hok/pkg/spi"
)

// Builtins returns the standard safe expression helper functions available in all namespaces.
func Builtins() []spi.ExprFuncDef {
	return []spi.ExprFuncDef{
		{
			Name:  "sprintf",
			Types: []any{new(func(string, ...any) string)},
			Fn: func(params ...any) (any, error) {
				if len(params) < 1 {
					return nil, fmt.Errorf("sprintf: expected at least 1 argument, got 0")
				}
				format, ok := params[0].(string)
				if !ok {
					return nil, fmt.Errorf("sprintf: format argument must be string, got %T", params[0])
				}
				return fmt.Sprintf(format, params[1:]...), nil
			},
		},
		{
			Name:  "trimPrefix",
			Types: []any{new(func(string, string) string)},
			Fn: func(params ...any) (any, error) {
				s, prefix, err := twoStrings("trimPrefix", params)
				if err != nil {
					return nil, err
				}
				return strings.TrimPrefix(s, prefix), nil
			},
		},
		{
			Name:  "trimSuffix",
			Types: []any{new(func(string, string) string)},
			Fn: func(params ...any) (any, error) {
				s, suffix, err := twoStrings("trimSuffix", params)
				if err != nil {
					return nil, err
				}
				return strings.TrimSuffix(s, suffix), nil
			},
		},
		{
			Name:  "lower",
			Types: []any{new(func(string) string)},
			Fn: func(params ...any) (any, error) {
				s, err := oneString("lower", params)
				if err != nil {
					return nil, err
				}
				return strings.ToLower(s), nil
			},
		},
		{
			Name:  "upper",
			Types: []any{new(func(string) string)},
			Fn: func(params ...any) (any, error) {
				s, err := oneString("upper", params)
				if err != nil {
					return nil, err
				}
				return strings.ToUpper(s), nil
			},
		},
		{
			Name:  "hmacSHA256",
			Types: []any{new(func(string, string) string)},
			Fn: func(params ...any) (any, error) {
				payload, secret, err := twoStrings("hmacSHA256", params)
				if err != nil {
					return nil, err
				}
				mac := hmac.New(sha256.New, []byte(secret))
				_, _ = mac.Write([]byte(payload))
				return hex.EncodeToString(mac.Sum(nil)), nil
			},
		},
		{
			Name:  "hmacEqual",
			Types: []any{new(func(string, string) bool)},
			Fn: func(params ...any) (any, error) {
				a, b, err := twoStrings("hmacEqual", params)
				if err != nil {
					return nil, err
				}
				return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1, nil
			},
		},
		{
			Name:  "safeJoin",
			Types: []any{new(func(string, string) string)},
			Fn: func(params ...any) (any, error) {
				baseDir, relPath, err := twoStrings("safeJoin", params)
				if err != nil {
					return nil, err
				}
				return SafeJoin(baseDir, relPath)
			},
		},
		{
			Name:  "toJSON",
			Types: []any{new(func(any) string)},
			Fn: func(params ...any) (any, error) {
				if len(params) != 1 {
					return nil, fmt.Errorf("toJSON: expected 1 argument, got %d", len(params))
				}
				data, err := json.Marshal(params[0])
				if err != nil {
					return nil, fmt.Errorf("toJSON: %w", err)
				}
				return string(data), nil
			},
		},
		{
			Name:  "fromJSON",
			Types: []any{new(func(string) any)},
			Fn: func(params ...any) (any, error) {
				s, err := oneString("fromJSON", params)
				if err != nil {
					return nil, err
				}
				var out any
				if err := json.Unmarshal([]byte(s), &out); err != nil {
					return nil, fmt.Errorf("fromJSON: %w", err)
				}
				return out, nil
			},
		},
	}
}

// SafeJoin joins baseDir and an untrusted relative path while rejecting traversal attempts.
// The returned cleaned path is guaranteed to stay strictly inside baseDir.
func SafeJoin(baseDir, untrustedRelPath string) (string, error) {
	if baseDir == "" {
		return "", fmt.Errorf("safeJoin: base directory must not be empty")
	}
	if untrustedRelPath == "" {
		return "", fmt.Errorf("safeJoin: relative path must not be empty")
	}
	if strings.ContainsRune(baseDir, '\x00') || strings.ContainsRune(untrustedRelPath, '\x00') {
		return "", fmt.Errorf("safeJoin: path must not contain NUL byte")
	}
	if strings.ContainsRune(untrustedRelPath, '\\') {
		return "", fmt.Errorf("safeJoin: relative path %q must not contain backslashes", untrustedRelPath)
	}
	if filepath.IsAbs(untrustedRelPath) {
		return "", fmt.Errorf("safeJoin: relative path %q must not be absolute", untrustedRelPath)
	}

	cleanBase := filepath.Clean(baseDir)
	joined := filepath.Join(cleanBase, filepath.Clean(untrustedRelPath))
	rel, err := filepath.Rel(cleanBase, joined)
	if err != nil {
		return "", fmt.Errorf("safeJoin: resolve relative path: %w", err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("safeJoin: path %q escapes base directory %q", untrustedRelPath, baseDir)
	}
	return joined, nil
}

func oneString(name string, params []any) (string, error) {
	if len(params) != 1 {
		return "", fmt.Errorf("%s: expected 1 argument, got %d", name, len(params))
	}
	s, ok := params[0].(string)
	if !ok {
		return "", fmt.Errorf("%s: argument 0 must be string, got %T", name, params[0])
	}
	return s, nil
}

func twoStrings(name string, params []any) (string, string, error) {
	if len(params) != 2 {
		return "", "", fmt.Errorf("%s: expected 2 arguments, got %d", name, len(params))
	}
	a, ok := params[0].(string)
	if !ok {
		return "", "", fmt.Errorf("%s: argument 0 must be string, got %T", name, params[0])
	}
	b, ok := params[1].(string)
	if !ok {
		return "", "", fmt.Errorf("%s: argument 1 must be string, got %T", name, params[1])
	}
	return a, b, nil
}
