package catalog

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/braedonsaunders/ether/internal/config"
	"github.com/braedonsaunders/ether/internal/core"
	"github.com/braedonsaunders/ether/internal/store"
)

// An online upgrade builds catalog_episode_parent_order's indexes after the
// server listens. Until each exists, its readers keep the index that served
// them before, so they seek instead of walking every stored episode. The
// episode readers never scan catalog_titles, neither while the indexes are
// pending nor once they are built.
func TestEpisodeReadersSeekWhileTheirIndexesArePending(t *testing.T) {
	ctx := context.Background()
	const component = "catalog_episode_parent_order"
	dir := t.TempDir()
	old, _, err := store.OpenWith(store.WithMigrationCeiling(ctx, map[string]int{component: 0}), store.Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if store.DialectOf(old) != store.SQLite {
		old.Close()
		t.Skip("index pins and online index builds are SQLite only")
	}
	seed, err := New(old, nil, config.Catalog{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := seed.now()
	for id := int64(1); id <= 24; id++ {
		show := core.Title{Key: core.ShowKey(id), Type: core.TypeShow, Title: "Series", ContentRating: "TV-14", Released: now.AddDate(-2, 0, -int(id))}
		if err := seed.upsert(ctx, show, upsertOpts{browsable: true}); err != nil {
			t.Fatal(err)
		}
		for season := 1; season <= 3; season++ {
			for ep := 1; ep <= 8; ep++ {
				if err := seed.upsert(ctx, core.Title{
					Key: core.EpisodeKey(id, season, ep), Type: core.TypeEpisode, ShowKey: show.Key,
					Season: season, Episode: ep, Title: "Episode", ContentRating: "TV-14",
					Released: now.AddDate(0, -12*(3-season), -30+4*ep), Rating: float64(ep),
				}, upsertOpts{}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	// The availability package owns the gate's table.
	if _, err := old.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS availability_gate(
		policy TEXT NOT NULL, rating_key BIGINT NOT NULL, closed BIGINT NOT NULL,
		PRIMARY KEY(policy,rating_key))`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}
	seed.Close()
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, _, err := store.OpenWith(ctx, store.Options{DataDir: dir, OnlineUpgrade: true, DeferPlannerStats: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c, err := New(db, nil, config.Catalog{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fallbacks := episodeParentOrderFallbacks()
	built := func() int {
		t.Helper()
		n := 0
		for index := range fallbacks {
			var exists bool
			if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='index' AND name=?)`, index).Scan(&exists); err != nil {
				t.Fatal(err)
			}
			if exists {
				n++
			}
		}
		return n
	}
	if !store.OnlineUpgrade(ctx, db).Pending() || built() != 0 {
		t.Fatalf("the upgrade built %d of %d episode order indexes before listening", built(), len(fallbacks))
	}
	pending := readEpisodePlans(t, ctx, c, db, now)
	for _, want := range []string{"catalog_plex_show_order", "catalog_titles_show", "catalog_latest_show_episode", "catalog_plex_release_page_desc", "catalog_titles_type_key_page"} {
		if !strings.Contains(pending, want) {
			t.Errorf("no reader kept %s while the new indexes were pending:\n%s", want, pending)
		}
	}

	if err := store.FinishOnlineUpgrade(ctx, db); err != nil {
		t.Fatal(err)
	}
	if built() != len(fallbacks) {
		t.Fatalf("the upgrade built %d of %d episode order indexes", built(), len(fallbacks))
	}
	after := readEpisodePlans(t, ctx, c, db, now)
	for _, want := range []string{"_by_show", "_by_season", "catalog_episode_parent_airing", "catalog_episode_release_desc", "catalog_episode_parent_admission"} {
		if !strings.Contains(after, want) {
			t.Errorf("no reader used %s once it was built:\n%s", want, after)
		}
	}
}

var catalogTitlesAlias = regexp.MustCompile(`\bcatalog_titles(?:\s+AS)?\s+([A-Za-z_][A-Za-z0-9_]*)`)

var notAnAlias = map[string]bool{
	"WHERE": true, "INDEXED": true, "NOT": true, "CROSS": true, "JOIN": true, "LEFT": true, "INNER": true,
	"ON": true, "ORDER": true, "GROUP": true, "LIMIT": true, "UNION": true, "USING": true, "SET": true,
}

// readEpisodePlans runs the episode readers and checks each catalog_titles
// step of every statement they ran. A reader scoped to a series or season
// must seek every catalog_titles row it reads; a whole-library order may
// walk an index in order, never the table. It returns the plans read.
func readEpisodePlans(t *testing.T, ctx context.Context, c *Catalog, db *sql.DB, now time.Time) string {
	t.Helper()
	show := core.ShowKey(7)
	gate := core.Filter{Type: core.TypeEpisode, GatePolicy: "no evidence", GateShowAired: true,
		ShowGateCutoff: now.AddDate(-5, 0, 0).Unix(), EpisodeGateCutoff: now.AddDate(-5, 0, 0).Unix()}
	sorts := []core.SortOrder{core.SortKey, core.SortTitle, core.SortReleased, core.SortAdded, core.SortYear, core.SortRating,
		core.SortDuration, core.SortPopularity, core.SortEpisodeSequence, core.SortContentRating, core.SortUpdated}
	type read struct {
		name   string
		scoped bool
		run    func(context.Context) error
	}
	browse := func(f core.Filter, sort core.SortOrder, desc bool) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := c.BrowseStoredEpisodes(ctx, core.BrowseQuery{Filter: f, Sort: sort, Desc: desc, Limit: 10})
			return err
		}
	}
	var reads []read
	for _, sort := range sorts {
		for _, desc := range []bool{false, true} {
			name := string(sort)
			if desc {
				name += " desc"
			}
			reads = append(reads,
				read{"series " + name, true, browse(core.Filter{Type: core.TypeEpisode, EpisodeShowKey: show}, sort, desc)},
				read{"season " + name, true, browse(core.Filter{Type: core.TypeEpisode, EpisodeShowKey: show, EpisodeSeasonKey: core.SeasonKey(7, 2)}, sort, desc)})
		}
	}
	for _, desc := range []bool{false, true} {
		reads = append(reads,
			read{"library released", false, browse(core.Filter{Type: core.TypeEpisode}, core.SortReleased, desc)},
			read{"library key", false, browse(core.Filter{Type: core.TypeEpisode}, core.SortKey, desc)},
			read{"gated library released", false, browse(gate, core.SortReleased, desc)})
	}
	count := func(f core.Filter) func(context.Context) error {
		return func(ctx context.Context) error {
			if _, err := c.CountStoredEpisodes(ctx, f); err != nil {
				return err
			}
			// A client's capped total takes its own statements.
			_, err := c.CountStoredEpisodes(core.WithBoundedItemTotals(ctx), f)
			return err
		}
	}
	// An episode condition the series tally cannot answer: the count
	// admits each series, then counts its episodes.
	gatedRegular := gate
	gatedRegular.HideSpecialsInIndex = true
	gatedShows := gate
	gatedShows.Type = core.TypeShow
	reads = append(reads,
		read{"series count", true, count(core.Filter{Type: core.TypeEpisode, EpisodeShowKey: show})},
		read{"library count", false, count(core.Filter{Type: core.TypeEpisode})},
		read{"gated library count", false, count(gate)},
		read{"gated regular episode count", false, count(gatedRegular)},
		read{"gated series page", false, func(ctx context.Context) error {
			_, err := c.Browse(ctx, core.BrowseQuery{Filter: gatedShows, Sort: core.SortKey, Limit: 10})
			return err
		}})

	var all strings.Builder
	for _, r := range reads {
		c.CatalogueSourcesChanged() // nothing cached: every read plans its statements
		rctx, stats := store.WithQueryStats(ctx)
		stats.TrackAllStatements()
		if err := r.run(rctx); err != nil {
			t.Fatalf("%s: %v", r.name, err)
		}
		for _, stmt := range stats.Statements() {
			aliases := map[string]bool{}
			for _, m := range catalogTitlesAlias.FindAllStringSubmatch(stmt.SQL, -1) {
				if !notAnAlias[strings.ToUpper(m[1])] {
					aliases[m[1]] = true
				}
			}
			if len(aliases) == 0 && !strings.Contains(stmt.SQL, "catalog_titles") {
				continue
			}
			aliases["catalog_titles"] = true
			q := strings.TrimPrefix(strings.TrimSpace(stmt.SQL), store.SQLiteOnly)
			rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, make([]any, strings.Count(q, "?"))...)
			if err != nil {
				t.Fatalf("%s: explain: %v\n%s", r.name, err, q)
			}
			var steps []string
			for rows.Next() {
				var id, parent, unused int
				var step string
				if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
					t.Fatal(err)
				}
				steps = append(steps, step)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			plan := strings.Join(steps, "\n")
			for _, step := range steps {
				f := strings.Fields(step)
				if len(f) < 2 || f[0] != "SCAN" || !aliases[f[1]] {
					continue
				}
				if r.scoped || len(f) == 2 || f[2] != "USING" {
					t.Errorf("%s scans catalog_titles %s:\n%s\n%s", r.name, f[1], q, plan)
				}
			}
			all.WriteString(r.name + ": " + plan + "\n")
		}
	}
	return all.String()
}
