package availability

import (
	"context"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/braedonsaunders/ether/internal/core"
)

type discoveryMemoKey struct{}

type discoveryMemo struct {
	mu       sync.Mutex
	ready    bool
	snap     discoverySnapshot
	evidence core.SearchMemo

	decisionsMu sync.Mutex
	decisions   map[string]*visibilityDecision
}

// visibilityDecision is one decided set of titles. mu is held while the set
// is decided, so concurrent checks of the same set wait for one decision.
type visibilityDecision struct {
	mu      sync.Mutex
	allowed map[core.RatingKey]bool
}

// visibility returns the request's decision for exactly this set of titles,
// deciding it once. Only identical sets share a decision: rows of one page
// check their titles concurrently, and sharing decisions title by title made
// the number of reads depend on which row asked first. Nothing outlives the
// request, so no decision is served after time or the gate moved on.
func (m *discoveryMemo) visibility(set string, decide func() (map[core.RatingKey]bool, bool)) map[core.RatingKey]bool {
	m.decisionsMu.Lock()
	if m.decisions == nil {
		m.decisions = make(map[string]*visibilityDecision)
	}
	decision := m.decisions[set]
	if decision == nil {
		decision = &visibilityDecision{}
		m.decisions[set] = decision
	}
	m.decisionsMu.Unlock()
	decision.mu.Lock()
	defer decision.mu.Unlock()
	if decision.allowed != nil {
		return decision.allowed
	}
	allowed, complete := decide()
	if complete {
		decision.allowed = allowed
	}
	return allowed
}

// visibilitySet names a set of titles under one policy at one gate
// revision, independent of the titles' order.
func visibilitySet(revision uint64, policy string, keys map[core.RatingKey]visibilityKey, titles []core.Title) string {
	digests := make([]string, 0, len(titles))
	for _, t := range titles {
		digest := keys[t.Key].title
		digests = append(digests, hex.EncodeToString(digest[:]))
	}
	slices.Sort(digests)
	return strconv.FormatUint(revision, 10) + "\n" + policy + "\n" + strings.Join(digests, ",")
}

// WithDiscoveryMemo shares one availability snapshot for the rest of this
// request. Home authorizes the same titles many times, and each check was
// cloning config and feed settings.
func WithDiscoveryMemo(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := discoveryMemoFrom(ctx); ok {
		return ctx
	}
	return context.WithValue(ctx, discoveryMemoKey{}, &discoveryMemo{})
}

func discoveryMemoFrom(ctx context.Context) (*discoveryMemo, bool) {
	if ctx == nil {
		return nil, false
	}
	memo, ok := ctx.Value(discoveryMemoKey{}).(*discoveryMemo)
	return memo, ok && memo != nil
}

func (s *Service) snapshotFor(ctx context.Context) discoverySnapshot {
	memo, ok := discoveryMemoFrom(ctx)
	if !ok {
		return s.discoverySnapshot()
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	if !memo.ready {
		memo.snap = s.discoverySnapshot()
		memo.ready = true
	}
	return memo.snap
}
