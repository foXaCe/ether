// Package reqmemo memoizes point reads for the length of one read request.
//
// A list page builds each item with the same helpers, and several of them
// read the same row (a viewer's track rules, a server setting, a title's
// resume record) once per item, or several times per item. The app attaches
// a memo to every GET and HEAD request; a helper that reads through Do asks
// the database once per key per request. Without a memo (a background job,
// a write request) Do just loads.
package reqmemo

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// ttl bounds how long a value serves a long-lived request (an event
// stream), which must not read stale rows for its whole life.
const ttl = 2 * time.Second

type entry struct {
	v  any
	at time.Time
}

type memoKey struct{}
type pageSnapshotKey struct{}

// WithPageSnapshot retains memoized values through a bounded page render,
// including deferred painters. Ordinary request memos still expire on streams.
func WithPageSnapshot(ctx context.Context) context.Context {
	if !Active(ctx) {
		ctx = With(ctx)
	}
	return context.WithValue(ctx, pageSnapshotKey{}, true)
}

// PageSnapshot reports whether ctx is rendering a bounded page.
func PageSnapshot(ctx context.Context) bool {
	on, _ := ctx.Value(pageSnapshotKey{}).(bool)
	return on
}

type memo struct {
	mu sync.Mutex
	m  map[string]entry
	// loading holds each key's load in flight. Concurrent painters of one
	// request share it, so a read costs one query whichever goroutine
	// gets there first.
	loading map[string]*flight
}

// flight is one load in progress; done closes once v and err are set.
type flight struct {
	done chan struct{}
	v    any
	err  error
}

// With attaches an empty memo to ctx.
func With(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, memoKey{}, &memo{m: map[string]entry{}, loading: map[string]*flight{}})
}

func fromContext(ctx context.Context) *memo {
	if ctx == nil {
		return nil
	}
	m, _ := ctx.Value(memoKey{}).(*memo)
	return m
}

// Active reports whether ctx carries a memo: a read request.
func Active(ctx context.Context) bool {
	m := fromContext(ctx)
	return m != nil
}

// Lookup returns a fresh value without loading a missing entry.
func Lookup[T any](ctx context.Context, key string) (T, bool) {
	var zero T
	m := fromContext(ctx)
	if m == nil {
		return zero, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.m[key]; ok && (PageSnapshot(ctx) || time.Since(e.at) < ttl) {
		return e.v.(T), true
	}
	return zero, false
}

// Do returns the memoized value for key, or loads, remembers and returns it.
// A failed load is not remembered. Callers must not change a returned value
// that other callers share (copy slices and maps before changing them).
func Do[T any](ctx context.Context, key string, load func() (T, error)) (T, error) {
	m := fromContext(ctx)
	if m == nil {
		return load()
	}
	m.mu.Lock()
	if e, ok := m.m[key]; ok && (PageSnapshot(ctx) || time.Since(e.at) < ttl) {
		m.mu.Unlock()
		return e.v.(T), nil
	}
	if f := m.loading[key]; f != nil {
		m.mu.Unlock()
		select {
		case <-f.done:
			if f.err == nil {
				return f.v.(T), nil
			}
			// A failed load is not shared: this caller tries its own.
			return load()
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	m.loading[key] = f
	m.mu.Unlock()
	finished := false
	defer func() {
		if !finished {
			// load panicked: release the waiters to load for themselves.
			f.err = errLoadPanicked
			m.finish(key, f, nil, false)
		}
	}()
	v, err := load()
	f.v, f.err = v, err
	finished = true
	m.finish(key, f, v, err == nil)
	return v, err
}

var errLoadPanicked = errors.New("reqmemo: load panicked")

// finish publishes a load's result. A key forgotten while it loaded keeps
// its flight's waiters but is not remembered.
func (m *memo) finish(key string, f *flight, v any, ok bool) {
	m.mu.Lock()
	if m.loading[key] == f {
		delete(m.loading, key)
		if ok && len(m.m) < 16384 {
			m.m[key] = entry{v: v, at: time.Now()}
		}
	}
	m.mu.Unlock()
	close(f.done)
}

// Snapshot shares an in-flight load and its result across concurrent painters
// of a bounded response. The load can use other keys in the same memo.
func Snapshot[T any](ctx context.Context, key string, load func() (T, error)) (T, error) {
	m := fromContext(ctx)
	if m == nil || !PageSnapshot(ctx) {
		return Do(ctx, key, load)
	}
	snapshotKey := key + ":snapshot"
	m.mu.Lock()
	var once func() (T, error)
	if cached, ok := m.m[snapshotKey]; ok {
		once = cached.v.(func() (T, error))
	} else {
		once = sync.OnceValues(load)
		if len(m.m) < 16384 {
			m.m[snapshotKey] = entry{v: once, at: time.Now()}
		}
	}
	m.mu.Unlock()
	return once()
}

// ForgetSnapshot drops the point read and the coalesced page read for key.
func ForgetSnapshot(ctx context.Context, key string) {
	Forget(ctx, key)
	Forget(ctx, key+":snapshot")
}

// Forget drops key, for a request that writes what it read.
func Forget(ctx context.Context, key string) {
	if m := fromContext(ctx); m != nil {
		m.mu.Lock()
		delete(m.m, key)
		delete(m.loading, key)
		m.mu.Unlock()
	}
}

// ForgetPrefix drops every key starting with prefix.
func ForgetPrefix(ctx context.Context, prefix string) {
	if m := fromContext(ctx); m != nil {
		m.mu.Lock()
		for k := range m.m {
			if strings.HasPrefix(k, prefix) {
				delete(m.m, k)
			}
		}
		for k := range m.loading {
			if strings.HasPrefix(k, prefix) {
				delete(m.loading, k)
			}
		}
		m.mu.Unlock()
	}
}
