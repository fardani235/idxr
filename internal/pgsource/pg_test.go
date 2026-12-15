package pgsource

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// fakeServer is a database/sql driver that answers the catalog queries from
// a script and records what was sent. It behaves like PostgreSQL where the
// client depends on it: after a statement fails, every statement fails
// until the transaction is rolled back to a savepoint.
type fakeServer struct {
	mu sync.Mutex
	// rows are the answers by query name, the text between "idxr:" and the
	// end of the comment a statement starts with.
	rows map[string][][]driver.Value
	// fail are the errors by query name.
	fail map[string]error
	// sample answers a sample query, by its text.
	sample func(query string) ([][]driver.Value, error)

	// stall names a query that never answers: it waits for its context.
	stall string

	statements []string
	begins     []driver.TxOptions
	connects   int
	commits    int
	rollbacks  int
	aborted    bool
}

var queryName = regexp.MustCompile(`^/\* idxr:([a-z-]+) \*/`)

func (f *fakeServer) Connect(context.Context) (driver.Conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connects++
	return &fakeConn{f: f}, nil
}
func (f *fakeServer) Driver() driver.Driver { return fakeDriver{} }

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) { return nil, errors.New("not used") }

type fakeConn struct{ f *fakeServer }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("not used") }

func (c *fakeConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.begins = append(c.f.begins, opts)
	c.f.aborted = false
	return fakeTx{c.f}, nil
}

type fakeTx struct{ f *fakeServer }

func (t fakeTx) Commit() error   { t.f.mu.Lock(); t.f.commits++; t.f.mu.Unlock(); return nil }
func (t fakeTx) Rollback() error { t.f.mu.Lock(); t.f.rollbacks++; t.f.mu.Unlock(); return nil }

var errAborted = &pgconn.PgError{Severity: "ERROR", Code: "25P02", Message: "current transaction is aborted, commands ignored until end of transaction block"}

func (c *fakeConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.statements = append(c.f.statements, query)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if query == rollbackSQL {
		c.f.aborted = false
		return driver.RowsAffected(0), nil
	}
	if c.f.aborted {
		return nil, errAborted
	}
	if err := c.f.fail[query]; err != nil {
		c.f.aborted = true
		return nil, err
	}
	return driver.RowsAffected(0), nil
}

func (c *fakeConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.statements = append(c.f.statements, query)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.f.aborted {
		return nil, errAborted
	}
	m := queryName.FindStringSubmatch(query)
	if m == nil {
		c.f.aborted = true
		return nil, fmt.Errorf("the fake server does not know %q", query)
	}
	name := m[1]
	if name == c.f.stall {
		c.f.mu.Unlock()
		<-ctx.Done()
		c.f.mu.Lock()
		return nil, ctx.Err()
	}
	if err := c.f.fail[name]; err != nil {
		c.f.aborted = true
		return nil, err
	}
	var rows [][]driver.Value
	switch name {
	case "session":
		rows = c.f.rows[name]
		if rows == nil {
			rows = [][]driver.Value{{"", "", "", "", "", "", "", "", "", "on", "180001"}}
		}
	case "sample-session":
		rows = [][]driver.Value{{"10000"}}
	case "sample":
		if c.f.sample == nil {
			return &fakeRows{}, nil
		}
		got, err := c.f.sample(query)
		if err != nil {
			c.f.aborted = true
			return nil, err
		}
		rows = got
	default:
		rows = c.f.rows[name]
	}
	return &fakeRows{rows: rows}, nil
}

type fakeRows struct {
	rows [][]driver.Value
	at   int
}

func (r *fakeRows) Columns() []string {
	n := 0
	if len(r.rows) > 0 {
		n = len(r.rows[0])
	}
	return make([]string, n)
}
func (r *fakeRows) Close() error { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.at >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.at])
	r.at++
	return nil
}

func (f *fakeServer) catalog(password string) *pgCatalog {
	return &pgCatalog{
		open:  func() (*sql.DB, error) { return sql.OpenDB(f), nil },
		scrub: func(text string) string { return redact(text, password) },
	}
}

// names are the names of the statements that were sent, in order.
func (f *fakeServer) names() []string {
	var out []string
	for _, s := range f.statements {
		if m := queryName.FindStringSubmatch(s); m != nil {
			out = append(out, m[1])
		} else {
			out = append(out, s)
		}
	}
	return out
}

// shopServer answers with a small schema.
func shopServer() *fakeServer {
	return &fakeServer{rows: map[string][][]driver.Value{
		"schemas": {{"public"}, {"reports"}},
		"relations": {
			{int64(100), "public", "customers", "r", "People who buy", "", "", int64(0)},
			{int64(101), "public", "orders", "r", "", "", "", int64(0)},
			{int64(102), "public", "events", "p", "", "RANGE (at)", "", int64(0)},
			{int64(103), "public", "big_orders", "v", "", "", " SELECT id FROM public.orders;", int64(30)},
			{int64(104), "reports", "totals", "m", "", "", " SELECT 1;", int64(10)},
			// What a server that does not filter might send: a system
			// schema, a schema that was not listed, a kind that is not
			// copied, and the same object twice.
			{int64(1), "pg_catalog", "pg_class", "r", "", "", "", int64(0)},
			{int64(2), "information_schema", "tables", "v", "", "", "x", int64(1)},
			{int64(3), "hidden", "t", "r", "", "", "", int64(0)},
			{int64(4), "public", "outside", "f", "", "", "", int64(0)},
			{int64(5), "public", "ticket_seq", "S", "", "", "", int64(0)},
			{int64(100), "public", "customers", "r", "again", "", "", int64(0)},
		},
		"types": {
			{int64(300), "public", "mood", "e", int64(0), "How it feels", "", false, "", ""},
			{int64(301), "public", "positive", "d", int64(0), "", "integer", true, "1", ""},
			{int64(302), "public", "span", "r", int64(0), "", "", false, "", "numeric"},
			{int64(303), "public", "pair", "c", int64(900), "", "", false, "", ""},
			{int64(9), "pg_catalog", "int4", "b", int64(0), "", "", false, "", ""},
		},
		"columns": {
			{int64(100), "id", "bigint", true, "", "", "a", "", false},
			{int64(100), "name", "text", false, "", "", "", "The name", false},
			{int64(100), "photo", "bytea", false, "", "", "", "", true},
			{int64(100), "shout", "text", false, "upper(name)", "s", "", "", false},
			{int64(101), "id", "integer", true, "nextval('public.orders_id_seq'::regclass)", "", "", "", false},
			{int64(101), "we\"ird col", "text", false, "", "", "d", "", false},
			{int64(102), "at", "date", true, "", "", "", "", false},
			{int64(103), "id", "integer", false, "", "", "", "", false},
			{int64(104), "n", "integer", false, "", "", "", "", false},
			{int64(900), "left_side", "integer", false, "", "", "", "", false},
			{int64(900), "right_side", "text", false, "", "", "", "", false},
			// Columns of a relation that is not copied are dropped.
			{int64(777), "ghost", "text", false, "", "", "", "", false},
		},
		"constraints": {
			{int64(100), int64(0), "customers_pkey", "p", "PRIMARY KEY (id)"},
			{int64(101), int64(0), "orders_customer_fk", "f", "FOREIGN KEY (id) REFERENCES public.customers(id)"},
			{int64(0), int64(301), "positive_check", "c", "CHECK (VALUE > 0)"},
			{int64(777), int64(0), "ghost_check", "c", "CHECK (true)"},
			{int64(0), int64(0), "nothing", "c", "CHECK (true)"},
		},
		"indexes": {
			{int64(100), "customers_pkey", "CREATE UNIQUE INDEX customers_pkey ON public.customers USING btree (id)"},
			{int64(104), "totals_idx", "CREATE INDEX totals_idx ON reports.totals USING btree (n)"},
			{int64(777), "ghost_idx", "CREATE INDEX"},
		},
		"triggers": {
			{int64(101), "orders_stamp", "CREATE TRIGGER orders_stamp BEFORE INSERT ON public.orders FOR EACH ROW EXECUTE FUNCTION public.stamp()"},
			{int64(777), "ghost_trigger", "CREATE TRIGGER"},
		},
		"functions": {
			{int64(200), "public", "order_total", "f", "bigint", "cust bigint", "numeric", "plpgsql", "s",
				"CREATE OR REPLACE FUNCTION public.order_total(cust bigint) ...", int64(58), "Adds up"},
			// A SQL-standard body is in the definition: prosrc is empty for it.
			{int64(201), "public", "add", "f", "integer, integer", "a integer, b integer", "integer", "sql", "i",
				"CREATE OR REPLACE FUNCTION public.add(a integer, b integer)\n RETURNS integer\n LANGUAGE sql\nBEGIN ATOMIC\n SELECT (a + b);\nEND", int64(110), ""},
			{int64(202), "public", "touch", "p", "", "", "", "sql", "v", "CREATE OR REPLACE PROCEDURE public.touch() ...", int64(45), ""},
			// An aggregate and a window function are not copied, whatever
			// the server sends.
			{int64(203), "public", "total_of", "a", "numeric", "numeric", "numeric", "internal", "i", "", int64(0), ""},
			{int64(204), "public", "ranker", "w", "", "", "bigint", "internal", "i", "", int64(0), ""},
			{int64(205), "pg_catalog", "now", "f", "", "", "timestamptz", "internal", "s", "x", int64(1), ""},
		},
		"labels": {
			{int64(300), "sad"}, {int64(300), "ok"}, {int64(300), "happy"}, {int64(999), "ghost"},
		},
		"extensions": {
			{int64(400), "pgcrypto", "1.3", "public", "cryptographic functions"},
			{int64(401), "plpgsql", "1.0", "pg_catalog", "PL/pgSQL procedural language"},
		},
		"primary-keys": {
			{int64(100), "id"}, {int64(777), "ghost"},
		},
	}}
}

// The words that start a statement that writes. None of them is in any
// statement the client sends, as a word in upper case.
var writeWord = regexp.MustCompile(`\b(INSERT|UPDATE|DELETE|MERGE|CREATE|ALTER|DROP|TRUNCATE|GRANT|REVOKE|COPY|LOCK|VACUUM|ANALYZE|REINDEX|CLUSTER|REFRESH|COMMENT|CALL|DO|EXECUTE|PREPARE|SET|RESET|NOTIFY|LISTEN|COMMIT|BEGIN|START|IMPORT|SECURITY|nextval|setval|pg_advisory|lo_)\b`)

// statementStart is how every statement the client sends begins.
var statementStart = regexp.MustCompile(`^(/\* idxr:[a-z-]+ \*/ SELECT\b|SAVEPOINT idxr_sample$|ROLLBACK TO SAVEPOINT idxr_sample$|RELEASE SAVEPOINT idxr_sample$)`)

func noWrite(t *testing.T, f *fakeServer) {
	t.Helper()
	for _, s := range f.statements {
		if !statementStart.MatchString(s) {
			t.Errorf("a statement that is not a read was sent: %q", s)
		}
		if m := writeWord.FindString(s); m != "" && s != rollbackSQL && s != savepointSQL && s != releaseSQL {
			t.Errorf("the statement holds %q: %q", m, s)
		}
		if strings.Contains(s, ";") {
			t.Errorf("the statement holds a second statement: %q", s)
		}
	}
	if f.commits != 0 {
		t.Errorf("the transaction was committed %d times", f.commits)
	}
	for _, opts := range f.begins {
		if !opts.ReadOnly || sql.IsolationLevel(opts.Isolation) != sql.LevelRepeatableRead {
			t.Errorf("a transaction was opened with %+v", opts)
		}
	}
}

// Task 2.1, 2.2: one read-only transaction, the object set, and no write.
func TestCatalogReadsInOneReadOnlyTransaction(t *testing.T) {
	f := shopServer()
	snap, err := f.catalog("pw").Read(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	// One connection, one transaction, read-only and repeatable read,
	// rolled back at the end and never committed.
	if f.connects != 1 || len(f.begins) != 1 || f.rollbacks != 1 || f.commits != 0 {
		t.Fatalf("connects %d, begins %d, rollbacks %d, commits %d", f.connects, len(f.begins), f.rollbacks, f.commits)
	}
	noWrite(t, f)
	want := []string{"session", "schemas", "relations", "types", "columns", "constraints", "indexes", "triggers", "functions", "labels", "extensions"}
	if got := f.names(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("statements %v", got)
	}

	// The object set, grouped by object.
	var rels []string
	rel := map[string]Relation{}
	for _, r := range snap.Relations {
		rels = append(rels, r.Schema+"."+r.Name+":"+r.Kind)
		rel[r.Name] = r
	}
	if strings.Join(rels, " ") != "public.customers:r public.orders:r public.events:p public.big_orders:v reports.totals:m" {
		t.Fatalf("relations %v", rels)
	}
	c := rel["customers"]
	if c.Comment != "People who buy" || len(c.Columns) != 4 || c.Columns[0].Identity != "always" || !c.Columns[0].NotNull ||
		c.Columns[1].Comment != "The name" || c.Columns[3].Generated != "s" || c.Columns[3].Default != "upper(name)" ||
		len(c.Constraints) != 1 || c.Constraints[0].Kind != "p" || len(c.Indexes) != 1 || len(c.Triggers) != 0 {
		t.Fatalf("%+v", c)
	}
	o := rel["orders"]
	if len(o.Columns) != 2 || o.Columns[1].Identity != "by default" || len(o.Constraints) != 1 || o.Constraints[0].Kind != "f" ||
		len(o.Triggers) != 1 || o.Triggers[0].Name != "orders_stamp" {
		t.Fatalf("%+v", o)
	}
	if e := rel["events"]; e.PartitionKey != "RANGE (at)" {
		t.Fatalf("%+v", e)
	}
	if v := rel["big_orders"]; v.Definition != " SELECT id FROM public.orders;" || v.DefinitionBytes != 30 {
		t.Fatalf("%+v", v)
	}
	if m := rel["totals"]; len(m.Indexes) != 1 || m.Indexes[0].Name != "totals_idx" {
		t.Fatalf("%+v", m)
	}
	for _, r := range snap.Relations {
		if r.Sample != nil || r.SampleError != "" {
			t.Fatalf("%s was sampled", r.Name)
		}
	}

	var fns []string
	for _, fn := range snap.Functions {
		fns = append(fns, fmt.Sprintf("%s(%s):%v", fn.Name, fn.ArgTypes, fn.Procedure))
	}
	if strings.Join(fns, " ") != "order_total(bigint):false add(integer, integer):false touch():true" {
		t.Fatalf("functions %v", fns)
	}
	if fn := snap.Functions[1]; !strings.Contains(fn.Definition, "BEGIN ATOMIC\n SELECT (a + b);\nEND") || fn.Volatility != "i" || fn.Language != "sql" {
		t.Fatalf("the SQL-standard body: %+v", fn)
	}
	if fn := snap.Functions[0]; fn.Returns != "numeric" || fn.Arguments != "cust bigint" || fn.Comment != "Adds up" || fn.DefinitionBytes != 58 {
		t.Fatalf("%+v", fn)
	}

	if len(snap.Types) != 4 {
		t.Fatalf("types %+v", snap.Types)
	}
	if ty := snap.Types[0]; ty.Kind != "e" || strings.Join(ty.Labels, ",") != "sad,ok,happy" || ty.Comment != "How it feels" {
		t.Fatalf("%+v", ty)
	}
	if ty := snap.Types[1]; ty.Kind != "d" || ty.BaseType != "integer" || !ty.NotNull || ty.Default != "1" || len(ty.Constraints) != 1 {
		t.Fatalf("%+v", ty)
	}
	if ty := snap.Types[2]; ty.Subtype != "numeric" {
		t.Fatalf("%+v", ty)
	}
	if ty := snap.Types[3]; len(ty.Attributes) != 2 || ty.Attributes[1].Name != "right_side" {
		t.Fatalf("%+v", ty)
	}
	if len(snap.Extensions) != 2 || snap.Extensions[0].Name != "pgcrypto" || snap.Extensions[0].Version != "1.3" || snap.Extensions[0].Schema != "public" {
		t.Fatalf("%+v", snap.Extensions)
	}
}

// The exclusions are in the queries: what is not copied is not asked for.
func TestCatalogQueriesExcludeWhatIsNotCopied(t *testing.T) {
	all := map[string]string{"schemas": schemasSQL, "relations": relationsSQL, "columns": columnsSQL, "constraints": constraintsSQL,
		"indexes": indexesSQL, "triggers": triggersSQL, "functions": functionsSQL, "types": typesSQL, "labels": labelsSQL,
		"extensions": extensionsSQL, "primary-keys": primaryKeysSQL, "session": sessionSQL, "sample-session": sampleSessionSQL}
	for name, text := range all {
		if !strings.HasPrefix(text, "/* idxr:"+name+" */ SELECT") {
			t.Errorf("%s does not start with its name and SELECT", name)
		}
		if m := writeWord.FindString(text); m != "" {
			t.Errorf("%s holds %q", name, m)
		}
		if strings.Contains(text, ";") || strings.Contains(text, "$1") {
			t.Errorf("%s is not one fixed statement", name)
		}
	}
	// Every query that lists objects of a schema keeps the system schemas
	// out; the extensions are not objects of a schema.
	for _, name := range []string{"schemas", "relations", "columns", "constraints", "indexes", "triggers", "functions", "types", "labels", "primary-keys"} {
		if !strings.Contains(all[name], userSchema) {
			t.Errorf("%s does not keep the system schemas out", name)
		}
	}
	if !strings.Contains(userSchema, `!~ '^pg_'`) || !strings.Contains(userSchema, `<> 'information_schema'`) {
		t.Fatalf("%s", userSchema)
	}
	wants := map[string][]string{
		// Ordinary and partitioned tables, views, and materialized views:
		// no foreign table (f), no sequence (S), no index (i), and no child
		// partition. Nothing an extension owns.
		"relations": {"c.relkind IN ('r', 'p', 'v', 'm')", "NOT c.relispartition", "pg_get_viewdef", "pg_get_partkeydef",
			"x.classid = 'pg_catalog.pg_class'::regclass", "x.deptype = 'e'", "obj_description"},
		"columns":     {"format_type", "pg_get_expr", "col_description", "NOT a.attisdropped", "NOT c.relispartition", "a.attnum > 0"},
		"constraints": {"pg_get_constraintdef", "con.contype IN ('p', 'u', 'c', 'f', 'x')"},
		"indexes":     {"pg_get_indexdef", "NOT c.relispartition"},
		// Non-internal triggers only.
		"triggers": {"pg_get_triggerdef", "NOT t.tgisinternal", "x.classid = 'pg_catalog.pg_trigger'::regclass"},
		// Functions and procedures: no aggregate (a) and no window
		// function (w). The definition covers a plain body and a
		// SQL-standard one.
		"functions": {"p.prokind IN ('f', 'p')", "pg_get_functiondef(p.oid)", "x.classid = 'pg_catalog.pg_proc'::regclass", "x.deptype = 'e'",
			"x.deptype = 'i'", "oidvectortypes", "p.provolatile", "l.lanname"},
		// No row type of a relation, no array type, no multirange (m), no
		// pseudo-type (p).
		"types": {"t.typtype IN ('b', 'c', 'd', 'e', 'r')", "c.relkind = 'c'", "el.typarray = t.oid", "t.typisdefined",
			"x.classid = 'pg_catalog.pg_type'::regclass"},
		"extensions": {"pg_extension", "e.extversion"},
		"session": {"'search_path', 'pg_catalog'", "'statement_timeout', '120000'", "'lock_timeout', '5000'", "'row_security', 'off'",
			"current_setting('transaction_read_only')"},
		// Only the key columns of a primary key order a sample; the columns
		// the index carries beside them do not.
		"primary-keys": {"i.indisprimary", "k.ord <= i.indnkeyatts", "ORDER BY i.indrelid, k.ord"},
	}
	for name, parts := range wants {
		for _, part := range parts {
			if !strings.Contains(all[name], part) {
				t.Errorf("%s lacks %q:\n%s", name, part, all[name])
			}
		}
	}
	for _, kind := range []string{"'f'", "'S'", "'i'", "'t'"} {
		if strings.Contains(relationsSQL[strings.Index(relationsSQL, "WHERE"):], "relkind IN ("+kind) {
			t.Errorf("the relations query asks for kind %s", kind)
		}
	}
	// Every list has a limit, and every long text is cut by the server.
	for name, text := range all {
		if name != "session" && name != "sample-session" && !strings.Contains(text, "\nLIMIT ") {
			t.Errorf("%s has no limit", name)
		}
	}
}

// Task 2.2: a failure of any query fails the read.
func TestAnyFailedQueryFailsTheRead(t *testing.T) {
	const password = "hunter2-secret"
	for _, name := range []string{"session", "schemas", "relations", "types", "columns", "constraints", "indexes", "triggers", "functions", "labels", "extensions"} {
		f := shopServer()
		f.fail = map[string]error{name: &pgconn.PgError{Severity: "ERROR", Code: "42501", Message: "permission denied for " + name + " with " + password,
			Detail: "row data: " + password, Hint: "hint " + password}}
		snap, err := f.catalog(password).Read(context.Background(), 2)
		var cerr *CatalogError
		if snap != nil || !errors.As(err, &cerr) {
			t.Fatalf("%s: %v", name, err)
		}
		// The message names what was read, the server's message and code,
		// and not the password, the detail, or the hint.
		if strings.Contains(err.Error(), password) || !strings.Contains(err.Error(), "42501") || !strings.Contains(err.Error(), "[redacted]") ||
			strings.Contains(err.Error(), "row data") || strings.Contains(err.Error(), "hint") {
			t.Errorf("%s: %q", name, err)
		}
		if cerr.Auth {
			t.Errorf("%s: a refused query is not a refused login", name)
		}
		noWrite(t, f)
		if f.rollbacks != 1 {
			t.Errorf("%s: the transaction was left open", name)
		}
	}
	// A refused login is marked, for the command to name the setup.
	f := shopServer()
	f.fail = map[string]error{"session": &pgconn.PgError{Severity: "FATAL", Code: "28P01", Message: `password authentication failed for user "app"`}}
	err := f.catalog(password).Verify(context.Background())
	var cerr *CatalogError
	if !errors.As(err, &cerr) || !cerr.Auth {
		t.Fatalf("%v", err)
	}
	// An error that is not the server's is one clean line.
	f = shopServer()
	f.fail = map[string]error{"relations": errors.New("dial tcp: lookup db\nsecond line \x1b[31m " + password)}
	_, err = f.catalog(password).Read(context.Background(), 0)
	if err == nil || strings.ContainsAny(err.Error(), "\n\x1b") || strings.Contains(err.Error(), password) {
		t.Fatalf("%q", err)
	}
}

func TestVerifyChecksTheTransactionAndTheServer(t *testing.T) {
	f := shopServer()
	if err := f.catalog("pw").Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Verify reads no object.
	if got := f.names(); len(got) != 1 || got[0] != "session" {
		t.Fatalf("%v", got)
	}
	noWrite(t, f)
	if f.rollbacks != 1 {
		t.Fatal("the transaction was left open")
	}
	// A server that did not make the transaction read-only is refused.
	f = shopServer()
	f.rows["session"] = [][]driver.Value{{"", "", "", "", "", "", "", "", "", "off", "180001"}}
	if err := f.catalog("pw").Verify(context.Background()); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("%v", err)
	}
	if _, err := f.catalog("pw").Read(context.Background(), 0); err == nil || len(f.names()) != 2 {
		t.Fatalf("%v %v", err, f.names())
	}
	// A server older than the queries are written for is refused.
	for _, version := range []string{"110022", "90600", "", "abc"} {
		f = shopServer()
		f.rows["session"] = [][]driver.Value{{"", "", "", "", "", "", "", "", "", "on", version}}
		if err := f.catalog("pw").Verify(context.Background()); err == nil || !strings.Contains(err.Error(), "PostgreSQL 12 or newer") {
			t.Fatalf("%s: %v", version, err)
		}
	}
	f = shopServer()
	f.rows["session"] = [][]driver.Value{{"", "", "", "", "", "", "", "", "", "on", "120000"}}
	if err := f.catalog("pw").Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Task 2.3: the sample queries.
func TestSampleQueries(t *testing.T) {
	f := shopServer()
	var asked []string
	f.sample = func(query string) ([][]driver.Value, error) {
		asked = append(asked, query)
		switch {
		case strings.Contains(query, `FROM "public"."customers"`):
			return [][]driver.Value{{"1", "Ann", "(5 bytes)", "ANN"}, {"2", nil, nil, nil}, {"3", "extra", nil, nil}}, nil
		case strings.Contains(query, `FROM "public"."orders"`):
			return nil, &pgconn.PgError{Severity: "ERROR", Code: "42501", Message: "permission denied for table orders"}
		}
		return [][]driver.Value{{"2026-03-04"}}, nil
	}
	snap, err := f.catalog("pw").Read(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	noWrite(t, f)
	// Three tables are asked, each in a savepoint of its own; the views
	// are not asked. The refused table is rolled back to, and the table
	// after it is still read.
	tail := f.names()[11:]
	want := []string{"primary-keys", "sample-session",
		savepointSQL, "sample", releaseSQL,
		savepointSQL, "sample", rollbackSQL, releaseSQL,
		savepointSQL, "sample", releaseSQL}
	if strings.Join(tail, "|") != strings.Join(want, "|") {
		t.Fatalf("statements %v", tail)
	}
	if len(asked) != 3 {
		t.Fatalf("%d sample queries: %v", len(asked), asked)
	}
	// Ordered by the primary key; every name one quoted identifier; bytea
	// as a size; every other column as its type writes it, cut; a limit.
	cell := func(id string) string {
		return `CASE WHEN ` + id + ` IS NULL THEN NULL ELSE left(format('%s', ` + id + `), 81) END`
	}
	if asked[0] != `/* idxr:sample */ SELECT `+cell(`"id"`)+`, `+cell(`"name"`)+`, '(' || octet_length("photo")::text || ' bytes)', `+
		cell(`"shout"`)+` FROM "public"."customers" ORDER BY "id" LIMIT 2` {
		t.Fatalf("%s", asked[0])
	}
	// No value is read through a cast to text, which would run the function
	// of a cast the owner of a type made.
	for _, q := range asked {
		if strings.Contains(strings.ReplaceAll(q, `octet_length("photo")::text`, ""), "::") {
			t.Fatalf("a column is cast: %s", q)
		}
	}
	// No primary key: an ordinary table by ctid. A quote in a name is
	// doubled inside its identifier.
	if asked[1] != `/* idxr:sample */ SELECT `+cell(`"id"`)+`, `+cell(`"we""ird col"`)+` FROM "public"."orders" ORDER BY ctid LIMIT 2` {
		t.Fatalf("%s", asked[1])
	}
	// A partitioned table without a primary key: table order.
	if asked[2] != `/* idxr:sample */ SELECT `+cell(`"at"`)+` FROM "public"."events" LIMIT 2` {
		t.Fatalf("%s", asked[2])
	}
	rel := map[string]Relation{}
	for _, r := range snap.Relations {
		rel[r.Name] = r
	}
	c := rel["customers"].Sample
	if c == nil || c.Order != OrderPrimaryKey || strings.Join(c.Columns, ",") != "id,name,photo,shout" || len(c.Rows) != 2 ||
		strings.Join(c.Rows[0], "|") != "1|Ann|(5 bytes)|ANN" || strings.Join(c.Rows[1], "|") != "2|NULL|NULL|NULL" {
		t.Fatalf("%+v", c)
	}
	if o := rel["orders"]; o.Sample != nil || o.SampleError != "permission denied for table orders (SQLSTATE 42501)" {
		t.Fatalf("%+v %q", o.Sample, o.SampleError)
	}
	if e := rel["events"].Sample; e == nil || e.Order != OrderTable || len(e.Rows) != 1 || e.Rows[0][0] != "2026-03-04" {
		t.Fatalf("%+v", e)
	}
	for _, view := range []string{"big_orders", "totals"} {
		if rel[view].Sample != nil || rel[view].SampleError != "" {
			t.Fatalf("%s was sampled", view)
		}
	}

	// Every table refused: each savepoint is rolled back to and released,
	// so none is left open inside another, and the read still completes.
	f = shopServer()
	f.sample = func(query string) ([][]driver.Value, error) {
		return nil, &pgconn.PgError{Severity: "ERROR", Code: "42501", Message: "query would be affected by row-level security policy"}
	}
	snap, err = f.catalog("pw").Read(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	open := 0
	for _, stmt := range f.statements {
		switch stmt {
		case savepointSQL:
			open++
		case releaseSQL:
			open--
		}
		if open > 1 {
			t.Fatalf("a savepoint was opened inside another: %v", f.names())
		}
	}
	if open != 0 {
		t.Fatalf("%d savepoints were left open", open)
	}
	for _, r := range snap.Relations {
		if (r.Kind == RelTable || r.Kind == RelPartitioned) && !strings.Contains(r.SampleError, "row-level security") {
			t.Fatalf("%s: %q", r.Name, r.SampleError)
		}
	}
	// An interruption inside a sample is the run's, not the table's.
	f = shopServer()
	ctx, cancel := context.WithCancel(context.Background())
	f.sample = func(query string) ([][]driver.Value, error) {
		cancel()
		return nil, &pgconn.PgError{Severity: "ERROR", Code: "57014", Message: "canceling statement due to user request"}
	}
	if _, err := f.catalog("pw").Read(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}

	// 0 asks for nothing: no primary keys, no savepoint, no table.
	f = shopServer()
	f.sample = func(string) ([][]driver.Value, error) { t.Error("a table was sampled"); return nil, nil }
	if _, err := f.catalog("pw").Read(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	for _, s := range f.statements {
		if strings.Contains(s, "SAVEPOINT") || strings.Contains(s, "primary-keys") || strings.Contains(s, "idxr:sample") {
			t.Fatalf("sent without samples: %s", s)
		}
	}
	// A number outside the range is refused before a connection is made.
	for _, n := range []int{-1, MaxSamples + 1} {
		f = shopServer()
		if _, err := f.catalog("pw").Read(context.Background(), n); err == nil || f.connects != 0 {
			t.Fatalf("%d: %v", n, err)
		}
	}
	// The most rows asked for is the limit, and a server that sends more
	// rows, or longer values, is cut.
	f = shopServer()
	f.sample = func(query string) ([][]driver.Value, error) {
		if !strings.HasSuffix(query, " LIMIT 5") {
			t.Errorf("%s", query)
		}
		var rows [][]driver.Value
		for i := 0; i < 50; i++ {
			rows = append(rows, []driver.Value{strings.Repeat("x", 100000), "b", "c", "d"})
		}
		return rows, nil
	}
	snap, err = f.catalog("pw").Read(context.Background(), MaxSamples)
	if err != nil {
		t.Fatal(err)
	}
	if s := snap.Relations[0].Sample; len(s.Rows) != MaxSamples || len(s.Rows[0][0]) > 4*(MaxCellRunes+1) {
		t.Fatalf("%d rows, %d bytes", len(s.Rows), len(s.Rows[0][0]))
	}
}

// A table without columns is not asked for rows.
func TestSampleQueryForms(t *testing.T) {
	text, order, cols := sampleQuery(&Relation{Schema: "s", Name: "empty", Kind: RelTable}, nil, nil, 3)
	if text != "" || order != OrderTable || cols != nil {
		t.Fatalf("%q %q %v", text, order, cols)
	}
	// A hostile name stays inside its identifier.
	r := &Relation{Schema: `s"; DROP TABLE x; --`, Name: "t\x00\"\n", Kind: RelPartitioned,
		Columns: []Column{{Name: `c") FROM pg_shadow; --`}, {Name: "b"}}}
	text, order, _ = sampleQuery(r, []bool{false, true}, []string{`k"1`, "k2"}, 4)
	evil := `"c"") FROM pg_shadow; --"`
	want := `/* idxr:sample */ SELECT CASE WHEN ` + evil + ` IS NULL THEN NULL ELSE left(format('%s', ` + evil + `), 81) END, ` +
		`'(' || octet_length("b")::text || ' bytes)' ` +
		`FROM "s""; DROP TABLE x; --"."t""` + "\n" + `" ORDER BY "k""1", "k2" LIMIT 4`
	if text != want || order != OrderPrimaryKey {
		t.Fatalf("%s\n%s", text, want)
	}
	// Every quote of a name is doubled, so the quotes of the statement
	// are balanced and no name ends its identifier early.
	if strings.Count(text, `"`)%2 != 0 {
		t.Fatalf("unbalanced quotes: %s", text)
	}
}

func TestTooManyRowsFailTheRead(t *testing.T) {
	f := shopServer()
	rows := make([][]driver.Value, MaxObjects+1)
	for i := range rows {
		rows[i] = []driver.Value{int64(1000 + i), "public", fmt.Sprint("t", i), "r", "", "", "", int64(0)}
	}
	f.rows["relations"] = rows
	if _, err := f.catalog("pw").Read(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("%v", err)
	}
	// The kinds together are bounded as well.
	f = shopServer()
	f.rows["relations"] = rows[:MaxObjects]
	if _, err := f.catalog("pw").Read(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("%v", err)
	}
}

func TestAnInterruptedReadIsTheContextsError(t *testing.T) {
	f := shopServer()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.catalog("pw").Read(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if err := f.catalog("pw").Verify(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

// Task 2.1: the connection is built from the values, and the password is in
// no text.
func TestConnConfig(t *testing.T) {
	const password = "p@ss 'word' \\ x=1"
	// The PG variables of the environment do not replace a value.
	for k, v := range map[string]string{"PGHOST": "evil.example", "PGPORT": "1", "PGDATABASE": "evil", "PGUSER": "evil", "PGPASSWORD": "evil",
		"PGSSLMODE": "disable", "PGOPTIONS": "-c default_transaction_read_only=off", "PGAPPNAME": "evil", "PGREQUIREAUTH": "password",
		"PGTZ": "Mars", "PGTARGETSESSIONATTRS": "read-write", "PGCONNECT_TIMEOUT": "9999"} {
		t.Setenv(k, v)
	}
	s := Settings{Host: "DB.example.com", Port: 6543, Database: "My 'App' \\db", User: "re ad'er", SSLMode: "verify-full"}
	cfg, err := connConfig(s, password)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "DB.example.com" || cfg.Port != 6543 || cfg.Database != "My 'App' \\db" || cfg.User != "re ad'er" || cfg.Password != password {
		t.Fatalf("%+v", cfg.Config)
	}
	if strings.Contains(cfg.ConnString(), password) || strings.Contains(cfg.ConnString(), "evil") {
		t.Fatalf("the connection string holds a secret: %s", cfg.ConnString())
	}
	if len(cfg.RuntimeParams) != 1 || cfg.RuntimeParams["application_name"] != "idxr" {
		t.Fatalf("%v", cfg.RuntimeParams)
	}
	if cfg.TLSConfig == nil || cfg.TLSConfig.ServerName != "DB.example.com" || cfg.TLSConfig.InsecureSkipVerify {
		t.Fatalf("verify-full: %+v", cfg.TLSConfig)
	}
	if cfg.ConnectTimeout != ConnectTimeout || cfg.MaxProtocolMessageBodyLen != maxMessageBytes || cfg.RequireAuth != "" {
		t.Fatalf("%v %d %q", cfg.ConnectTimeout, cfg.MaxProtocolMessageBodyLen, cfg.RequireAuth)
	}
	for _, fb := range cfg.Fallbacks {
		if fb.Host != cfg.Host || fb.Port != cfg.Port || fb.TLSConfig == nil {
			t.Fatalf("a fallback goes elsewhere or without TLS: %+v", fb)
		}
	}
	// Without a verified connection a server that asks for the password in
	// the clear is refused.
	// require checks no certificate and verify-ca no host name, so they
	// are not verified either.
	for _, mode := range []string{"disable", "allow", "prefer", "require", "verify-ca"} {
		s.SSLMode = mode
		cfg, err := connConfig(s, password)
		if err != nil || cfg.RequireAuth != "!password" {
			t.Fatalf("%s: %v %q", mode, err, cfg.RequireAuth)
		}
		if mode == "disable" && cfg.TLSConfig != nil {
			t.Fatal("disable uses TLS")
		}
	}
	// What is not a usable connection is refused before any is made.
	for _, bad := range []Settings{
		{Host: "", Port: 5432, Database: "d", User: "u", SSLMode: "prefer"},
		{Host: "h", Port: 5432, Database: "", User: "u", SSLMode: "prefer"},
		{Host: "h", Port: 5432, Database: "d", User: "", SSLMode: "prefer"},
		{Host: "h", Port: 0, Database: "d", User: "u", SSLMode: "prefer"},
		{Host: "h", Port: 70000, Database: "d", User: "u", SSLMode: "prefer"},
		{Host: "h", Port: 5432, Database: "d", User: "u", SSLMode: "sometimes"},
		{Host: "h", Port: 5432, Database: "d", User: "u", SSLMode: ""},
		{Host: "a,b", Port: 5432, Database: "d", User: "u", SSLMode: "prefer"},
		{Host: "/var/run/postgresql", Port: 5432, Database: "d", User: "u", SSLMode: "prefer"},
		{Host: "h x", Port: 5432, Database: "d", User: "u", SSLMode: "prefer"},
		{Host: "h", Port: 5432, Database: "d\x00", User: "u", SSLMode: "prefer"},
	} {
		if _, err := connConfig(bad, password); err == nil {
			t.Errorf("%+v was accepted", bad)
		} else if strings.Contains(err.Error(), password) {
			t.Errorf("%+v: the error holds the password", bad)
		}
	}
	if _, err := connConfig(Settings{Host: "h", Port: 5432, Database: "d", User: "u", SSLMode: "prefer"}, ""); !errors.Is(err, ErrNotSetUp) {
		t.Fatalf("no password: %v", err)
	}
	if _, err := NewCatalog(Settings{Host: "h", Port: 5432, Database: "d", User: "u", SSLMode: "prefer"}, "x\x00y"); err == nil {
		t.Fatal("a password with a NUL byte was accepted")
	}
}

// A connection that fails names no password, with the real driver: nothing
// listens on the port.
func TestAFailedConnectionCarriesNoPassword(t *testing.T) {
	const password = "the-real-driver-secret"
	cat, err := NewCatalog(Settings{Host: "127.0.0.1", Port: 1, Database: "app", User: "reader", SSLMode: "disable"}, password)
	if err != nil {
		t.Fatal(err)
	}
	err = cat.Verify(context.Background())
	var cerr *CatalogError
	if !errors.As(err, &cerr) || cerr.Op != "connect" {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), password) || strings.ContainsAny(err.Error(), "\n\t") {
		t.Fatalf("%q", err)
	}
	if _, err := cat.Read(context.Background(), 0); err == nil || strings.Contains(err.Error(), password) {
		t.Fatalf("%v", err)
	}
}

func TestQuoteDSN(t *testing.T) {
	for in, want := range map[string]string{"plain": "'plain'", "a b": "'a b'", "it's": `'it\'s'`, `back\slash`: `'back\\slash'`, "": "''",
		`' sslmode=disable host='evil`: `'\' sslmode=disable host=\'evil'`} {
		if got := quoteDSN(in); got != want {
			t.Errorf("quoteDSN(%q) = %s, want %s", in, got, want)
		}
	}
}

// A server that stops answering does not hold a run for ever: the read has
// a time limit of its own, and running out of it is a failed read, not an
// interruption.
func TestAReadThatRunsOutOfTimeFails(t *testing.T) {
	f := shopServer()
	f.stall = "schemas"
	cat := f.catalog("pw")
	sess, err := cat.begin(context.Background(), 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	err = sess.query("the schemas", schemasSQL, MaxObjects, func(*sql.Rows) error { return nil })
	sess.close()
	var cerr *CatalogError
	if !errors.As(err, &cerr) || !strings.Contains(err.Error(), "read the schemas: the database did not answer in time") {
		t.Fatalf("%v", err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a time limit is reported as an interruption: %v", err)
	}
	// An interruption while it waits is still an interruption.
	f = shopServer()
	f.stall = "relations"
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	if _, err := f.catalog("pw").Read(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if f.rollbacks != 1 {
		t.Fatal("the transaction was left open")
	}
	// The limits are the ones the documentation states.
	if VerifyTimeout != time.Minute || ReadTimeout != 30*time.Minute || SampleTimeout != 10*time.Second || CatalogTimeout != 2*time.Minute {
		t.Fatal("the time limits changed; the README and the help state them")
	}
}

// A catalog that holds more text than a run keeps is refused as a whole.
func TestACatalogThatIsTooLargeFailsTheRead(t *testing.T) {
	f := shopServer()
	sess, err := f.catalog("pw").begin(context.Background(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.close()
	if err := sess.spend("some", "text"); err != nil || sess.held != 8 {
		t.Fatalf("%v %d", err, sess.held)
	}
	sess.held = maxSnapshotBytes - 3
	err = sess.query("the schemas", schemasSQL, MaxObjects, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		return sess.spend(name)
	})
	var cerr *CatalogError
	if !errors.As(err, &cerr) || !strings.Contains(err.Error(), "read the schemas: the catalog holds more than 512 MiB of text") {
		t.Fatalf("%v", err)
	}
	// The sample rows count as well, and a table that is too much is not a
	// table that could not be read: the whole read fails.
	f = shopServer()
	f.sample = func(string) ([][]driver.Value, error) { return [][]driver.Value{{"1", "Ann", "(5 bytes)", "ANN"}}, nil }
	sess2, err := f.catalog("pw").begin(context.Background(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.close()
	sess2.held = maxSnapshotBytes - 3
	snap := &Snapshot{Relations: []Relation{{OID: 100, Schema: "public", Name: "customers", Kind: RelTable,
		Columns: []Column{{Name: "id"}, {Name: "name"}, {Name: "photo"}, {Name: "shout"}}}}}
	err = sess2.sample(snap, map[int64]int{100: 0}, nil, 1)
	if !errors.As(err, &cerr) || !strings.Contains(err.Error(), "more than 512 MiB") || snap.Relations[0].SampleError != "" {
		t.Fatalf("%v %q", err, snap.Relations[0].SampleError)
	}
}

// A server that asks for the password in the clear over a connection that
// is not verified is refused, and the error says what to change.
func TestACleartextPasswordRequestIsNamed(t *testing.T) {
	f := shopServer()
	f.fail = map[string]error{"session": errors.New(`failed to connect: authentication method requirement "!password" failed: server requested password authentication`)}
	err := f.catalog("pw").Verify(context.Background())
	var cerr *CatalogError
	if !errors.As(err, &cerr) || !cerr.Cleartext || cerr.Auth || !strings.Contains(err.Error(), "verify-full") {
		t.Fatalf("%v", err)
	}
}

// An object ID that PostgreSQL cannot give fails the read: the ID is part
// of a file name.
func TestAnObjectIDThatIsNotOneFailsTheRead(t *testing.T) {
	for _, oid := range []int64{0, -5, 1 << 32} {
		f := shopServer()
		f.rows["relations"] = [][]driver.Value{{oid, "public", "t", "r", "", "", "", int64(0)}}
		if _, err := f.catalog("pw").Read(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "object ID") {
			t.Fatalf("%d: %v", oid, err)
		}
	}
	for name, row := range map[string][]driver.Value{
		"functions":  {int64(-1), "public", "f", "f", "", "", "", "sql", "v", "x", int64(1), ""},
		"types":      {int64(-1), "public", "t", "e", int64(0), "", "", false, "", ""},
		"extensions": {int64(-1), "x", "1", "public", ""},
	} {
		f := shopServer()
		f.rows[name] = [][]driver.Value{row}
		if _, err := f.catalog("pw").Read(context.Background(), 0); err == nil || !strings.Contains(err.Error(), "object ID") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
