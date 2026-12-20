package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/braedonsaunders/ether/internal/dburl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/sync/semaphore"
)

// TestPostgresEnv names the environment variable that points package tests
// at a PostgreSQL server instead of in-memory SQLite, e.g.
//
//	ETHER_TEST_POSTGRES='postgres://ether:ether@127.0.0.1:5432/ether?sslmode=disable' go test ./...
//
// Each test gets a database of its own, copied from a template the test
// process migrated once (see OpenTestPostgres), that is dropped when the
// *sql.DB is closed.
const TestPostgresEnv = "ETHER_TEST_POSTGRES"

// testSchemaPrefix marks throwaway schemas; the name embeds the creation
// time so abandoned schemas (a test that never closed its DB, a killed run)
// can be swept later.
const testSchemaPrefix = "ether_test_"

// memoryDSN opens a private in-memory SQLite database.
const memoryDSN = "file::memory:?_pragma=foreign_keys(1)"

// OpenMemory is a migrated, empty database for tests: in-memory SQLite (a
// single connection), or a fresh PostgreSQL database (OpenTestPostgres) when
// TestPostgresEnv is set. The SQLite database is a copy of the process's migrated image (see
// migratedImage), so a package of tests migrates once.
func OpenMemory(ctx context.Context) (*sql.DB, error) {
	if u := os.Getenv(TestPostgresEnv); u != "" {
		return OpenTestPostgres(ctx, u)
	}
	image, err := migratedImage(ctx, nil)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite-cached", memoryDSN)
	if err != nil {
		return nil, err
	}
	// The database lives in this one connection; a second would be a
	// different, empty database.
	db.SetMaxOpenConns(1)
	if err := withSQLiteConn(ctx, db, func(c sqliteImage) error { return c.Deserialize(image) }); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: load migrated test database: %w", err)
	}
	return db, nil
}

// OpenMemoryFixture limits fresh PostgreSQL fixture DDL to the selected
// components and their connected migration dependencies. Including both
// directions keeps triggers and foreign keys installed by other components
// on tables in the fixture. SQLite continues to copy its full migrated image.
func OpenMemoryFixture(ctx context.Context, selectComponent func(string) bool) (*sql.DB, error) {
	rawURL := os.Getenv(TestPostgresEnv)
	if rawURL == "" {
		return OpenMemory(ctx)
	}
	steps := registered()
	registeredComponents := make(map[string]bool)
	selected := make(map[string]bool)
	var queue []string
	for _, m := range steps {
		if registeredComponents[m.component] {
			continue
		}
		registeredComponents[m.component] = true
		if selectComponent(m.component) {
			selected[m.component] = true
			queue = append(queue, m.component)
		}
	}
	if len(queue) == 0 {
		return nil, errors.New("store: no migrations selected for test fixture")
	}

	neighbors := make(map[string][]string)
	regMu.Lock()
	for component, requirements := range dependencies {
		if !registeredComponents[component] {
			continue
		}
		for requirement := range requirements {
			if registeredComponents[requirement] {
				neighbors[component] = append(neighbors[component], requirement)
				neighbors[requirement] = append(neighbors[requirement], component)
			}
		}
	}
	regMu.Unlock()
	for i := 0; i < len(queue); i++ {
		for _, component := range neighbors[queue[i]] {
			if !selected[component] {
				selected[component] = true
				queue = append(queue, component)
			}
		}
	}

	ceiling := make(map[string]int)
	for component := range registeredComponents {
		if !selected[component] {
			// Component versions start at 1.
			ceiling[component] = 0
		}
	}
	return OpenTestPostgres(WithMigrationCeiling(ctx, ceiling), rawURL)
}

// TB is the part of testing.TB that OpenTest uses.
type TB interface {
	Helper()
	Fatalf(format string, args ...any)
	Cleanup(func())
}

// OpenTest is OpenMemory for a test: it fails the test on error and closes
// (on PostgreSQL: drops) the database when the test ends.
func OpenTest(t TB) *sql.DB {
	t.Helper()
	db, err := OpenMemory(context.Background())
	if err != nil {
		t.Fatalf("store: open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			slog.Default().Warn("close test database", "err", err)
		}
	})
	return db
}

var sweepOnce sync.Once

// testTrigramInstall installs pg_trgm for every test schema of a database.
// Its owning schema must outlive each fixture, including fixtures running in
// other package processes: an extension belongs to the database, so whichever
// schema created it first would hold the operator class every other schema's
// trigram indexes name, and dropping that schema would take them with it.
var testTrigramInstall = `DO $$ BEGIN` + fmt.Sprintf(postgresTrigramInstall, `
  CREATE SCHEMA IF NOT EXISTS ether_test_extensions;
  CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA ether_test_extensions;`) + `
EXCEPTION WHEN insufficient_privilege OR undefined_file OR feature_not_supported THEN
 NULL; -- Like production, the test database can run without pg_trgm.
END $$;`

// InstallTestPostgresExtensions installs pg_trgm on the server at rawURL the
// way OpenTestPostgres does, for a test that creates its own schemas: call it
// before migrating any of them, so none of them owns the extension.
func InstallTestPostgresExtensions(ctx context.Context, rawURL string) error {
	cfg, err := pgx.ParseConfig(rawURL)
	if err != nil {
		return fmt.Errorf("store: invalid %s URL %s", TestPostgresEnv, dburl.Redact(rawURL))
	}
	return adminExec(ctx, cfg, testTrigramInstall)
}

// OpenTestPostgres returns a migrated, empty PostgreSQL database for one
// test on the server at rawURL. Closing the *sql.DB drops it.
//
// When the role may create databases, the database is a copy of a template
// this process migrated once (one template per migration ceiling, see
// WithMigrationCeiling): CREATE DATABASE … TEMPLATE copies files instead of
// replaying every migration, so a test pays milliseconds instead of the
// whole migration. Each test still gets a database of its own; nothing is
// shared between tests. The template belongs to this test binary, so a
// changed migration (SQL or Go) is always in it. Without CREATEDB the test
// gets a freshly migrated schema in rawURL's database instead.
//
// TestPostgresURL returns a URL for further connections to the same
// database and schema.
func OpenTestPostgres(ctx context.Context, rawURL string) (*sql.DB, error) {
	p, err := testPostgresFor(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	if !p.createDB {
		return openTestSchema(ctx, p)
	}
	template, err := p.template(ctx)
	if err != nil {
		return nil, err
	}
	name, err := p.copy(ctx, template)
	if err != nil {
		return nil, err
	}
	conf := p.cfg.Copy()
	conf.Database = name
	if conf.RuntimeParams == nil {
		conf.RuntimeParams = map[string]string{}
	}
	conf.RuntimeParams["search_path"] = testCloneSchema
	conf.RuntimeParams["application_name"] = "ether-test"
	commits := &postgresCatalogueCommitObserver{}
	var db *sql.DB
	drop := func() error {
		postgresCatalogueCommitObservers.Delete(db)
		testPostgresURLs.Delete(db)
		return dropTestDatabase(context.Background(), p.cfg, name)
	}
	db = sql.OpenDB(newPGConnector(conf, drop, stdlib.OptionBeforeConnect(commits.configure)))
	// Keep the footprint small: tests that never Close their DB must not
	// exhaust the server's connections, so idle ones are reaped quickly.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(2 * time.Second)
	// The template is migrated; opening checks it the way every open does.
	if err := preparePostgres(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	postgresCatalogueCommitObservers.Store(db, commits)
	testPostgresURLs.Store(db, p.url(name, testCloneSchema))
	return db, nil
}

// TestPostgresURL is a connection URL for the database and schema of db, a
// database opened by OpenTest, OpenMemory or OpenTestPostgres on PostgreSQL:
// a test that runs several pools or nodes on one database opens them with
// it. It returns "" for any other *sql.DB.
func TestPostgresURL(db *sql.DB) string {
	u, _ := testPostgresURLs.Load(db)
	s, _ := u.(string)
	return s
}

var testPostgresURLs sync.Map // test *sql.DB -> URL of its database and schema

// testCloneSchema is the schema of every template and so of every copy.
// Migrations write current_schema() into function bodies, so a copy must
// keep the template's schema name.
const testCloneSchema = "ether_test"

// testDatabasePrefix starts the name of every template and test database:
// ether_t_<lease>_<suffix>. The lease (testPostgres.lease) says which test
// process owns the database.
const testDatabasePrefix = "ether_t_"

// testLeaseLockClass is the first key of the advisory lock each test process
// holds for its lease ("EtTD").
const testLeaseLockClass = 0x45745444

// testPostgres is this process's state for one ETHER_TEST_POSTGRES URL.
type testPostgres struct {
	raw      string
	cfg      *pgx.ConnConfig
	createDB bool
	// lease names this process's databases. A session advisory lock on it
	// is held by hold until the process exits, which is how a later test
	// process tells an abandoned database from one still in use.
	lease  uint32
	hold   *pgx.Conn
	locale string // CREATE DATABASE options matching rawURL's database
	seq    atomic.Uint64

	mu        sync.Mutex
	templates map[string]*testTemplate
}

type testTemplate struct {
	ready chan struct{}
	name  string
	err   error

	// spare is a copy made ahead of the test that takes it, once the
	// template has been copied twice (a template copied once, such as an
	// old release's schema, gets no spare).
	spare     chan string
	copies    atomic.Int32
	refilling atomic.Bool
}

// copy creates a test database from template, or hands over the spare one.
func (p *testPostgres) copy(ctx context.Context, t *testTemplate) (string, error) {
	var name string
	select {
	case name = <-t.spare:
	default:
		var err error
		if name, err = p.createCopy(ctx, t.name); err != nil {
			return "", err
		}
	}
	if t.copies.Add(1) >= 2 && t.refilling.CompareAndSwap(false, true) {
		go func() {
			defer t.refilling.Store(false)
			if spare, err := p.createCopy(context.WithoutCancel(ctx), t.name); err == nil {
				t.spare <- spare // waits while an earlier spare is unclaimed
			}
		}()
	}
	return name, nil
}

func (p *testPostgres) createCopy(ctx context.Context, template string) (string, error) {
	name := p.name(strconv.FormatUint(p.seq.Add(1), 10))
	if err := adminExec(ctx, p.cfg, `CREATE DATABASE `+pgx.Identifier{name}.Sanitize()+` TEMPLATE `+pgx.Identifier{template}.Sanitize()); err != nil {
		return "", fmt.Errorf("store: create test database: %w", err)
	}
	return name, nil
}

var (
	testPostgresMu sync.Mutex
	testPostgres_  = map[string]*testPostgres{}
)

func testPostgresFor(ctx context.Context, rawURL string) (*testPostgres, error) {
	testPostgresMu.Lock()
	defer testPostgresMu.Unlock()
	if p := testPostgres_[rawURL]; p != nil {
		return p, nil
	}
	cfg, err := pgx.ParseConfig(rawURL)
	if err != nil {
		return nil, fmt.Errorf("store: invalid %s URL %s", TestPostgresEnv, dburl.Redact(rawURL))
	}
	p := &testPostgres{raw: rawURL, cfg: cfg, templates: map[string]*testTemplate{}}
	hold, err := pgx.ConnectConfig(ctx, cfg.Copy())
	if err != nil {
		return nil, fmt.Errorf("store: connect to test postgres: %w", err)
	}
	if err := hold.QueryRow(ctx, `SELECT rolcreatedb OR rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&p.createDB); err != nil {
		hold.Close(context.Background())
		return nil, fmt.Errorf("store: read test role: %w", err)
	}
	if !p.createDB {
		hold.Close(context.Background())
		testPostgres_[rawURL] = p
		return p, nil
	}
	if p.locale, err = databaseLocale(ctx, hold); err != nil {
		hold.Close(context.Background())
		return nil, err
	}
	for {
		var rnd [4]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			hold.Close(context.Background())
			return nil, err
		}
		p.lease = binary.BigEndian.Uint32(rnd[:]) & 0x7fffffff
		var got bool
		if err := hold.QueryRow(ctx, `SELECT pg_try_advisory_lock($1::int4, $2::int4)`, int32(testLeaseLockClass), int32(p.lease)).Scan(&got); err != nil {
			hold.Close(context.Background())
			return nil, fmt.Errorf("store: take test database lease: %w", err)
		}
		if got {
			break
		}
	}
	// hold stays open, unused, for the life of the process.
	p.hold = hold
	testPostgres_[rawURL] = p
	go sweepTestDatabases(context.WithoutCancel(ctx), cfg, p.lease)
	return p, nil
}

func (p *testPostgres) name(suffix string) string {
	return fmt.Sprintf("%s%08x_%s", testDatabasePrefix, p.lease, suffix)
}

// url is rawURL pointed at database and schema.
func (p *testPostgres) url(database, schema string) string {
	u, err := url.Parse(p.raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return ""
	}
	if database != "" {
		u.Path = "/" + database
		u.RawPath = ""
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// template returns the template for ctx's migration ceiling, building it
// the first time.
func (p *testPostgres) template(ctx context.Context) (*testTemplate, error) {
	ceiling, _ := ctx.Value(ceilingKey{}).(map[string]int)
	key := ceilingString(ceiling)
	p.mu.Lock()
	t := p.templates[key]
	if t == nil {
		t = &testTemplate{ready: make(chan struct{}), spare: make(chan string, 1)}
		p.templates[key] = t
		name := p.name("tpl" + strconv.Itoa(len(p.templates)))
		p.mu.Unlock()
		// The template outlives this test: build it without its deadline.
		t.name, t.err = name, p.buildTemplate(context.WithoutCancel(ctx), name)
		close(t.ready)
	} else {
		p.mu.Unlock()
		select {
		case <-t.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return t, t.err
}

func ceilingString(ceiling map[string]int) string {
	if ceiling == nil {
		return ""
	}
	parts := make([]string, 0, len(ceiling))
	for c, v := range ceiling {
		parts = append(parts, c+"="+strconv.Itoa(v))
	}
	slices.Sort(parts)
	return "ceiling:" + strings.Join(parts, ",")
}

func (p *testPostgres) buildTemplate(ctx context.Context, name string) error {
	ident := pgx.Identifier{name}.Sanitize()
	// template0 takes any locale; the options copy rawURL's database.
	if err := adminExec(ctx, p.cfg, `CREATE DATABASE `+ident+` TEMPLATE template0`+p.locale); err != nil {
		return fmt.Errorf("store: create test template: %w", err)
	}
	conf := p.cfg.Copy()
	conf.Database = name
	// pg_trgm belongs to the database; install it the way OpenTestPostgres
	// always has, outside the schema the tests use.
	if err := adminExec(ctx, conf, testTrigramInstall+`CREATE SCHEMA `+testCloneSchema); err != nil {
		return fmt.Errorf("store: prepare test template: %w", err)
	}
	if conf.RuntimeParams == nil {
		conf.RuntimeParams = map[string]string{}
	}
	conf.RuntimeParams["search_path"] = testCloneSchema
	conf.RuntimeParams["application_name"] = "ether-test"
	db := sql.OpenDB(newPGConnector(conf, nil))
	if err := schemaWork.Acquire(ctx, 1); err != nil {
		return errors.Join(err, db.Close())
	}
	err := preparePostgres(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	schemaWork.Release(1)
	// CREATE DATABASE … TEMPLATE refuses a template with open connections.
	if err := errors.Join(err, db.Close()); err != nil {
		return fmt.Errorf("store: migrate test template: %w", err)
	}
	// Nothing connects to the template again, so no copy waits for one
	// (autovacuum skips databases that refuse connections).
	if err := adminExec(ctx, p.cfg, `ALTER DATABASE `+ident+` ALLOW_CONNECTIONS false`); err != nil {
		return fmt.Errorf("store: seal test template: %w", err)
	}
	return nil
}

// databaseLocale is the CREATE DATABASE options that give a new database the
// encoding and locale of conn's database, so tests sort text as they did in
// it. pg_database's locale columns differ across server versions.
func databaseLocale(ctx context.Context, conn *pgx.Conn) (string, error) {
	var enc, collate, ctype string
	var provider, locale, rules *string
	if err := conn.QueryRow(ctx, `SELECT pg_encoding_to_char(d.encoding), d.datcollate, d.datctype,
		to_jsonb(d)->>'datlocprovider', COALESCE(to_jsonb(d)->>'datlocale', to_jsonb(d)->>'daticulocale'), to_jsonb(d)->>'daticurules'
		FROM pg_database d WHERE d.datname = current_database()`).Scan(&enc, &collate, &ctype, &provider, &locale, &rules); err != nil {
		return "", fmt.Errorf("store: read test database locale: %w", err)
	}
	lit := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	opts := " ENCODING " + lit(enc) + " LC_COLLATE " + lit(collate) + " LC_CTYPE " + lit(ctype)
	if provider != nil && locale != nil {
		switch *provider {
		case "i":
			opts += " LOCALE_PROVIDER icu ICU_LOCALE " + lit(*locale)
			if rules != nil && *rules != "" {
				opts += " ICU_RULES " + lit(*rules)
			}
		case "b":
			opts += " LOCALE_PROVIDER builtin BUILTIN_LOCALE " + lit(*locale)
		}
	}
	return opts, nil
}

// dropTestDatabase drops a test database, ending any connection a test left
// open.
func dropTestDatabase(ctx context.Context, cfg *pgx.ConnConfig, name string) error {
	dctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return adminExec(dctx, cfg, `DROP DATABASE IF EXISTS `+pgx.Identifier{name}.Sanitize()+` WITH (FORCE)`)
}

// sweepTestDatabases drops the templates and test databases of test
// processes that have exited: their lease lock is gone. A process takes its
// lease before it creates a database, so a live process is never swept.
func sweepTestDatabases(ctx context.Context, cfg *pgx.ConnConfig, own uint32) {
	conn, err := pgx.ConnectConfig(ctx, cfg.Copy())
	if err != nil {
		return
	}
	defer conn.Close(context.Background())
	held := map[uint64]bool{}
	rows, err := conn.Query(ctx, `SELECT objid::bigint FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 2 AND classid::bigint = $1`, int64(testLeaseLockClass))
	if err != nil {
		return
	}
	for rows.Next() {
		var lease int64
		if rows.Scan(&lease) == nil {
			held[uint64(lease)] = true
		}
	}
	rows.Close()
	rows, err = conn.Query(ctx, `SELECT datname FROM pg_database WHERE datname LIKE 'ether\_t\_%'`)
	if err != nil {
		return
	}
	var stale []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) != nil {
			continue
		}
		lease, _, ok := strings.Cut(strings.TrimPrefix(name, testDatabasePrefix), "_")
		n, err := strconv.ParseUint(lease, 16, 32)
		if !ok || err != nil || len(lease) != 8 || uint32(n) == own || held[n] {
			continue
		}
		stale = append(stale, name)
	}
	rows.Close()
	for _, name := range stale {
		if err := dropTestDatabase(ctx, cfg, name); err != nil {
			slog.Default().Warn("drop abandoned test database", "database", name, "err", err)
		}
	}
}

// openTestSchema is OpenTestPostgres for a role that cannot create
// databases: a uniquely named schema in rawURL's database, migrated from
// scratch. Closing the DB drops the schema.
func openTestSchema(ctx context.Context, p *testPostgres) (*sql.DB, error) {
	cfg := p.cfg
	sweepOnce.Do(func() { sweepTestSchemas(ctx, cfg) })
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	schema := testSchemaPrefix + strconv.FormatInt(time.Now().Unix(), 10) + "_" + hex.EncodeToString(rnd[:])
	if err := adminExec(ctx, cfg, testTrigramInstall+`CREATE SCHEMA `+schema); err != nil {
		return nil, fmt.Errorf("store: create test schema: %w", err)
	}
	conf := cfg.Copy()
	if conf.RuntimeParams == nil {
		conf.RuntimeParams = map[string]string{}
	}
	conf.RuntimeParams["search_path"] = schema
	conf.RuntimeParams["application_name"] = "ether-test"
	commits := &postgresCatalogueCommitObserver{}
	var db *sql.DB
	drop := func() error {
		postgresCatalogueCommitObservers.Delete(db)
		testPostgresURLs.Delete(db)
		return dropTestSchema(context.Background(), cfg, schema)
	}
	db = sql.OpenDB(newPGConnector(conf, drop, stdlib.OptionBeforeConnect(commits.configure)))
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(2 * time.Second)
	if err := schemaWork.Acquire(ctx, 1); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	err := preparePostgres(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	schemaWork.Release(1)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	postgresCatalogueCommitObservers.Store(db, commits)
	testPostgresURLs.Store(db, p.url("", schema))
	return db, nil
}

// Fresh migrations hold their DDL locks until commit, and DROP SCHEMA CASCADE
// (openTestSchema) locks the entire fixture. Budget both against the same shared lock table:
// allow two migrations or one exclusive drop in this test process.
const schemaMigrationSlots = 2

var schemaWork = semaphore.NewWeighted(schemaMigrationSlots)

func dropTestSchema(ctx context.Context, cfg *pgx.ConnConfig, schema string) error {
	// Queue outside the DDL timeout so a burst of test cleanups still drops
	// every schema. A queued drop also stops new migrations from barging in.
	if err := schemaWork.Acquire(ctx, schemaMigrationSlots); err != nil {
		return err
	}
	defer schemaWork.Release(schemaMigrationSlots)
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return adminExec(dctx, cfg, `SET lock_timeout = '5s'; DROP SCHEMA IF EXISTS `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
}

func adminExec(ctx context.Context, cfg *pgx.ConnConfig, sql string) error {
	conn, err := pgx.ConnectConfig(ctx, cfg.Copy())
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	_, err = conn.Exec(ctx, sql)
	return err
}

// sweepTestSchemas drops throwaway schemas older than two hours.
func sweepTestSchemas(ctx context.Context, cfg *pgx.ConnConfig) {
	conn, err := pgx.ConnectConfig(ctx, cfg.Copy())
	if err != nil {
		return
	}
	defer conn.Close(context.Background())
	rows, err := conn.Query(ctx, `SELECT nspname FROM pg_namespace WHERE nspname LIKE 'ether\_test\_%'`)
	if err != nil {
		return
	}
	var stale []string
	cutoff := time.Now().Add(-2 * time.Hour).Unix()
	for rows.Next() {
		var name string
		if rows.Scan(&name) != nil {
			continue
		}
		ts, _, _ := strings.Cut(strings.TrimPrefix(name, testSchemaPrefix), "_")
		if n, err := strconv.ParseInt(ts, 10, 64); err == nil && n < cutoff {
			stale = append(stale, name)
		}
	}
	if err := rows.Err(); err != nil {
		slog.Default().Warn("sweep test schemas", "err", err)
	}
	rows.Close()
	for _, name := range stale {
		if err := dropTestSchema(ctx, cfg, name); err != nil {
			slog.Default().Warn("drop stale test schema", "schema", name, "err", err)
		}
	}
}
