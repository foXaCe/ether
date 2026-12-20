package frontend

import (
	"context"
	"reflect"
	"sync"

	"github.com/braedonsaunders/ether/internal/core"
)

// VisibilityEvidencePreparer is a policy that can read visibility evidence
// for a batch of titles once, before they are checked one by one.
type VisibilityEvidencePreparer interface {
	PrepareVisibilityEvidence(context.Context, *core.User, []core.Title) context.Context
}

// LocalMovieReader resolves titles admitted through current local-library membership.
type LocalMovieReader interface {
	ReadLocalMovieTitles(context.Context, *core.Viewer, []core.RatingKey) (map[core.RatingKey]core.Title, error)
}

type localMovieAdmissionKey struct{}

type localMovieAdmission struct {
	viewer  *core.User
	scope   core.Filter
	scoped  bool
	checked map[core.RatingKey]bool
	titles  map[core.RatingKey]core.Title
}

// LocalMovieAllowed checks the same file-backed admission as local detail.
func (v Visibility) LocalMovieAllowed(ctx context.Context, viewer *core.User, key core.RatingKey) bool {
	if v.LocalMovies == nil || key.Kind() != core.KindMovie {
		return false
	}
	_, ok := v.readLocalMovieAdmission(ctx, viewer, []core.RatingKey{key})[key]
	return ok
}

func (v Visibility) readLocalMovieAdmission(ctx context.Context, viewer *core.User, keys []core.RatingKey) map[core.RatingKey]core.Title {
	if v.LocalMovies == nil || viewer == nil || len(keys) == 0 {
		return nil
	}
	if batch, ok := ctx.Value(localMovieAdmissionKey{}).(localMovieAdmission); ok && batch.viewer == viewer {
		scope, scoped := core.LibraryVisibilityScope(ctx)
		if scoped == batch.scoped && (!scoped || reflect.DeepEqual(scope, batch.scope)) {
			covered := true
			for _, key := range keys {
				if !batch.checked[key] {
					covered = false
					break
				}
			}
			if covered {
				return batch.titles
			}
		}
	}
	local, err := v.LocalMovies(ctx, viewer, keys)
	if err != nil {
		return nil
	}
	return local
}

// PrepareTitles batches visibility evidence for point checks under one policy.
func (v Visibility) PrepareTitles(ctx context.Context, viewer *core.User, titles []core.Title) context.Context {
	if len(titles) == 0 {
		return ctx
	}
	if v.LocalMovies != nil && viewer != nil {
		var keys []core.RatingKey
		checked := make(map[core.RatingKey]bool)
		for _, title := range titles {
			if title.Key.Kind() == core.KindMovie && !checked[title.Key] {
				checked[title.Key] = true
				keys = append(keys, title.Key)
			}
		}
		if len(keys) > 0 {
			local := v.readLocalMovieAdmission(ctx, viewer, keys)
			scope, scoped := core.LibraryVisibilityScope(ctx)
			ctx = context.WithValue(ctx, localMovieAdmissionKey{}, localMovieAdmission{viewer: viewer, scope: scope, scoped: scoped, checked: checked, titles: local})
		}
	}
	if v.PrepareTitleScope != nil {
		ctx = v.PrepareTitleScope(ctx, viewer, titles)
	}
	if v.PrepareTitleChecks != nil {
		ctx = v.PrepareTitleChecks(ctx, viewer, titles)
	}
	if policy, ok := v.Policy.(VisibilityEvidencePreparer); ok {
		ctx = policy.PrepareVisibilityEvidence(ctx, viewer, titles)
	}
	return ctx
}

// VisibleTitles applies the same access rules as Visible, with discovery
// availability read once per distinct library scope in the candidate batch.
func (v Visibility) VisibleTitles(ctx context.Context, viewer *core.User, titles []core.Title) []core.Title {
	visible := v.VisibleTitleMask(ctx, viewer, titles)
	out := make([]core.Title, 0, len(titles))
	for i, title := range titles {
		if visible[i] {
			out = append(out, title)
		}
	}
	return out
}

// VisibleTitleMask keeps visibility aligned with the input, including repeated
// keys that have different title projections.
func (v Visibility) VisibleTitleMask(ctx context.Context, viewer *core.User, titles []core.Title) []bool {
	ctx = v.PrepareTitles(core.WithCatalogViewer(ctx, viewer), viewer, titles)
	type group struct {
		ctx    context.Context
		scope  core.Filter
		scoped bool
		titles []core.Title
		keys   map[core.RatingKey]int
		rows   []int
	}
	var groups []group
	visible := make([]bool, len(titles))
	rowContexts := make([]context.Context, len(titles))
	for i := range titles {
		title := &titles[i]
		if v.LocalMovieAllowed(ctx, viewer, title.Key) {
			visible[i] = true
			continue
		}
		rowCtx, ok := v.titleScope(ctx, viewer, title)
		if !ok || !TitleAllowedContext(rowCtx, v.Policy, viewer, title) {
			continue
		}
		scope, scoped := core.LibraryVisibilityScope(rowCtx)
		j := 0
		for ; j < len(groups); j++ {
			g := &groups[j]
			if g.scoped != scoped || scoped && !reflect.DeepEqual(g.scope, scope) {
				continue
			}
			// Availability results are keyed by title identity. Keep distinct
			// projections of that identity in separate batches, and reuse an
			// exact match without passing a duplicate to the availability source.
			if at, exists := g.keys[title.Key]; !exists || reflect.DeepEqual(g.titles[at], *title) {
				break
			}
		}
		if j == len(groups) {
			groups = append(groups, group{ctx: rowCtx, scope: scope, scoped: scoped, keys: make(map[core.RatingKey]int)})
		}
		g := &groups[j]
		if _, exists := g.keys[title.Key]; !exists {
			g.keys[title.Key] = len(g.titles)
			g.titles = append(g.titles, *title)
		}
		g.rows = append(g.rows, i)
		rowContexts[i] = rowCtx
	}
	for _, g := range groups {
		allowed := make(map[core.RatingKey]bool, len(g.titles))
		for _, title := range v.Available(g.ctx, viewer, g.titles) {
			allowed[title.Key] = true
		}
		for _, i := range g.rows {
			title := &titles[i]
			if allowed[title.Key] {
				visible[i], _ = v.parentAllowed(rowContexts[i], viewer, title)
			}
		}
	}
	return visible
}

// VisibilityDecisions carries the discovery decisions of one batch check to
// the point checks of the same titles that follow it, such as the artwork
// metadata jobs a batch was decided for. It lives exactly as long as the work
// it was made for: nothing outlives that work, so no decision is served after
// it ends. Use it only where the batch is decided before its point checks
// start; rows of a page that check their titles concurrently share nothing
// title by title, so their reads never depend on which row asks first.
type VisibilityDecisions struct {
	m sync.Map
}

type visibilityDecisionsKey struct{}

// WithVisibilityDecisions lets checks under ctx record and reuse decisions
// in d.
func WithVisibilityDecisions(ctx context.Context, d *VisibilityDecisions) context.Context {
	if d == nil {
		return ctx
	}
	return context.WithValue(ctx, visibilityDecisionsKey{}, d)
}

// VisibilityDecisionsFrom returns the decisions attached to ctx, or nil.
func VisibilityDecisionsFrom(ctx context.Context) *VisibilityDecisions {
	d, _ := ctx.Value(visibilityDecisionsKey{}).(*VisibilityDecisions)
	return d
}

// Load returns the decision recorded under key.
func (d *VisibilityDecisions) Load(key any) (allowed, ok bool) {
	v, ok := d.m.Load(key)
	if !ok {
		return false, false
	}
	return v.(bool), true
}

// Store records a complete decision under key. The policy chooses the key:
// it must name everything the decision depends on.
func (d *VisibilityDecisions) Store(key any, allowed bool) { d.m.Store(key, allowed) }
