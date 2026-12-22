package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/mindmain/hok/pkg/spi"
)

// HTTPHandler returns an http.Handler that dynamically dispatches requests against
// the currently active Snapshot's compiled HTTP routes.
func (e *Engine) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snap := e.snapshot.Load()
		if snap == nil {
			http.Error(w, "engine snapshot not loaded", http.StatusServiceUnavailable)
			return
		}

		rt, allowed, pathMatched := snap.MatchHTTP(r.URL.Path, r.Method)
		if !pathMatched {
			http.NotFound(w, r)
			return
		}
		if rt == nil {
			w.Header().Set("Allow", strings.Join(allowed, ", "))
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		ht, ok := rt.(spi.HTTPTrigger)
		if !ok {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		maxBody := ht.MaxBodyBytes()
		if maxBody > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		rawBytes, err := io.ReadAll(r.Body)
		if err != nil {
			if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
				http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "failed to read request body", http.StatusBadRequest)
			return
		}

		headers := make(map[string]string, len(r.Header))
		for k, vals := range r.Header {
			if len(vals) > 0 {
				headers[strings.ToLower(k)] = vals[0]
			}
		}
		query := make(map[string]string, len(r.URL.Query()))
		for k, vals := range r.URL.Query() {
			if len(vals) > 0 {
				query[k] = vals[0]
			}
		}

		var body any
		trimmed := bytes.TrimSpace(rawBytes)
		isJSON := strings.Contains(strings.ToLower(headers["content-type"]), "application/json")
		if len(trimmed) > 0 {
			if err := json.Unmarshal(trimmed, &body); err != nil && isJSON {
				http.Error(w, "invalid JSON body", http.StatusBadRequest)
				return
			}
		}

		event := spi.TriggerEvent{
			Headers: headers,
			Query:   query,
			Body:    body,
			RawBody: string(rawBytes),
			Method:  r.Method,
			Path:    r.URL.Path,
			Source:  "http",
		}

		ack, err := e.dispatch(r.Context(), snap, rt, event)
		if err != nil && (rt.ResponseMode() == "async" || ack.Outcome == nil) {
			writeDispatchError(w, err)
			return
		}

		status := ht.ResponseStatus()
		if status == 0 {
			status = http.StatusOK
		}
		respBody := ht.ResponseBody()

		if rt.ResponseMode() == "async" {
			if respBody == "" {
				w.Header().Set("Content-Length", "0")
				w.WriteHeader(status)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(status)
			//nolint:gosec // G705: respBody is static operator-configured route text served with nosniff
			_, _ = io.WriteString(w, respBody)
			return
		}

		// Sync mode response handling.
		if ack.Outcome != nil && ack.Outcome.Err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"run_id": ack.RunID,
				"error":  ack.Outcome.Err.Error(),
			})
			return
		}
		if respBody != "" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(status)
			//nolint:gosec // G705: respBody is static operator-configured route text served with nosniff
			_, _ = io.WriteString(w, respBody)
			return
		}
		if ack.Outcome != nil && ack.Outcome.Curr.Out != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(ack.Outcome.Curr.Out)
			return
		}
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(status)
	})
}

func writeDispatchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, spi.ErrGuardRejected):
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
	case errors.Is(err, spi.ErrQueueFull):
		http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
	case errors.Is(err, spi.ErrEngineClosed), errors.Is(err, spi.ErrNoSnapshot):
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
