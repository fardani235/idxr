package pgsource

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// The live test reads a real PostgreSQL server. It runs only when
// IDXR_LIVE_POSTGRES is 1, and takes the server from the variables the
// tool itself reads: IDXR_DB_HOST, IDXR_DB_PORT, IDXR_DB_DATABASE,
// IDXR_DB_USER, IDXR_DB_SSLMODE, and IDXR_DB_PASSWORD. The user must be
// allowed to create a schema, a role, and an extension: the test makes a
// schema of its own, reads it as a role that can only read, and drops both.
// The catalog client itself never writes; the fixture is made on a
// connection of the test's own.

func liveSettings(t *testing.T) (Settings, string) {
	t.Helper()
	if os.Getenv("IDXR_LIVE_POSTGRES") != "1" {
		t.Skip("set IDXR_LIVE_POSTGRES=1 and the IDXR_DB_ variables to read a real server")
	}
	port := 5432
	if p := os.Getenv("IDXR_DB_PORT"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("IDXR_DB_PORT: %v", err)
		}
		port = n
	}
	s := Settings{Host: os.Getenv("IDXR_DB_HOST"), Port: port, Database: os.Getenv("IDXR_DB_DATABASE"),
		User: os.Getenv("IDXR_DB_USER"), SSLMode: os.Getenv("IDXR_DB_SSLMODE")}
	if s.SSLMode == "" {
		s.SSLMode = "prefer"
	}
	password := os.Getenv("IDXR_DB_PASSWORD")
	if s.Host == "" || s.Database == "" || s.User == "" || password == "" {
		t.Fatal("IDXR_DB_HOST, IDXR_DB_DATABASE, IDXR_DB_USER, and IDXR_DB_PASSWORD are needed")
	}
	return s, password
}

// liveAdmin is the test's own connection, which makes and drops the
// fixture.
func liveAdmin(t *testing.T, s Settings, password string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig("host=" + quoteDSN(s.Host) + " port=" + strconv.Itoa(s.Port) + " dbname=" + quoteDSN(s.Database) +
		" user=" + quoteDSN(s.User) + " sslmode=" + s.SSLMode)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Password = password
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

func liveExec(t *testing.T, conn *pgx.Conn, statements ...string) {
	t.Helper()
	for _, stmt := range statements {
		if _, err := conn.Exec(context.Background(), stmt); err != nil {
			t.Fatalf("%v\n%s", err, stmt)
		}
	}
}

func TestLiveCatalog(t *testing.T) {
	s, password := liveSettings(t)
	admin := liveAdmin(t, s, password)
	var rnd [4]byte
	rand.Read(rnd[:])
	tag := hex.EncodeToString(rnd[:])
	schema, odd, reader := "idxr_live_"+tag, "Odd Live\n"+tag, "idxr_reader_"+tag
	readerPassword := "reader-" + tag + "-secret"
	q := func(name string) string { return pgx.Identifier{name}.Sanitize() }
	t.Cleanup(func() {
		ctx := context.Background()
		admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+q(schema)+" CASCADE")
		admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+q(odd)+" CASCADE")
		admin.Exec(ctx, "DROP EXTENSION IF EXISTS citext")
		admin.Exec(ctx, "DROP OWNED BY "+q(reader))
		admin.Exec(ctx, "DROP ROLE IF EXISTS "+q(reader))
	})
	sch := q(schema)
	// A SQL-standard body needs PostgreSQL 14; an older server gets the
	// same functions with a body kept as text.
	var version int
	if err := admin.QueryRow(context.Background(), "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("the server reports version %d", version)
	standard := version >= 140000
	short := "CREATE FUNCTION " + sch + ".order_total(cust integer) RETURNS numeric LANGUAGE sql IMMUTABLE AS $$ SELECT cust::numeric * 2 $$"
	if standard {
		short = "CREATE FUNCTION " + sch + ".order_total(cust integer) RETURNS numeric LANGUAGE sql IMMUTABLE RETURN cust::numeric * 2"
	}
	liveExec(t, admin,
		"CREATE SCHEMA "+sch,
		"CREATE SCHEMA "+q(odd),
		"CREATE ROLE "+q(reader)+" LOGIN PASSWORD '"+readerPassword+"'",
		"GRANT USAGE ON SCHEMA "+sch+", "+q(odd)+" TO "+q(reader),
		"CREATE EXTENSION IF NOT EXISTS citext SCHEMA "+sch,
		"CREATE TYPE "+sch+".mood AS ENUM ('sad', 'ok', 'happy')",
		"CREATE DOMAIN "+sch+".positive AS integer DEFAULT 1 NOT NULL CONSTRAINT positive_check CHECK (VALUE > 0)",
		"CREATE TYPE "+sch+".span AS RANGE (subtype = numeric)",
		"CREATE TYPE "+sch+".pair AS (left_side integer, right_side text)",
		"COMMENT ON TYPE "+sch+".mood IS 'How a customer feels'",
		"CREATE TABLE "+sch+".customers (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text NOT NULL, "+
			"email "+sch+".citext UNIQUE, mood "+sch+".mood DEFAULT 'ok', photo bytea, "+
			"shout text GENERATED ALWAYS AS (upper(name)) STORED, CONSTRAINT name_len CHECK (length(name) > 0))",
		"COMMENT ON TABLE "+sch+".customers IS 'People who buy.\nSecond line | [link](http://x)'",
		"COMMENT ON COLUMN "+sch+".customers.name IS 'The full name'",
		"CREATE INDEX customers_name_idx ON "+sch+".customers (lower(name))",
		"CREATE TABLE "+sch+".orders (id serial PRIMARY KEY, customer_id bigint NOT NULL REFERENCES "+sch+".customers (id), "+
			"total numeric(10,2) DEFAULT 0, placed timestamptz DEFAULT now())",
		"CREATE TABLE "+sch+".events (id bigint, at date NOT NULL, note text) PARTITION BY RANGE (at)",
		"CREATE TABLE "+sch+".events_2026 PARTITION OF "+sch+".events FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')",
		"CREATE TABLE "+sch+".heap (a integer, b text)",
		"CREATE TABLE "+sch+".secret (token text)",
		"CREATE TABLE "+sch+".empty_cols ()",
		// A primary key whose index carries a column that cannot be
		// ordered: only the key orders the sample.
		"CREATE TABLE "+sch+".included (id integer, doc json, PRIMARY KEY (id) INCLUDE (doc))",
		"INSERT INTO "+sch+".included VALUES (2, '{\"b\": 2}'), (1, '{\"a\": 1}')",
		// A cast to text and a row security policy that the owner wrote.
		// Reading the table as another role must run neither.
		"CREATE FUNCTION "+sch+".pair_text("+sch+".pair) RETURNS text LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the cast function was run'; END $$",
		"CREATE CAST ("+sch+".pair AS text) WITH FUNCTION "+sch+".pair_text("+sch+".pair)",
		"CREATE TABLE "+sch+".casts (id integer PRIMARY KEY, p "+sch+".pair)",
		"INSERT INTO "+sch+".casts VALUES (1, ROW(7, 'seven'))",
		"CREATE FUNCTION "+sch+".policy_check() RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'the policy function was run'; END $$",
		"CREATE TABLE "+sch+".guarded (id integer PRIMARY KEY, v text)",
		"INSERT INTO "+sch+".guarded VALUES (1, 'row')",
		"ALTER TABLE "+sch+".guarded ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY guard ON "+sch+".guarded USING ("+sch+".policy_check())",
		"CREATE TABLE "+q(odd)+"."+q("Weird \"name\"\n`x`")+" ("+q("col`umn|1")+" text)",
		"CREATE SEQUENCE "+sch+".ticket_seq",
		"CREATE VIEW "+sch+".big_orders AS SELECT o.id, o.total, c.name FROM "+sch+".orders o JOIN "+sch+".customers c ON c.id = o.customer_id WHERE o.total > 100",
		"CREATE MATERIALIZED VIEW "+sch+".order_totals AS SELECT customer_id, sum(total) AS total FROM "+sch+".orders GROUP BY customer_id",
		"CREATE UNIQUE INDEX order_totals_idx ON "+sch+".order_totals (customer_id)",
		"CREATE FUNCTION "+sch+".order_total(cust bigint, note text DEFAULT '') RETURNS numeric LANGUAGE plpgsql STABLE AS "+
			"$fn$ BEGIN RETURN (SELECT coalesce(sum(total), 0) FROM "+schema+".orders WHERE customer_id = cust); END; -- ```` four ticks\n$fn$",
		short,
		"CREATE PROCEDURE "+sch+".touch(cust bigint) LANGUAGE sql AS $$ UPDATE "+schema+".orders SET placed = now() WHERE customer_id = cust $$",
		"CREATE FUNCTION "+sch+".stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.placed := now(); RETURN NEW; END $$",
		"CREATE TRIGGER orders_stamp BEFORE INSERT ON "+sch+".orders FOR EACH ROW EXECUTE FUNCTION "+sch+".stamp()",
		"CREATE AGGREGATE "+sch+".total_of(numeric) (SFUNC = numeric_add, STYPE = numeric)",
		"INSERT INTO "+sch+".customers (name, email, photo) VALUES ('Zed', 'z@example.com', '\\x0102030405'), ('Amy', NULL, NULL), "+
			"('"+strings.Repeat("long ", 40)+"', 'l@example.com', NULL)",
		"INSERT INTO "+sch+".orders (customer_id, total) VALUES (1, 150), (2, 20)",
		"INSERT INTO "+sch+".events VALUES (1, '2026-03-04', 'launch')",
		"INSERT INTO "+sch+".heap VALUES (1, 'one'), (2, 'two'), (3, 'three')",
		"INSERT INTO "+sch+".secret VALUES ('"+readerPassword+"-not-for-reading')",
		"GRANT SELECT ON ALL TABLES IN SCHEMA "+sch+", "+q(odd)+" TO "+q(reader),
		"REVOKE SELECT ON "+sch+".secret FROM "+q(reader),
	)
	if standard {
		liveExec(t, admin, "CREATE FUNCTION "+sch+".standard_body(a integer, b integer) RETURNS integer LANGUAGE sql BEGIN ATOMIC SELECT a + b; END")
	}
	// A foreign table, when the server has the wrapper for one.
	foreign := false
	if _, err := admin.Exec(context.Background(), "CREATE EXTENSION IF NOT EXISTS file_fdw SCHEMA "+sch); err == nil {
		liveExec(t, admin,
			"CREATE SERVER idxr_files_"+tag+" FOREIGN DATA WRAPPER file_fdw",
			"CREATE FOREIGN TABLE "+sch+".outside (line text) SERVER idxr_files_"+tag+" OPTIONS (filename '/dev/null')")
		t.Cleanup(func() { admin.Exec(context.Background(), "DROP SERVER IF EXISTS idxr_files_"+tag+" CASCADE") })
		foreign = true
	}

	rs := s
	rs.User = reader
	cat, err := NewCatalog(rs, readerPassword)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := cat.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := cat.Read(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}

	rel := map[string]*Relation{}
	for i := range snap.Relations {
		r := &snap.Relations[i]
		if r.Schema == schema || r.Schema == odd {
			rel[r.Name] = r
		}
	}
	// The object set: tables, the partitioned parent, the view, and the
	// materialized view; no child partition, sequence, foreign table, or
	// index as a relation.
	for _, want := range []string{"customers", "orders", "events", "heap", "secret", "empty_cols", "included", "casts", "guarded", "big_orders", "order_totals",
		"Weird \"name\"\n`x`"} {
		if rel[want] == nil {
			t.Errorf("the relation %q was not read", want)
		}
	}
	for _, not := range []string{"events_2026", "ticket_seq", "outside", "customers_pkey", "customers_name_idx"} {
		if rel[not] != nil {
			t.Errorf("%q was copied as a relation", not)
		}
	}
	if !foreign {
		t.Log("the server has no file_fdw; the foreign table was not tried")
	}
	if len(rel) != 12 {
		t.Errorf("%d relations", len(rel))
	}
	for _, r := range snap.Relations {
		if systemSchema(r.Schema) {
			t.Errorf("a system relation was read: %s.%s", r.Schema, r.Name)
		}
	}
	c := rel["customers"]
	if c == nil {
		t.FailNow()
	}
	if c.Kind != RelTable || !strings.Contains(c.Comment, "People who buy.") || len(c.Columns) != 6 {
		t.Fatalf("%+v", c)
	}
	col := map[string]Column{}
	for _, x := range c.Columns {
		col[x.Name] = x
	}
	if x := col["id"]; x.Type != "bigint" || !x.NotNull || x.Identity != "always" {
		t.Errorf("id: %+v", x)
	}
	if x := col["name"]; x.Type != "text" || !x.NotNull || x.Comment != "The full name" {
		t.Errorf("name: %+v", x)
	}
	// A type outside pg_catalog is written with its schema, whatever the
	// search path of the role.
	if x := col["mood"]; x.Type != schema+".mood" || !strings.Contains(x.Default, "'ok'") {
		t.Errorf("mood: %+v", x)
	}
	if x := col["shout"]; x.Generated != "s" || !strings.Contains(x.Default, "upper(name)") {
		t.Errorf("shout: %+v", x)
	}
	kinds := map[string]string{}
	for _, con := range c.Constraints {
		kinds[con.Kind] += con.Name + ":" + con.Definition + ";"
	}
	if !strings.Contains(kinds["p"], "PRIMARY KEY (id)") || !strings.Contains(kinds["u"], "UNIQUE (email)") ||
		!strings.Contains(kinds["c"], "name_len:CHECK") {
		t.Errorf("constraints %v", kinds)
	}
	if o := rel["orders"]; !strings.Contains(o.Constraints[0].Definition+o.Constraints[1].Definition, "FOREIGN KEY (customer_id) REFERENCES "+schema+".customers(id)") {
		t.Errorf("orders constraints %+v", o.Constraints)
	}
	var names []string
	for _, ix := range c.Indexes {
		names = append(names, ix.Name)
		if !strings.HasPrefix(ix.Definition, "CREATE ") {
			t.Errorf("index definition %q", ix.Definition)
		}
	}
	if strings.Join(names, ",") != "customers_email_key,customers_name_idx,customers_pkey" {
		t.Errorf("indexes %v", names)
	}
	if o := rel["orders"]; len(o.Triggers) != 1 || o.Triggers[0].Name != "orders_stamp" || !strings.Contains(o.Triggers[0].Definition, "BEFORE INSERT") {
		t.Errorf("triggers %+v", o.Triggers)
	}
	if e := rel["events"]; e.Kind != RelPartitioned || e.PartitionKey != "RANGE (at)" {
		t.Errorf("events: %+v", e)
	}
	if v := rel["big_orders"]; v.Kind != RelView || !strings.Contains(v.Definition, "o.total > 100") || len(v.Columns) != 3 ||
		v.DefinitionBytes != int64(len(v.Definition)) {
		t.Errorf("view: %+v", v)
	}
	if m := rel["order_totals"]; m.Kind != RelMatView || !strings.Contains(m.Definition, "sum(") || len(m.Indexes) != 1 {
		t.Errorf("materialized view: %+v", m)
	}

	// Functions and procedures; the aggregate, the trigger function of the
	// extension, and the extension's own functions are not copied.
	fn := map[string]*Function{}
	for i := range snap.Functions {
		f := &snap.Functions[i]
		if f.Schema == schema {
			fn[f.Name+"("+f.ArgTypes+")"] = f
		}
	}
	wantFunctions := 6
	if standard {
		wantFunctions = 7
	}
	if len(fn) != wantFunctions {
		t.Errorf("functions %v", keysOf(fn))
	}
	if f := fn["order_total(bigint, text)"]; f == nil || f.Procedure || f.Language != "plpgsql" || f.Volatility != "s" || f.Returns != "numeric" ||
		!strings.Contains(f.Arguments, "cust bigint, note text DEFAULT") || !strings.Contains(f.Definition, "CREATE OR REPLACE FUNCTION") ||
		!strings.Contains(f.Definition, "```` four ticks") || f.DefinitionBytes != int64(len(f.Definition)) {
		t.Errorf("order_total(bigint, text): %+v", f)
	}
	if f := fn["order_total(integer)"]; f == nil || f.Volatility != "i" || !strings.Contains(f.Definition, "cust") {
		t.Errorf("order_total(integer): %+v", f)
	}
	// A SQL-standard body is kept as a parse tree, not as text; the
	// definition still holds it.
	if f := fn["standard_body(integer, integer)"]; standard && (f == nil || !strings.Contains(f.Definition, "BEGIN ATOMIC") || !strings.Contains(f.Definition, "a + b")) {
		t.Errorf("standard_body: %+v", f)
	}
	if f := fn["touch(bigint)"]; f == nil || !f.Procedure || !strings.Contains(f.Definition, "CREATE OR REPLACE PROCEDURE") {
		t.Errorf("touch: %+v", f)
	}
	if fn["total_of(numeric)"] != nil {
		t.Error("the aggregate was copied")
	}

	// Types: the enum, the domain, the range, and the composite type; no
	// row type of a table, no array type, no multirange, no extension type.
	ty := map[string]*Type{}
	for i := range snap.Types {
		x := &snap.Types[i]
		if x.Schema == schema {
			ty[x.Name] = x
		}
	}
	if len(ty) != 4 {
		t.Errorf("types %v", keysOf(ty))
	}
	if x := ty["mood"]; x == nil || x.Kind != "e" || strings.Join(x.Labels, ",") != "sad,ok,happy" || x.Comment != "How a customer feels" {
		t.Errorf("mood: %+v", x)
	}
	if x := ty["positive"]; x == nil || x.Kind != "d" || x.BaseType != "integer" || !x.NotNull || x.Default != "1" ||
		len(x.Constraints) != 1 || !strings.Contains(x.Constraints[0].Definition, "VALUE > 0") {
		t.Errorf("positive: %+v", x)
	}
	if x := ty["span"]; x == nil || x.Kind != "r" || x.Subtype != "numeric" {
		t.Errorf("span: %+v", x)
	}
	if x := ty["pair"]; x == nil || x.Kind != "c" || len(x.Attributes) != 2 || x.Attributes[1].Name != "right_side" || x.Attributes[1].Type != "text" {
		t.Errorf("pair: %+v", x)
	}

	// The extension is listed, and nothing it owns is an object of the
	// schema.
	ext := map[string]Extension{}
	for _, e := range snap.Extensions {
		ext[e.Name] = e
	}
	if e, ok := ext["citext"]; !ok || e.Schema != schema || e.Version == "" {
		t.Errorf("extensions %+v", snap.Extensions)
	}
	if ty["citext"] != nil {
		t.Error("the type of the extension was copied")
	}
	for name := range fn {
		if strings.HasPrefix(name, "citext") {
			t.Errorf("a function of the extension was copied: %s", name)
		}
	}

	// Samples: ordered by the primary key, then ctid, then table order;
	// bytea as a size, a long cell cut, NULL shown, and nothing for a view.
	cs := c.Sample
	if cs == nil || cs.Order != OrderPrimaryKey || len(cs.Rows) != 2 || cs.Rows[0][0] != "1" || cs.Rows[1][0] != "2" {
		t.Fatalf("customers sample: %+v %q", cs, c.SampleError)
	}
	at := map[string]int{}
	for i, name := range cs.Columns {
		at[name] = i
	}
	if cs.Rows[0][at["photo"]] != "(5 bytes)" || cs.Rows[1][at["photo"]] != "NULL" || cs.Rows[1][at["email"]] != "NULL" {
		t.Errorf("customers rows %q", cs.Rows)
	}
	if h := rel["heap"].Sample; h == nil || h.Order != OrderCtid || len(h.Rows) != 2 || h.Rows[0][1] != "one" || h.Rows[1][1] != "two" {
		t.Errorf("heap sample: %+v", h)
	}
	if e := rel["events"].Sample; e == nil || e.Order != OrderTable || len(e.Rows) != 1 || e.Rows[0][1] != "2026-03-04" {
		t.Errorf("events sample: %+v", e)
	}
	if e := rel["empty_cols"].Sample; e == nil || len(e.Columns) != 0 || len(e.Rows) != 0 {
		t.Errorf("empty_cols sample: %+v", e)
	}
	// Only the key columns order the sample of a table whose primary key
	// carries a column that has no order.
	if in := rel["included"]; in.Sample == nil || in.Sample.Order != OrderPrimaryKey || len(in.Sample.Rows) != 2 || in.Sample.Rows[0][0] != "1" ||
		!strings.Contains(in.Sample.Rows[0][1], `"a"`) {
		t.Errorf("included: %+v %q", in.Sample, in.SampleError)
	}
	// The value is written by its type, and the owner's cast function was
	// not run.
	if ca := rel["casts"]; ca.Sample == nil || len(ca.Sample.Rows) != 1 || ca.Sample.Rows[0][1] != "(7,seven)" {
		t.Errorf("casts: %+v %q", ca.Sample, ca.SampleError)
	}
	// A table whose policy applies to the role is refused by the server:
	// the policy function was not run, and the next tables were sampled.
	if g := rel["guarded"]; g.Sample != nil || !strings.Contains(g.SampleError, "row-level security") || strings.Contains(g.SampleError, "was run") {
		t.Errorf("guarded: %+v %q", g.Sample, g.SampleError)
	}
	// The table the role cannot read is skipped with its reason, and the
	// tables after it were still sampled.
	sec := rel["secret"]
	if sec.Sample != nil || !strings.Contains(sec.SampleError, "permission denied") || !strings.Contains(sec.SampleError, "42501") {
		t.Errorf("secret: %+v %q", sec.Sample, sec.SampleError)
	}
	if w := rel["Weird \"name\"\n`x`"]; w.Sample == nil || w.SampleError != "" {
		t.Errorf("the table after the refused one was not sampled: %q", w.SampleError)
	}
	if rel["big_orders"].Sample != nil || rel["order_totals"].Sample != nil {
		t.Error("a view was sampled")
	}
	// A long cell comes back one character past the limit, to be cut.
	all, err := cat.Read(ctx, MaxSamples)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all.Relations {
		if r.Schema == schema && r.Name == "customers" {
			if len(r.Sample.Rows) != 3 || len([]rune(r.Sample.Rows[2][at["name"]])) != MaxCellRunes+1 {
				t.Errorf("the long cell: %q", r.Sample.Rows)
			}
		}
	}
	// Without samples nothing is sampled.
	none, err := cat.Read(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range none.Relations {
		if r.Sample != nil || r.SampleError != "" {
			t.Fatalf("%s was sampled without --samples", r.Name)
		}
	}

	// The whole thing through a sync, twice: the second run changes
	// nothing.
	parent := t.TempDir()
	opts := Options{Parent: parent, Name: Folder, Database: s.Database, Connection: "live:1/" + s.Database, Catalog: cat, Samples: 2}
	res, err := Sync(ctx, opts)
	if err != nil || res.Failed != 0 || res.Written != res.Listed || res.Listed < 23 {
		t.Fatalf("%v %+v", err, res)
	}
	found := false
	for _, p := range res.Problems {
		found = found || (strings.Contains(p, "secret") && strings.Contains(p, "could not be sampled"))
		if strings.Contains(p, readerPassword) {
			t.Fatalf("a problem holds the password: %s", p)
		}
	}
	if !found {
		t.Errorf("the skipped table was not reported: %v", res.Problems)
	}
	data, err := os.ReadFile(filepath.Join(parent, Folder, sanitize(schema), "tables", "customers.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# customers\n\nKind: table\nSchema: " + escape(schema) + "\n", "Object: table " + escape(schema) + ".customers\n",
		"## Columns", "## Constraints", "## Indexes", "## Sample rows (2 rows read from", "ordered by the primary key", "(5 bytes)"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("customers.md lacks %q:\n%s", want, data)
		}
	}
	again, err := Sync(ctx, opts)
	if err != nil || again.Written != 0 || again.Removed != 0 || again.Unchanged != again.Listed {
		t.Fatalf("the second run: %v %+v", err, again)
	}

	// A wrong password is refused, and the message holds neither password.
	bad, err := NewCatalog(rs, "wrong-"+readerPassword)
	if err != nil {
		t.Fatal(err)
	}
	err = bad.Verify(ctx)
	var cerr *CatalogError
	if !errors.As(err, &cerr) || !cerr.Auth || strings.Contains(err.Error(), readerPassword) {
		t.Fatalf("%v", err)
	}
	// The transaction is read-only: the server refuses a write even when
	// one is sent. This goes through the catalog's own session.
	sess, err := cat.(*pgCatalog).begin(ctx, VerifyTimeout)
	if err != nil {
		t.Fatal(err)
	}
	_, werr := sess.tx.ExecContext(ctx, "CREATE TABLE "+sch+".never (a int)")
	sess.close()
	if werr == nil || !strings.Contains(werr.Error(), "read-only transaction") {
		t.Fatalf("a write in the session: %v", werr)
	}
	// An interrupted read is the context's error.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := cat.Read(stopped, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

func keysOf[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
