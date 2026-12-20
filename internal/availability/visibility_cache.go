package availability

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/braedonsaunders/ether/internal/config"
	"github.com/braedonsaunders/ether/internal/core"
	"github.com/braedonsaunders/ether/internal/frontend"
	"github.com/braedonsaunders/ether/internal/reqmemo"
)

type visibilityKey struct {
	policy string
	title  [sha256.Size]byte
}

// batchDecisionKey names one title's decision in a frontend
// VisibilityDecisions batch: the policy, the title's facts and the
// visibility revision it was decided at.
type batchDecisionKey struct {
	revision uint64
	key      visibilityKey
}

// A request remembers each set of titles it decided (request_memo.go), so
// repeated artwork/shelf checks stay inexpensive while browse/rows/search
// query availability_gate directly in SQL. Opening a gate starts a new
// revision, which no earlier decision answers.
func (s *Service) FilterDiscovery(ctx context.Context, items []core.Title) []core.Title {
	return s.FilterDiscoveryAtRevision(ctx, items, "")
}

// FilterDiscoveryAtRevision partitions the short-lived memo by a committed
// gate revision when the caller has one, including writes by another node.
func (s *Service) FilterDiscoveryAtRevision(ctx context.Context, items []core.Title, revision string) []core.Title {
	if len(items) == 0 {
		return items
	}
	if scope, scoped := core.LibraryVisibilityScope(ctx); scoped &&
		len(scope.CatalogueSources) == 1 &&
		(core.IsArrCatalogueSource(scope.CatalogueSources[0]) || core.IsLocalCatalogueSource(scope.CatalogueSources[0])) {
		out := make([]core.Title, len(items))
		copy(out, items)
		return out
	}
	snap := s.snapshotFor(ctx)
	for _, t := range items {
		if snap.needsEvidence(t) {
			return s.filterDiscoverySnapshotAtRevision(ctx, items, snap, revision)
		}
	}
	out := make([]core.Title, len(items))
	copy(out, items)
	return out
}

func (s *Service) filterDiscoverySnapshot(ctx context.Context, items []core.Title, input discoverySnapshot) []core.Title {
	scope := frontend.SectionHubScopeFrom(ctx)
	if scope.SharedGate {
		return s.filterDiscoverySnapshotAtRevision(ctx, items, input, scope.GateRevision)
	}
	return s.filterDiscoverySnapshotAtRevision(ctx, items, input, "")
}

func (s *Service) filterDiscoverySnapshotAtRevision(ctx context.Context, items []core.Title, input discoverySnapshot, gateRevision string) []core.Title {
	evidence := publishedEvidenceScope{gateRevision: gateRevision}
	if s.hasGateTable && core.PublishedAvailability(ctx) {
		if _, ok := s.d.Catalog.(publishedEvidenceReader); ok {
			search := core.SearchMemoFrom(ctx)
			evidence.memo = search
			page := reqmemo.PageSnapshot(ctx)
			if page || evidence.memo == nil {
				if discovery, ok := discoveryMemoFrom(ctx); ok {
					evidence.memo = &discovery.evidence
				}
			}
			if evidence.memo != nil && (search != nil || page) {
				// Search and bounded row responses share raw evidence across
				// projections. An observation can invalidate it independently
				// of a published gate revision.
				evidence.visibilityGeneration = s.VisibilityGeneration()
				ctx = context.WithValue(ctx, publishedEvidenceMemoKey{}, evidence)
				return s.filterDiscovery(ctx, items, input)
			}
		}
	}
	allowed := map[core.RatingKey]bool{}
	policy := fmt.Sprintf("%s:%s:%+v:%t:%t:%t:%t:%t:%s", input.gatePolicy, input.policy, input.availability, core.PublishedAvailability(ctx), frontend.QuietIdentity(ctx), input.tvFeed, input.catalogDigital, frontend.CalendarArtwork(ctx), gateRevision)
	noTVFeed := input.usesReleaseDate(core.TypeEpisode)
	keys := make(map[core.RatingKey]visibilityKey)
	var candidates []int
	for i := range items {
		t := &items[i]
		if input.upcomingMovie(*t) || !input.needsEvidence(*t) ||
			!t.Adult && (!noTVFeed || t.Type != core.TypeShow) && s.hasPlaybackPin(t.Key) {
			allowed[t.Key] = true
			continue
		}
		if _, seen := keys[t.Key]; seen {
			continue
		}
		raw, _ := json.Marshal(t)
		keys[t.Key] = visibilityKey{policy: policy, title: sha256.Sum256(raw)}
		candidates = append(candidates, i)
	}
	if len(candidates) > 0 {
		s.visibilityMu.Lock()
		revision := s.visibilityRevision
		s.visibilityMu.Unlock()
		pending := make([]core.Title, len(candidates))
		for j, i := range candidates {
			pending[j] = items[i]
		}
		decide := func() (map[core.RatingKey]bool, bool) {
			if evidence.memo != nil {
				// A cached decision and its evidence must use the same generation.
				evidence.visibilityGeneration = revision
				ctx = context.WithValue(ctx, publishedEvidenceMemoKey{}, evidence)
			}
			decided := make(map[core.RatingKey]bool, len(pending))
			for _, t := range s.filterDiscovery(ctx, pending, input) {
				decided[t.Key] = true
			}
			// A decision cut short by its context is not shared.
			return decided, ctx.Err() == nil
		}
		// A batch decided before these point checks (frontend
		// VisibilityDecisions) answers them when it decided every title,
		// under the same policy, title facts and revision.
		batch := frontend.VisibilityDecisionsFrom(ctx)
		var decided map[core.RatingKey]bool
		if batch != nil {
			decided = make(map[core.RatingKey]bool, len(pending))
			for _, t := range pending {
				ok, found := batch.Load(batchDecisionKey{revision: revision, key: keys[t.Key]})
				if !found {
					decided = nil
					break
				}
				decided[t.Key] = ok
			}
		}
		if decided == nil {
			if memo, ok := discoveryMemoFrom(ctx); ok {
				decided = memo.visibility(visibilitySet(revision, policy, keys, pending), decide)
			} else {
				decided, _ = decide()
			}
			if batch != nil && ctx.Err() == nil {
				for _, t := range pending {
					batch.Store(batchDecisionKey{revision: revision, key: keys[t.Key]}, decided[t.Key])
				}
			}
		}
		for _, t := range pending {
			allowed[t.Key] = decided[t.Key]
		}
	}
	out := make([]core.Title, 0, len(items))
	for _, t := range items {
		if allowed[t.Key] {
			out = append(out, t)
		}
	}
	return out
}

func (s *Service) clearVisibility() {
	s.visibilityMu.Lock()
	s.visibilityRevision++
	s.visibilityMu.Unlock()
}

// InvalidateTitleMatches drops remembered visibility after bindings move.
func (s *Service) InvalidateTitleMatches() { s.gateChanged() }

// PublishedVisibilityGeneration tracks changes to the gate consumed by indexed
// client pages. Legacy databases still use the observation-based matcher.
func (s *Service) PublishedVisibilityGeneration() uint64 {
	if !s.hasGateTable {
		return s.VisibilityGeneration()
	}
	s.visibilityMu.Lock()
	pending := false
	for _, seed := range s.gateSeeds {
		if !seed.complete {
			pending = true
			break
		}
	}
	s.visibilityMu.Unlock()
	// During seeding, indexed reads can still use provisional observations.
	if pending {
		policy := s.currentGatePolicy()
		s.visibilityMu.Lock()
		defer s.visibilityMu.Unlock()
		if seed, ok := s.gateSeeds[policy]; ok && !seed.complete {
			return s.visibilityRevision<<1 | 1
		}
	}
	return s.gateRev.Load() << 1
}

// SectionHubGateFallback tracks visibility changes outside the published gate.
func (s *Service) SectionHubGateFallback() uint64 {
	if gen := s.PublishedVisibilityGeneration(); !s.hasGateTable || gen&1 != 0 {
		return gen
	}
	return 0
}

// FilterDiscoveryCurrent bypasses node-local visibility and resolver memos for
// one bounded policy preflight batch. It performs no provider lookup.
func (s *Service) FilterDiscoveryCurrent(ctx context.Context, items []core.Title) []core.Title {
	return s.filterDiscovery(ctx, items, s.discoverySnapshot())
}

// JudgedOnFacts returns, for one request, whether FilterDiscovery judges a
// title on its facts: one inside the evidence window, whose releases are
// matched against its names, genres, keywords, countries and directors. A
// caller holding partial titles passes those in full.
func (s *Service) JudgedOnFacts(ctx context.Context) func(core.Title) bool {
	snap := s.snapshotFor(ctx)
	return func(t core.Title) bool {
		if s.hasGateTable && core.PublishedAvailability(ctx) {
			if t.Type != core.TypeShow {
				return false
			}
			if _, ok := s.d.Catalog.(interface {
				PublishedDiscoveryShows(context.Context, []core.RatingKey, core.Filter) (map[core.RatingKey]bool, error)
			}); ok {
				return false
			}
		}
		// Digital-mode movies use indexed home-date evidence exclusively.
		// Their genres, names and credits cannot affect this decision. Old
		// read-only schemas still run the legacy release matcher.
		if s.hasGateTable && t.Type == core.TypeMovie && snap.availability.ModeFor(hiddenMovies) == config.ModeDigital {
			return false
		}
		return !snap.upcomingMovie(t) && snap.needsEvidence(t)
	}
}

// VisibilityGeneration changes when playable evidence is invalidated.
func (s *Service) VisibilityGeneration() uint64 {
	s.visibilityMu.Lock()
	defer s.visibilityMu.Unlock()
	return s.visibilityRevision
}
