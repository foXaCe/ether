package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/braedonsaunders/ether/internal/config"
	"github.com/braedonsaunders/ether/internal/core"
	"github.com/braedonsaunders/ether/internal/frontend/kit/ids"
	"github.com/braedonsaunders/ether/internal/perfharness"
	"github.com/braedonsaunders/ether/internal/reqmemo"
	"github.com/braedonsaunders/ether/internal/store"
)

// Opt-in offline measurement for #1427: the recursive Episode list's
// totals and statements on a library and the same household over a library
// ten times larger. ETHER_1427_FIXTURE names a directory under ~/.scratch/tmp.
func TestJFEpisodeTotalsLibraryBound(t *testing.T) {
	if os.Getenv("ETHER_1427_PERF") == "" {
		t.Skip("set ETHER_1427_PERF=1")
	}
	root := os.Getenv("ETHER_1427_FIXTURE")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Clean(root), filepath.Join(home, ".scratch", "tmp")+string(os.PathSeparator)) {
		t.Fatal("ETHER_1427_FIXTURE must be under ~/.scratch/tmp")
	}
	store.CaptureCallSites(true)
	defer store.CaptureCallSites(false)
	small := perfharness.Scale{Movies: 2_000, Shows: 1_000, SeasonsPerShow: 4, EpisodesPerSeason: 6, Viewers: 2, HistoryPerViewer: 2_000, InProgressPerViewer: 40, PluginItems: 10_000}
	large := small
	large.Movies, large.Shows, large.PluginItems = small.Movies*10, small.Shows*10, small.PluginItems*10
	for _, scale := range []struct {
		name  string
		scale perfharness.Scale
	}{{"1x", small}, {"10x", large}} {
		if only := os.Getenv("ETHER_1427_SCALES"); only != "" && !strings.Contains(only, scale.name) {
			continue
		}
		measureEpisodeTotals(t, filepath.Join(root, scale.name), scale.name, scale.scale)
	}
}

func measureEpisodeTotals(t *testing.T, dir, name string, scale perfharness.Scale) {
	ctx := context.Background()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.Update(func(c *config.Config) error {
		c.SetupComplete = true
		c.Transcode.FFmpegPath = "/not-installed/ffmpeg"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg.Close()
	db, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM catalog_titles").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		if err = perfharness.Generate(ctx, db, scale, perfGateNow()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM identity_rate_buckets`); err != nil {
		t.Fatal(err)
	}
	viewers, err := perfharness.MintCredentials(ctx, db, perfharness.RestrictedViewer+1)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	a, err := New(ctx, Options{DataDir: dir, CatalogNow: perfGateNow, fixtureNow: perfGateNow, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if scale.PluginItems > 0 {
		lib, err := perfharness.PublishPluginShelfFixture(ctx, a.pluginsRT.kindCatalog, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range viewers {
			viewer, err := a.users.PolicyUser(ctx, entry.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := a.pluginsRT.kindCatalog.PublishViewerShelfAdmission(ctx, lib, viewer.ID, a.pluginShelfViewerPolicy(viewer)); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.DrainOnlineWork(ctx, a.db); err != nil {
			t.Fatal(err)
		}
	}
	a.catalog.FreezeCacheMinute()
	if _, err := a.catalog.RebuildRank(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.catalog.ReplacePopularityIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	inst, err := a.frontends.registry.Mount(ctx, core.Protocol("jellyfin"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.frontends.registry.Unmount(ctx, core.Protocol("jellyfin"))
	for _, viewer := range []perfharness.Viewer{viewers[0], viewers[perfharness.RestrictedViewer]} {
		login := httptest.NewRecorder()
		loginReq := httptest.NewRequest("POST", "/Users/AuthenticateByName", strings.NewReader(`{"Username":"`+viewer.Username+`","Pw":"`+perfharness.Password+`"}`))
		loginReq.Header.Set("Authorization", `MediaBrowser Client="Web", DeviceId="perf-1427", Device="perf", Version="1"`)
		inst.Handler().ServeHTTP(login, loginReq)
		var signed struct{ AccessToken string }
		if err = json.Unmarshal(login.Body.Bytes(), &signed); err != nil || signed.AccessToken == "" {
			t.Fatalf("login: %d %s", login.Code, login.Body)
		}
		uid, _ := ids.GUID(ids.User, viewer.ID)
		var played int
		_ = a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM state_watch WHERE user_id=? AND view_count>0 AND rating_key>=? AND rating_key<?`, viewer.ID, core.EpisodeKey(0, 0, 0), core.EpisodeKey(1<<30, 0, 0)).Scan(&played)
		t.Logf("%s viewer %d: %d played episode rows", name, viewer.ID, played)
		pluginView, _ := ids.GUID(ids.View, 100)
		base := "/Users/" + uid + "/Items?IncludeItemTypes=Episode&Recursive=true"
		for _, path := range []string{
			base + "&Limit=1",
			base + "&Limit=1&StartIndex=2040",
			base + "&SortBy=DatePlayed&SortOrder=Descending&Filters=IsPlayed&Limit=25",
			base + "&Filters=IsPlayed&Limit=25&StartIndex=25",
			"/Items/Counts?UserId=" + uid,
			"/Users/" + uid + "/Items?ParentId=" + pluginView + "&Recursive=true&Limit=1",
			"/Users/" + uid + "/Items?ParentId=" + pluginView + "&Recursive=true&SortBy=DatePlayed&SortOrder=Descending&Filters=IsPlayed&Limit=25",
		} {
			for pass := range 2 {
				measured, stats := store.WithQueryStats(reqmemo.With(ctx))
				stats.TrackAllStatements()
				req := httptest.NewRequest("GET", path, nil).WithContext(measured)
				req.Header.Set("Authorization", `MediaBrowser Client="Web", DeviceId="perf-1427", Device="perf", Version="1", Token="`+signed.AccessToken+`"`)
				w := httptest.NewRecorder()
				start := time.Now()
				inst.Handler().ServeHTTP(w, req)
				elapsed := time.Since(start)
				var body struct {
					Items            []json.RawMessage
					TotalRecordCount int
					EpisodeCount     int
				}
				_ = json.Unmarshal(w.Body.Bytes(), &body)
				t.Logf("%s v%d pass=%d %s: HTTP %d items=%d total=%d episodes=%d queries=%d rows=%d db=%s wall=%s",
					name, viewer.ID, pass, strings.TrimPrefix(path, base), w.Code, len(body.Items), body.TotalRecordCount, body.EpisodeCount,
					stats.Queries(), stats.Rows(), stats.DBTime().Round(time.Microsecond), elapsed.Round(time.Microsecond))
				if pass == 0 {
					for _, st := range stats.Statements() {
						t.Logf("    %dx %d rows %s %s %s", st.Count, st.Rows, st.Time.Round(time.Microsecond), st.Site, oneLine(st.SQL, 200))
						if os.Getenv("ETHER_1427_SQL") != "" && st.Time > 50*time.Millisecond {
							t.Logf("FULLSQL %s", st.SQL)
						}
					}
				}
			}
		}
	}
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + fmt.Sprintf("…(%d)", len(s))
	}
	return s
}
