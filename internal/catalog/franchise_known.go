package catalog

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/braedonsaunders/ether/internal/core"
	"github.com/braedonsaunders/ether/internal/store"
)

// A filtered library's franchise total (Plex totalSize on a movie section's
// collections) is the number of franchises with two browsable movies and a
// member the library admits. Proving each franchise walked every franchise.
//
// catalog_franchises.known_count keeps how many of a franchise's browsable
// movies have a known release, so it counts the franchise's catalogue tally
// members. Outside the titles the tally re-checks (plainTallyUnsettled), a
// plain library admits exactly the tally members that have released, and
// those are all of them. The total is then the franchise tally, less the
// franchises without a tally member (a partial index), corrected over the
// franchises that hold a re-checked title.
const (
	franchiseKnownComponent = "catalog_franchise_known"
	franchiseKnownVersion   = 1
)

func franchiseKnown(alias string) string {
	return "CASE WHEN " + alias + ".release_known=1 THEN 1 ELSE 0 END"
}

func franchiseKnownSQLite() string {
	member := franchiseMember
	nameVal := func(alias string) string {
		return `COALESCE(NULLIF(` + alias + `.collection_name,''), (SELECT name FROM catalog_collections WHERE tmdb_id=` + alias + `.collection_id), '')`
	}
	upsert := func(alias, where string) string {
		return `INSERT INTO catalog_franchises(collection_id,name,member_count,known_count)
 SELECT ` + alias + `.collection_id,` + nameVal(alias) + `,1,` + franchiseKnown(alias) + ` WHERE ` + where + `
 ON CONFLICT(collection_id) DO UPDATE SET
  member_count=catalog_franchises.member_count+1,
  known_count=catalog_franchises.known_count+excluded.known_count,
  name=CASE WHEN excluded.name<>'' THEN excluded.name ELSE catalog_franchises.name END;`
	}
	decrement := func(where string) string {
		return `UPDATE catalog_franchises SET member_count=member_count-1, known_count=known_count-` + franchiseKnown("old") + `
 WHERE collection_id=old.collection_id AND ` + where + `;
 DELETE FROM catalog_franchises WHERE collection_id=old.collection_id AND member_count<=0 AND ` + where + `;`
	}
	const columns = `type, browsable, adult, collection_id, collection_name, released_ts, release_known`
	changed := `(` + member("old") + `) IS NOT (` + member("new") + `) OR old.collection_id IS NOT new.collection_id OR old.collection_name IS NOT new.collection_name OR old.release_known IS NOT new.release_known`
	return `
DROP TRIGGER catalog_franchises_insert;
DROP TRIGGER catalog_franchises_delete;
DROP TRIGGER catalog_franchises_update;
CREATE TRIGGER catalog_franchises_insert AFTER INSERT ON catalog_titles
WHEN ` + member("new") + ` BEGIN ` + upsert("new", "1") + ` END;
CREATE TRIGGER catalog_franchises_delete AFTER DELETE ON catalog_titles
WHEN ` + member("old") + ` BEGIN ` + decrement("1") + ` END;
CREATE TRIGGER catalog_franchises_update AFTER UPDATE OF ` + columns + ` ON catalog_titles
WHEN ` + changed + ` BEGIN
 ` + decrement(member("old")) + `
 ` + upsert("new", member("new")) + `
END;
`
}

func franchiseKnownPostgres() string {
	nameVal := `COALESCE(NULLIF(NEW.collection_name,''), (SELECT name FROM catalog_collections WHERE tmdb_id=NEW.collection_id), '')`
	const columns = `type, browsable, adult, collection_id, collection_name, released_ts, release_known`
	changed := pgDistinct(`(` + franchiseMember("old") + `) IS NOT (` + franchiseMember("new") + `) OR old.collection_id IS NOT new.collection_id OR old.collection_name IS NOT new.collection_name OR old.release_known IS NOT new.release_known`)
	return `
CREATE OR REPLACE FUNCTION catalog_franchises_fn() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP IN ('UPDATE','DELETE') AND ` + franchiseMember("OLD") + ` THEN
  UPDATE catalog_franchises SET member_count=member_count-1, known_count=known_count-` + franchiseKnown("OLD") + ` WHERE collection_id=OLD.collection_id;
  DELETE FROM catalog_franchises WHERE collection_id=OLD.collection_id AND member_count<=0;
 END IF;
 IF TG_OP IN ('INSERT','UPDATE') AND ` + franchiseMember("NEW") + ` THEN
  INSERT INTO catalog_franchises(collection_id,name,member_count,known_count)
  VALUES (NEW.collection_id,` + nameVal + `,1,` + franchiseKnown("NEW") + `)
  ON CONFLICT(collection_id) DO UPDATE SET
   member_count=catalog_franchises.member_count+1,
   known_count=catalog_franchises.known_count+EXCLUDED.known_count,
   name=CASE WHEN EXCLUDED.name<>'' THEN EXCLUDED.name ELSE catalog_franchises.name END;
 END IF;
 RETURN NULL;
END $$;
DROP TRIGGER catalog_franchises_update ON catalog_titles;
CREATE TRIGGER catalog_franchises_update AFTER UPDATE OF ` + columns + ` ON catalog_titles
 FOR EACH ROW WHEN (` + changed + `) EXECUTE FUNCTION catalog_franchises_fn();
`
}

const franchiseKnownSchema = `
ALTER TABLE catalog_franchises ADD COLUMN known_count BIGINT NOT NULL DEFAULT 0;
CREATE INDEX catalog_franchises_unknown ON catalog_franchises(collection_id) WHERE member_count>=2 AND known_count=0;
`

// franchiseKnownRefresh recounts known_count for the franchises predicate
// selects.
func franchiseKnownRefresh(predicate string) string {
	return `UPDATE catalog_franchises SET known_count=(SELECT COUNT(*) FROM catalog_titles t
 WHERE t.collection_id=catalog_franchises.collection_id AND ` + franchiseMember("t") + ` AND t.release_known=1)
 WHERE ` + predicate
}

func init() {
	store.RegisterAfter(franchiseKnownComponent, "catalog")
	store.Register(franchiseKnownComponent, franchiseKnownVersion, "")
	chunk := func(pg bool) func(context.Context, *sql.Tx, string) (string, bool, error) {
		return func(ctx context.Context, tx *sql.Tx, cursor string) (string, bool, error) {
			if cursor == "" {
				ddl := franchiseKnownSchema + franchiseKnownSQLite()
				if pg {
					ddl = franchiseKnownSchema + franchiseKnownPostgres()
				}
				_, err := tx.ExecContext(ctx, ddl)
				return "0", false, err
			}
			return franchiseKnownBackfill(ctx, tx, cursor, pg)
		}
	}
	store.RegisterSQLiteChunks(franchiseKnownComponent, franchiseKnownVersion, chunk(false))
	store.RegisterPostgresChunks(franchiseKnownComponent, franchiseKnownVersion, chunk(true))
}

// franchiseKnownBackfill recounts one page of franchises. The triggers keep
// known_count's changes from the first chunk on; the page sets the value
// they change.
func franchiseKnownBackfill(ctx context.Context, tx *sql.Tx, cursor string, pg bool) (string, bool, error) {
	const page = 256
	after, err := strconv.ParseInt(cursor, 10, 64)
	if err != nil {
		return cursor, false, err
	}
	var last int64
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(collection_id),0),COUNT(*) FROM (
		SELECT collection_id FROM catalog_franchises WHERE collection_id>? ORDER BY collection_id LIMIT ?) page_ids`, after, page).Scan(&last, &n); err != nil {
		return cursor, false, err
	}
	if n == 0 {
		return cursor, true, nil
	}
	if pg {
		// A title write changes the row under its lock. Hold the page's
		// rows first, so the count below reads every write committed
		// before it and every later one adds to the value it sets.
		if _, err := tx.ExecContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM catalog_franchises
			WHERE collection_id>? AND collection_id<=? ORDER BY collection_id FOR UPDATE) l`, after, last); err != nil {
			return cursor, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, franchiseKnownRefresh(`collection_id>? AND collection_id<=?`), after, last); err != nil {
		return cursor, false, err
	}
	return strconv.FormatInt(last, 10), n < page, nil
}

// rebuildFranchiseKnown recounts every franchise after the tally was
// rebuilt from its titles. Before the migration it does nothing.
func rebuildFranchiseKnown(ctx context.Context, db execer, pg bool) error {
	var query string
	if pg {
		query = `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='catalog_franchises' AND column_name='known_count')`
	} else {
		query = `SELECT EXISTS(SELECT 1 FROM pragma_table_info('catalog_franchises') WHERE name='known_count')`
	}
	q, ok := db.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	})
	if !ok {
		return nil
	}
	var exists bool
	if err := q.QueryRowContext(ctx, query).Scan(&exists); err != nil || !exists {
		return err
	}
	_, err := db.ExecContext(ctx, franchiseKnownRefresh("1=1"))
	return err
}

// franchiseFilteredTotal answers FranchiseFilteredPage's exact total from
// the tally when f is a plain library scope. memberWhere and args are
// franchiseMemberWhere(f).
func (c *Catalog) franchiseFilteredTotal(ctx context.Context, f core.Filter, memberWhere string, args []any) (int, bool, error) {
	if ready, err := store.Applied(ctx, c.db, franchiseKnownComponent, franchiseKnownVersion); err != nil || !ready {
		return 0, false, err
	}
	shapeFilter := f
	shapeFilter.Type, shapeFilter.LocalOnly = core.TypeMovie, true
	unsettled, unsettledArgs, ok := c.plainTallyUnsettled(shapeFilter, shapeFilter, core.TypeMovie)
	if !ok || f.MaxContentRating != "" {
		return 0, false, nil
	}
	total, err := c.FranchiseTotal(ctx)
	if err != nil {
		return 0, false, err
	}
	// The franchises holding a re-checked title, found from those titles:
	// each is looked up by key, never by scanning the franchise members.
	// PostgreSQL would otherwise hash both sides, so the lookups are
	// fenced LATERAL subqueries there.
	touched := `(SELECT DISTINCT x.collection_id FROM (` + unsettled + `) u
		CROSS JOIN catalog_titles x ON x.key=u.key WHERE x.collection_id>0) c
		CROSS JOIN catalog_franchises f ON f.collection_id=c.collection_id WHERE f.member_count>=2`
	if store.DialectOf(c.db) == store.Postgres {
		touched = `(SELECT DISTINCT x.collection_id FROM (` + unsettled + `) u
		CROSS JOIN LATERAL (SELECT t.collection_id FROM catalog_titles t WHERE t.key=u.key AND t.collection_id>0 OFFSET 0) x) c
		CROSS JOIN LATERAL (SELECT f.collection_id,f.known_count FROM catalog_franchises f
			WHERE f.collection_id=c.collection_id AND f.member_count>=2 OFFSET 0) f`
	}
	var correction int
	query := `SELECT (SELECT COUNT(*) FROM catalog_franchises` + c.indexedBy("catalog_franchises_unknown") + ` WHERE member_count>=2 AND known_count=0)
	- COALESCE((SELECT SUM(CASE WHEN EXISTS (SELECT 1 FROM catalog_titles t` + c.indexedBy("catalog_franchise_member_order") + `
			WHERE t.collection_id>0 AND t.collection_id=f.collection_id AND (` + memberWhere + `) LIMIT 1 OFFSET 0) THEN 1 ELSE 0 END
		- CASE WHEN f.known_count>0 THEN 1 ELSE 0 END)
		FROM ` + touched + `),0)`
	all := append(append([]any(nil), args...), unsettledArgs...)
	if err := store.ScanRead(ctx, c.sqliteCatalogueReader(ctx), query, all, &correction); err != nil {
		return 0, false, err
	}
	return total - correction, true, nil
}
