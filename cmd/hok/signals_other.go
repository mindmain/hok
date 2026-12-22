//go:build !unix

package main

import "context"

func startReloadWatcher(_ context.Context, _ func()) func() {
	return func() {}
}
