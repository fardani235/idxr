package pgsource

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// The catalog client. Every statement it sends is one of the fixed texts in
// this file, except the sample query, which is built from catalog names and
// holds each as one identifier quoted by pgx.Identifier. It sends SELECT,
// SAVEPOINT, ROLLBACK TO SAVEPOINT, and RELEASE SAVEPOINT inside one
// read-only, repeatable-read transaction, and nothing else: no INSERT,
// UPDATE, DELETE, CREATE, ALTER, or DROP.

// userSchema is the condition that keeps the system schemas out: the ones
// whose name starts with pg_, which holds pg_catalog, pg_toast, and the
// temporary schemas, and information_schema.
const userSchema = `n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'`

// notExtensionOwned is the condition that keeps an object an extension owns
// out; %s is the catalog the object is in and the column of its ID.
func notExtensionOwned(catalog, id string) string {
	return `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend x WHERE x.classid = 'pg_catalog.` + catalog +
		`'::regclass AND x.objid = ` + id + ` AND x.deptype = 'e')`
}

// notGenerated is the condition that keeps out a function PostgreSQL made
// by itself as a part of another object, such as the constructors of a
// range type: it depends internally on that object.
const notGenerated = `NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend x WHERE x.classid = 'pg_catalog.pg_proc'::regclass
		AND x.objid = p.oid AND x.deptype = 'i')`

// sessionSQL makes the read independent of the role's settings. The search
// path holds pg_catalog only, so every other name in a definition is
// written with its schema, and no function of another schema can stand in
// for one of the catalog's; the dates and intervals of a sample have one
// form. Row security is off: a table whose policy would apply to the role
// is refused by the server, instead of the policy's functions being run as
// the role. Every setting is local to the transaction, and none is a write.
var sessionSQL = `/* idxr:session */ SELECT
	pg_catalog.set_config('search_path', 'pg_catalog', true),
	pg_catalog.set_config('statement_timeout', '` + strconv.FormatInt(CatalogTimeout.Milliseconds(), 10) + `', true),
	pg_catalog.set_config('lock_timeout', '` + strconv.FormatInt(LockTimeout.Milliseconds(), 10) + `', true),
	pg_catalog.set_config('DateStyle', 'ISO, YMD', true),
	pg_catalog.set_config('IntervalStyle', 'postgres', true),
	pg_catalog.set_config('TimeZone', 'UTC', true),
	pg_catalog.set_config('extra_float_digits', '1', true),
	pg_catalog.set_config('bytea_output', 'hex', true),
	pg_catalog.set_config('row_security', 'off', true),
	pg_catalog.current_setting('transaction_read_only'),
	pg_catalog.current_setting('server_version_num')`

// sampleSessionSQL shortens the time one statement may take before the
// tables are sampled.
var sampleSessionSQL = `/* idxr:sample-session */ SELECT
	pg_catalog.set_config('statement_timeout', '` + strconv.FormatInt(SampleTimeout.Milliseconds(), 10) + `', true)`

// The catalog queries. Each starts with a comment that names it. A text
// value is cut by the server to a length this build writes, and a list ends
// one row after its limit, so a list that is too long is known and refused.
var (
	schemasSQL = `/* idxr:schemas */ SELECT n.nspname::text
FROM pg_catalog.pg_namespace n
WHERE ` + userSchema + `
ORDER BY 1
LIMIT ` + strconv.Itoa(MaxObjects+1)

	relationsSQL = `/* idxr:relations */ SELECT c.oid::bigint, n.nspname::text, c.relname::text, c.relkind::text,
	coalesce(left(obj_description(c.oid, 'pg_class'), 8000), ''),
	CASE WHEN c.relkind = 'p' THEN coalesce(left(pg_get_partkeydef(c.oid), 16384), '') ELSE '' END,
	coalesce(left(d.def, ` + strconv.Itoa(MaxBodyBytes) + `), ''),
	coalesce(octet_length(d.def), 0)::bigint
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN LATERAL (SELECT CASE WHEN c.relkind IN ('v', 'm') THEN pg_get_viewdef(c.oid, true) END AS def) d ON true
WHERE c.relkind IN ('r', 'p', 'v', 'm')
	AND NOT c.relispartition
	AND ` + userSchema + `
	AND ` + notExtensionOwned("pg_class", "c.oid") + `
ORDER BY c.oid
LIMIT ` + strconv.Itoa(MaxObjects+1)

	columnsSQL = `/* idxr:columns */ SELECT a.attrelid::bigint, a.attname::text,
	coalesce(left(format_type(a.atttypid, a.atttypmod), 2000), ''),
	a.attnotnull,
	coalesce(left(pg_get_expr(ad.adbin, ad.adrelid), 4000), ''),
	a.attgenerated::text, a.attidentity::text,
	coalesce(left(col_description(a.attrelid, a.attnum), 8000), ''),
	a.atttypid = 'pg_catalog.bytea'::regtype
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
WHERE a.attnum > 0 AND NOT a.attisdropped
	AND c.relkind IN ('r', 'p', 'v', 'm', 'c')
	AND NOT c.relispartition
	AND ` + userSchema + `
ORDER BY a.attrelid, a.attnum
LIMIT ` + strconv.Itoa(maxDetailRows+1)

	constraintsSQL = `/* idxr:constraints */ SELECT con.conrelid::bigint, con.contypid::bigint, con.conname::text, con.contype::text,
	coalesce(left(pg_get_constraintdef(con.oid, true), 16384), '')
FROM pg_catalog.pg_constraint con
JOIN pg_catalog.pg_namespace n ON n.oid = con.connamespace
LEFT JOIN pg_catalog.pg_class c ON c.oid = con.conrelid
WHERE con.contype IN ('p', 'u', 'c', 'f', 'x')
	AND (con.conrelid = 0 OR NOT c.relispartition)
	AND ` + userSchema + `
ORDER BY con.conrelid, con.contypid, con.conname
LIMIT ` + strconv.Itoa(maxDetailRows+1)

	indexesSQL = `/* idxr:indexes */ SELECT i.indrelid::bigint, ic.relname::text,
	coalesce(left(pg_get_indexdef(i.indexrelid), 16384), '')
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class ic ON ic.oid = i.indexrelid
JOIN pg_catalog.pg_class c ON c.oid = i.indrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'm')
	AND NOT c.relispartition
	AND ` + userSchema + `
ORDER BY i.indrelid, ic.relname
LIMIT ` + strconv.Itoa(maxDetailRows+1)

	// primaryKeysSQL is read only when rows are sampled: the columns of
	// each primary key, in the order of the key. The columns an index only
	// carries (INCLUDE) are not part of the key and are left out: a type
	// that cannot be ordered may be among them.
	primaryKeysSQL = `/* idxr:primary-keys */ SELECT i.indrelid::bigint, a.attname::text
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
CROSS JOIN LATERAL unnest(i.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord)
JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
WHERE i.indisprimary AND i.indisvalid
	AND k.ord <= i.indnkeyatts
	AND c.relkind IN ('r', 'p')
	AND NOT c.relispartition
	AND ` + userSchema + `
ORDER BY i.indrelid, k.ord
LIMIT ` + strconv.Itoa(maxDetailRows+1)

	triggersSQL = `/* idxr:triggers */ SELECT t.tgrelid::bigint, t.tgname::text,
	coalesce(left(pg_get_triggerdef(t.oid, true), 16384), '')
FROM pg_catalog.pg_trigger t
JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE NOT t.tgisinternal
	AND c.relkind IN ('r', 'p', 'v', 'm')
	AND NOT c.relispartition
	AND ` + userSchema + `
	AND ` + notExtensionOwned("pg_trigger", "t.oid") + `
ORDER BY t.tgrelid, t.tgname
LIMIT ` + strconv.Itoa(maxDetailRows+1)

	// pg_get_functiondef gives the whole CREATE statement, which holds a
	// body kept as text in prosrc and a SQL-standard body kept as a parse
	// tree in prosqlbody alike. It refuses an aggregate, so it is asked
	// only for the two kinds that are copied.
	functionsSQL = `/* idxr:functions */ SELECT p.oid::bigint, n.nspname::text, p.proname::text, p.prokind::text,
	coalesce(left(oidvectortypes(p.proargtypes), 2000), ''),
	coalesce(left(pg_get_function_arguments(p.oid), 4000), ''),
	coalesce(left(pg_get_function_result(p.oid), 2000), ''),
	l.lanname::text, p.provolatile::text,
	coalesce(left(d.def, ` + strconv.Itoa(MaxBodyBytes) + `), ''),
	coalesce(octet_length(d.def), 0)::bigint,
	coalesce(left(obj_description(p.oid, 'pg_proc'), 8000), '')
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
JOIN pg_catalog.pg_language l ON l.oid = p.prolang
LEFT JOIN LATERAL (SELECT CASE WHEN p.prokind IN ('f', 'p') THEN pg_get_functiondef(p.oid) END AS def) d ON true
WHERE p.prokind IN ('f', 'p')
	AND ` + userSchema + `
	AND ` + notExtensionOwned("pg_proc", "p.oid") + `
	AND ` + notGenerated + `
ORDER BY p.oid
LIMIT ` + strconv.Itoa(MaxObjects+1)

	// A type that PostgreSQL made by itself is not copied: the row type of
	// a relation, the array type of another type, and a multirange.
	typesSQL = `/* idxr:types */ SELECT t.oid::bigint, n.nspname::text, t.typname::text, t.typtype::text, t.typrelid::bigint,
	coalesce(left(obj_description(t.oid, 'pg_type'), 8000), ''),
	CASE WHEN t.typtype = 'd' THEN coalesce(left(format_type(t.typbasetype, t.typtypmod), 2000), '') ELSE '' END,
	t.typnotnull,
	coalesce(left(t.typdefault, 4000), ''),
	coalesce((SELECT left(format_type(r.rngsubtype, NULL), 2000) FROM pg_catalog.pg_range r WHERE r.rngtypid = t.oid), '')
FROM pg_catalog.pg_type t
JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
WHERE t.typtype IN ('b', 'c', 'd', 'e', 'r')
	AND t.typisdefined
	AND (t.typrelid = 0 OR EXISTS (SELECT 1 FROM pg_catalog.pg_class c WHERE c.oid = t.typrelid AND c.relkind = 'c'))
	AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_type el WHERE el.typarray = t.oid)
	AND ` + userSchema + `
	AND ` + notExtensionOwned("pg_type", "t.oid") + `
ORDER BY t.oid
LIMIT ` + strconv.Itoa(MaxObjects+1)

	labelsSQL = `/* idxr:labels */ SELECT e.enumtypid::bigint, left(e.enumlabel::text, 1000)
FROM pg_catalog.pg_enum e
JOIN pg_catalog.pg_type t ON t.oid = e.enumtypid
JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
WHERE ` + userSchema + `
ORDER BY e.enumtypid, e.enumsortorder
LIMIT ` + strconv.Itoa(maxDetailRows+1)

	extensionsSQL = `/* idxr:extensions */ SELECT e.oid::bigint, e.extname::text, left(e.extversion, 1000), n.nspname::text,
	coalesce(left(obj_description(e.oid, 'pg_extension'), 8000), '')
FROM pg_catalog.pg_extension e
JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace
ORDER BY e.extname
LIMIT ` + strconv.Itoa(MaxObjects+1)
)

// The statements around one table's sample query. PostgreSQL aborts a
// transaction at the first statement that fails; the savepoint lets the
// next table be read after one was refused.
const (
	savepointSQL = `SAVEPOINT idxr_sample`
	rollbackSQL  = `ROLLBACK TO SAVEPOINT idxr_sample`
	releaseSQL   = `RELEASE SAVEPOINT idxr_sample`
)

// maxValueBytes is the longest text value of a catalog row that is kept;
// the queries ask for less. A server that sends more is cut here.
const maxValueBytes = 4 * MaxBodyBytes

// pgCatalog reads a database through database/sql.
type pgCatalog struct {
	// open gives a handle that makes its own connection; Close ends it.
	open func() (*sql.DB, error)
	// scrub removes the password from an error text.
	scrub func(string) string
}

// NewCatalog is the catalog of the database the settings name, reached
// with the password. The connection is built from the values, never from a
// URL that holds the password, and nothing is connected to here.
func NewCatalog(s Settings, password string) (Catalog, error) {
	cfg, err := connConfig(s, password)
	if err != nil {
		return nil, err
	}
	return &pgCatalog{
		open:  func() (*sql.DB, error) { return stdlib.OpenDB(*cfg), nil },
		scrub: func(text string) string { return redact(text, password) },
	}, nil
}

// connConfig is the connection the settings and the password make.
func connConfig(s Settings, password string) (*pgx.ConnConfig, error) {
	if s.Host == "" || s.Database == "" || s.User == "" || password == "" {
		return nil, ErrNotSetUp
	}
	if s.Port < 1 || s.Port > 65535 {
		return nil, fmt.Errorf("the port %d is not from 1 to 65535", s.Port)
	}
	// Only verify-full knows which server answers: require checks no
	// certificate, and verify-ca no host name.
	verified := false
	switch s.SSLMode {
	case "disable", "allow", "prefer", "require", "verify-ca":
	case "verify-full":
		verified = true
	default:
		return nil, fmt.Errorf("the sslmode %q is not one of disable, allow, prefer, require, verify-ca, verify-full", oneLine(s.SSLMode, 40))
	}
	for _, v := range []string{s.Host, s.Database, s.User, password} {
		if strings.IndexByte(v, 0) >= 0 {
			return nil, errors.New("a connection value holds a NUL byte")
		}
	}
	if strings.ContainsAny(s.Host, ",/\\@ \t\r\n") {
		// One host, by name or address: a list of hosts, a socket
		// directory, and a URL are not accepted.
		return nil, errors.New("the host is not one host name or address")
	}
	// The password is not in this text. It is set on the parsed
	// configuration, so no error that quotes the text can hold it. Every
	// value that names the server is given here, so none is taken from the
	// PG variables of the environment.
	dsn := "host=" + quoteDSN(s.Host) + " port=" + strconv.Itoa(s.Port) + " dbname=" + quoteDSN(s.Database) +
		" user=" + quoteDSN(s.User) + " sslmode=" + s.SSLMode + " target_session_attrs=any" +
		" connect_timeout=" + strconv.Itoa(int(ConnectTimeout.Seconds()))
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, &CatalogError{Op: "the connection settings cannot be used", Err: errors.New(oneLine(redact(err.Error(), password), maxErrorRunes))}
	}
	cfg.Password = password
	// The run-time parameters of the environment (PGOPTIONS, PGTZ,
	// PGAPPNAME) are not sent: the session is set up by sessionSQL.
	cfg.RuntimeParams = map[string]string{"application_name": "idxr"}
	cfg.ConnectTimeout = ConnectTimeout
	cfg.MaxProtocolMessageBodyLen = maxMessageBytes
	// One unnamed statement per query, which needs no prepared statement on
	// the server and works through a connection pooler.
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	cfg.OnNotice = nil
	cfg.OnNotification = nil
	// How the password may be asked for, and whether a SCRAM exchange is
	// bound to the TLS channel, are decided here and not by PGREQUIREAUTH
	// and PGCHANNELBINDING.
	cfg.RequireAuth = ""
	cfg.ChannelBinding = "prefer"
	if !verified {
		// Without a verified connection the server is not known to be the
		// one configured, and it chooses how the password is asked for. A
		// server that asks for it in the clear is refused, so the password
		// itself is never sent to whoever answers. A challenge the password
		// is hashed for (md5, SCRAM) is still answered, as every PostgreSQL
		// client answers it.
		cfg.RequireAuth = "!password"
	}
	return cfg, nil
}

// quoteDSN writes a value of a keyword/value connection string: in single
// quotes, with a backslash before a quote and a backslash.
func quoteDSN(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// fail turns an error of the driver or the server into one that is safe to
// show. parent is the context of the run: when it is done the run was
// interrupted, and that stays what it is. limited is the same context with
// the time limit of the read: when only it is done, the read ran out of
// time, and the error says so. Anything else becomes a *CatalogError whose
// text is one clean line without the password.
func (c *pgCatalog) fail(parent, limited context.Context, op string, err error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	if limited.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return &CatalogError{Op: op, Err: errors.New("the database did not answer in time")}
	}
	if strings.Contains(err.Error(), "server requested password authentication") {
		return &CatalogError{Op: op, Cleartext: true,
			Err: errors.New("the server asked for the password in the clear, which is sent only to a server that sslmode verify-full has checked")}
	}
	return &CatalogError{Op: op, Err: errors.New(c.text(err)), Auth: authFailure(err)}
}

// text is an error as one clean, bounded line without the password. A
// server error is its message and its code, without the detail and the
// hint, which can quote data.
func (c *pgCatalog) text(err error) string {
	text := err.Error()
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		text = pg.Message + " (SQLSTATE " + pg.Code + ")"
	}
	if c.scrub != nil {
		text = c.scrub(text)
	}
	return oneLine(text, maxErrorRunes)
}

// authFailure reports a server error of class 28: the user or the password
// was refused.
func authFailure(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && strings.HasPrefix(pg.Code, "28")
}

// session is one connection inside its read-only transaction.
type session struct {
	c *pgCatalog
	// parent is the context of the run, and ctx the same with the time
	// limit of the read: a server that stops answering does not hold a run
	// that no one watches for ever.
	parent context.Context
	ctx    context.Context
	cancel context.CancelFunc
	db     *sql.DB
	conn   *sql.Conn
	tx     *sql.Tx
	// held is the number of bytes of text the read keeps so far.
	held int
}

// spend counts the bytes of text a row adds to what the read keeps, and
// refuses a catalog that is larger than a run holds in memory.
func (s *session) spend(values ...string) error {
	for _, v := range values {
		s.held += len(v)
	}
	if s.held > maxSnapshotBytes {
		return &sizeError{fmt.Sprintf("the catalog holds more than %d MiB of text, which is more than a sync copies", maxSnapshotBytes>>20)}
	}
	return nil
}

// begin connects and opens the transaction: read-only, so the server
// refuses a write whatever is sent, and repeatable read, so every query
// sees one snapshot. It then sets the session up and checks that the
// transaction is read-only and the server is one the queries know.
func (c *pgCatalog) begin(parent context.Context, limit time.Duration) (*session, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	db, err := c.open()
	if err != nil {
		return nil, c.fail(parent, parent, "connect", err)
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(parent, limit)
	s := &session{c: c, parent: parent, ctx: ctx, cancel: cancel, db: db}
	if s.conn, err = db.Conn(ctx); err != nil {
		// The failure is read before the session is closed, which ends its
		// context.
		failure := c.fail(parent, ctx, "connect", err)
		s.close()
		return nil, failure
	}
	if s.tx, err = s.conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}); err != nil {
		// The failure is read before the session is closed, which ends its
		// context.
		failure := c.fail(parent, ctx, "open a read-only transaction", err)
		s.close()
		return nil, failure
	}
	var readOnly, version string
	var ignore [9]sql.NullString
	err = s.tx.QueryRowContext(ctx, sessionSQL).Scan(&ignore[0], &ignore[1], &ignore[2], &ignore[3], &ignore[4], &ignore[5],
		&ignore[6], &ignore[7], &ignore[8], &readOnly, &version)
	if err != nil {
		// The failure is read before the session is closed, which ends its
		// context.
		failure := c.fail(parent, ctx, "set up the read-only transaction", err)
		s.close()
		return nil, failure
	}
	if readOnly != "on" {
		s.close()
		return nil, &CatalogError{Op: "open a read-only transaction", Err: errors.New("the server did not make the transaction read-only, so nothing was read")}
	}
	if n, err := strconv.Atoi(version); err != nil || n < MinServerVersion {
		s.close()
		return nil, &CatalogError{Op: "check the server", Err: fmt.Errorf("the server reports version %s, and idxr db reads PostgreSQL 12 or newer",
			strconv.Quote(oneLine(version, 20)))}
	}
	return s, nil
}

// close ends the transaction without committing and closes the connection.
// The transaction changed nothing, so there is nothing to commit.
func (s *session) close() {
	if s.tx != nil {
		s.tx.Rollback()
	}
	if s.conn != nil {
		s.conn.Close()
	}
	s.db.Close()
	s.cancel()
}

// Verify connects and opens the read-only transaction, and reads nothing.
func (c *pgCatalog) Verify(ctx context.Context) error {
	s, err := c.begin(ctx, VerifyTimeout)
	if err != nil {
		return err
	}
	s.close()
	return nil
}

// query runs one catalog query and gives each row to scan. limit is the
// most rows the list may have; one more is a list that is too long, which
// fails the read.
func (s *session) query(what, text string, limit int, scan func(*sql.Rows) error) error {
	rows, err := s.tx.QueryContext(s.ctx, text)
	if err != nil {
		return s.c.fail(s.parent, s.ctx, "read "+what, err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		if n++; n > limit {
			return &CatalogError{Op: "read " + what, Err: fmt.Errorf("the database lists more than %d, which is more than a sync copies", limit)}
		}
		if err := scan(rows); err != nil {
			var tooLarge *sizeError
			if errors.As(err, &tooLarge) {
				return &CatalogError{Op: "read " + what, Err: err}
			}
			return s.c.fail(s.parent, s.ctx, "read "+what, err)
		}
	}
	if err := rows.Err(); err != nil {
		return s.c.fail(s.parent, s.ctx, "read "+what, err)
	}
	return nil
}

// sizeError says the catalog is not one a read keeps: it is too large, or
// a row of it is not what PostgreSQL returns.
type sizeError struct{ text string }

func (e *sizeError) Error() string { return e.text }

// bound cuts a text value the server sent to what this build keeps.
func bound(s string) string {
	if len(s) <= maxValueBytes {
		return s
	}
	end := maxValueBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// errObjectID refuses a row whose object ID is not one PostgreSQL gives:
// the ID is part of a file name when two names collide.
var errObjectID = &sizeError{"the server returned an object ID that is not from 1 to 4294967295"}

func validOID(oid int64) bool { return oid >= 1 && oid <= 1<<32-1 }

// systemSchema reports a schema that is never copied, whatever the server
// listed.
func systemSchema(name string) bool {
	return strings.HasPrefix(name, "pg_") || name == "information_schema"
}

// Read reads the whole catalog in one snapshot, and then the sample rows.
// Any catalog query that fails, fails the read.
func (c *pgCatalog) Read(ctx context.Context, samples int) (*Snapshot, error) {
	if samples < 0 || samples > MaxSamples {
		return nil, fmt.Errorf("the number of sample rows %d is not from 0 to %d", samples, MaxSamples)
	}
	s, err := c.begin(ctx, ReadTimeout)
	if err != nil {
		return nil, err
	}
	defer s.close()

	schemas := map[string]bool{}
	err = s.query("the schemas", schemasSQL, MaxObjects, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if !systemSchema(name) {
			schemas[name] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	snap := &Snapshot{}
	relations := map[int64]int{} // object ID to index in snap.Relations
	bytea := map[int64][]bool{}  // per relation, which columns are bytea
	err = s.query("the tables and views", relationsSQL, MaxObjects, func(rows *sql.Rows) error {
		var r Relation
		if err := rows.Scan(&r.OID, &r.Schema, &r.Name, &r.Kind, &r.Comment, &r.PartitionKey, &r.Definition, &r.DefinitionBytes); err != nil {
			return err
		}
		if !schemas[r.Schema] || relationKind(r.Kind) == "" {
			return nil
		}
		if !validOID(r.OID) {
			return errObjectID
		}
		if _, dup := relations[r.OID]; dup {
			return nil
		}
		r.Comment, r.PartitionKey, r.Definition = bound(r.Comment), bound(r.PartitionKey), bound(r.Definition)
		if err := s.spend(r.Schema, r.Name, r.Comment, r.PartitionKey, r.Definition); err != nil {
			return err
		}
		relations[r.OID] = len(snap.Relations)
		snap.Relations = append(snap.Relations, r)
		return nil
	})
	if err != nil {
		return nil, err
	}

	types := map[int64]int{}      // object ID to index in snap.Types
	composites := map[int64]int{} // the relation of a composite type to its index
	err = s.query("the types", typesSQL, MaxObjects, func(rows *sql.Rows) error {
		var t Type
		var relid int64
		if err := rows.Scan(&t.OID, &t.Schema, &t.Name, &t.Kind, &relid, &t.Comment, &t.BaseType, &t.NotNull, &t.Default, &t.Subtype); err != nil {
			return err
		}
		if !schemas[t.Schema] {
			return nil
		}
		if !validOID(t.OID) {
			return errObjectID
		}
		if _, dup := types[t.OID]; dup {
			return nil
		}
		t.Comment, t.BaseType, t.Default, t.Subtype = bound(t.Comment), bound(t.BaseType), bound(t.Default), bound(t.Subtype)
		if err := s.spend(t.Schema, t.Name, t.Comment, t.BaseType, t.Default, t.Subtype); err != nil {
			return err
		}
		types[t.OID] = len(snap.Types)
		if t.Kind == "c" && relid != 0 {
			composites[relid] = len(snap.Types)
		}
		snap.Types = append(snap.Types, t)
		return nil
	})
	if err != nil {
		return nil, err
	}

	err = s.query("the columns", columnsSQL, maxDetailRows, func(rows *sql.Rows) error {
		var relid int64
		var col Column
		var generated, identity string
		var isBytea bool
		if err := rows.Scan(&relid, &col.Name, &col.Type, &col.NotNull, &col.Default, &generated, &identity, &col.Comment, &isBytea); err != nil {
			return err
		}
		col.Type, col.Default, col.Comment = bound(col.Type), bound(col.Default), bound(col.Comment)
		if err := s.spend(col.Name, col.Type, col.Default, col.Comment); err != nil {
			return err
		}
		col.Generated = generated
		switch identity {
		case "a":
			col.Identity = "always"
		case "d":
			col.Identity = "by default"
		}
		if i, ok := relations[relid]; ok {
			snap.Relations[i].Columns = append(snap.Relations[i].Columns, col)
			bytea[relid] = append(bytea[relid], isBytea)
		} else if i, ok := composites[relid]; ok {
			snap.Types[i].Attributes = append(snap.Types[i].Attributes, col)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	err = s.query("the constraints", constraintsSQL, maxDetailRows, func(rows *sql.Rows) error {
		var relid, typid int64
		var con Constraint
		if err := rows.Scan(&relid, &typid, &con.Name, &con.Kind, &con.Definition); err != nil {
			return err
		}
		con.Definition = bound(con.Definition)
		if err := s.spend(con.Name, con.Definition); err != nil {
			return err
		}
		if i, ok := relations[relid]; ok && relid != 0 {
			snap.Relations[i].Constraints = append(snap.Relations[i].Constraints, con)
		} else if i, ok := types[typid]; ok && typid != 0 {
			snap.Types[i].Constraints = append(snap.Types[i].Constraints, con)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	err = s.query("the indexes", indexesSQL, maxDetailRows, func(rows *sql.Rows) error {
		var relid int64
		var ix Index
		if err := rows.Scan(&relid, &ix.Name, &ix.Definition); err != nil {
			return err
		}
		ix.Definition = bound(ix.Definition)
		if err := s.spend(ix.Name, ix.Definition); err != nil {
			return err
		}
		if i, ok := relations[relid]; ok {
			snap.Relations[i].Indexes = append(snap.Relations[i].Indexes, ix)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	err = s.query("the triggers", triggersSQL, maxDetailRows, func(rows *sql.Rows) error {
		var relid int64
		var tg Trigger
		if err := rows.Scan(&relid, &tg.Name, &tg.Definition); err != nil {
			return err
		}
		tg.Definition = bound(tg.Definition)
		if err := s.spend(tg.Name, tg.Definition); err != nil {
			return err
		}
		if i, ok := relations[relid]; ok {
			snap.Relations[i].Triggers = append(snap.Relations[i].Triggers, tg)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	seenFunction := map[int64]bool{}
	err = s.query("the functions and procedures", functionsSQL, MaxObjects, func(rows *sql.Rows) error {
		var f Function
		var kind string
		if err := rows.Scan(&f.OID, &f.Schema, &f.Name, &kind, &f.ArgTypes, &f.Arguments, &f.Returns, &f.Language, &f.Volatility,
			&f.Definition, &f.DefinitionBytes, &f.Comment); err != nil {
			return err
		}
		if !schemas[f.Schema] || (kind != "f" && kind != "p") || seenFunction[f.OID] {
			return nil
		}
		if !validOID(f.OID) {
			return errObjectID
		}
		seenFunction[f.OID] = true
		f.Procedure = kind == "p"
		f.ArgTypes, f.Arguments, f.Returns = bound(f.ArgTypes), bound(f.Arguments), bound(f.Returns)
		f.Definition, f.Comment = bound(f.Definition), bound(f.Comment)
		if err := s.spend(f.Schema, f.Name, f.ArgTypes, f.Arguments, f.Returns, f.Definition, f.Comment); err != nil {
			return err
		}
		snap.Functions = append(snap.Functions, f)
		return nil
	})
	if err != nil {
		return nil, err
	}

	err = s.query("the enum labels", labelsSQL, maxDetailRows, func(rows *sql.Rows) error {
		var typid int64
		var label string
		if err := rows.Scan(&typid, &label); err != nil {
			return err
		}
		if i, ok := types[typid]; ok {
			snap.Types[i].Labels = append(snap.Types[i].Labels, bound(label))
			return s.spend(label)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	seenExtension := map[int64]bool{}
	err = s.query("the extensions", extensionsSQL, MaxObjects, func(rows *sql.Rows) error {
		var e Extension
		if err := rows.Scan(&e.OID, &e.Name, &e.Version, &e.Schema, &e.Comment); err != nil {
			return err
		}
		if seenExtension[e.OID] {
			return nil
		}
		if !validOID(e.OID) {
			return errObjectID
		}
		seenExtension[e.OID] = true
		e.Version, e.Comment = bound(e.Version), bound(e.Comment)
		if err := s.spend(e.Name, e.Version, e.Schema, e.Comment); err != nil {
			return err
		}
		snap.Extensions = append(snap.Extensions, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if n := len(snap.Relations) + len(snap.Functions) + len(snap.Types) + len(snap.Extensions); n > MaxObjects {
		return nil, &CatalogError{Op: "read the catalog", Err: fmt.Errorf("the database lists %d objects, more than the %d a sync copies", n, MaxObjects)}
	}

	if samples > 0 {
		if err := s.sample(snap, relations, bytea, samples); err != nil {
			return nil, err
		}
	}
	return snap, nil
}

// sample copies up to n rows from every ordinary and partitioned table,
// and from nothing else: a view can run any function when it is read. Each
// table is read inside a savepoint of its own; a table that cannot be read
// gets its error, the savepoint is rolled back to, and the next table is
// read.
func (s *session) sample(snap *Snapshot, relations map[int64]int, bytea map[int64][]bool, n int) error {
	keys := map[int64][]string{}
	err := s.query("the primary keys", primaryKeysSQL, maxDetailRows, func(rows *sql.Rows) error {
		var relid int64
		var col string
		if err := rows.Scan(&relid, &col); err != nil {
			return err
		}
		if _, ok := relations[relid]; ok {
			keys[relid] = append(keys[relid], col)
		}
		return nil
	})
	if err != nil {
		return err
	}
	var ignore sql.NullString
	if err := s.tx.QueryRowContext(s.ctx, sampleSessionSQL).Scan(&ignore); err != nil {
		return s.c.fail(s.parent, s.ctx, "set the time limit of the samples", err)
	}
	for i := range snap.Relations {
		r := &snap.Relations[i]
		if r.Kind != RelTable && r.Kind != RelPartitioned {
			continue
		}
		if err := s.ctx.Err(); err != nil {
			return s.c.fail(s.parent, s.ctx, "sample the tables", err)
		}
		text, order, columns := sampleQuery(r, bytea[r.OID], keys[r.OID], n)
		if text == "" {
			r.Sample = &Sample{Order: order}
			continue
		}
		if _, err := s.tx.ExecContext(s.ctx, savepointSQL); err != nil {
			return s.c.fail(s.parent, s.ctx, "sample the tables", err)
		}
		sample, err := s.rows(text, len(columns), n)
		if err != nil {
			var tooLarge *sizeError
			if s.ctx.Err() != nil || errors.As(err, &tooLarge) {
				// The run was interrupted, the read ran out of time, or the
				// catalog is too large: not this table's failure.
				if tooLarge != nil {
					return &CatalogError{Op: "sample the tables", Err: err}
				}
				return s.c.fail(s.parent, s.ctx, "sample the tables", err)
			}
			// The transaction is aborted until the savepoint is rolled back
			// to. When that fails as well, nothing more can be read.
			if _, rerr := s.tx.ExecContext(s.ctx, rollbackSQL); rerr != nil {
				return s.c.fail(s.parent, s.ctx, "go on after a table that could not be sampled", rerr)
			}
			// Rolling back to a savepoint keeps it. It is released, so the
			// tables that cannot be read do not pile up one inside another.
			if _, rerr := s.tx.ExecContext(s.ctx, releaseSQL); rerr != nil {
				return s.c.fail(s.parent, s.ctx, "go on after a table that could not be sampled", rerr)
			}
			r.SampleError = s.c.text(err)
			continue
		}
		if _, err := s.tx.ExecContext(s.ctx, releaseSQL); err != nil {
			return s.c.fail(s.parent, s.ctx, "sample the tables", err)
		}
		sample.Order, sample.Columns = order, columns
		r.Sample = sample
	}
	return nil
}

// sampleQuery is the query that reads up to n rows of a table, how its
// rows are ordered, and the names of its columns. Every name in it is one
// identifier quoted by pgx.Identifier; nothing else of the catalog is in
// the text. A bytea column is read as its size, and every other column as
// the text its type writes, cut one character past what is written so that
// a cut can be marked. The text is "" for a table without columns.
func sampleQuery(r *Relation, bytea []bool, key []string, n int) (text, order string, columns []string) {
	order = OrderTable
	if len(r.Columns) == 0 {
		return "", order, nil
	}
	list := make([]string, len(r.Columns))
	for i, col := range r.Columns {
		id := pgx.Identifier{col.Name}.Sanitize()
		if i < len(bytea) && bytea[i] {
			list[i] = "'(' || octet_length(" + id + ")::text || ' bytes)'"
		} else {
			// format writes a value with the output function of its type.
			// A cast to text would run the function of a cast the owner of
			// the type made, as the role that reads.
			list[i] = "CASE WHEN " + id + " IS NULL THEN NULL ELSE left(format('%s', " + id + "), " + strconv.Itoa(MaxCellRunes+1) + ") END"
		}
		columns = append(columns, col.Name)
	}
	by := ""
	switch {
	case len(key) > 0:
		quoted := make([]string, len(key))
		for i, k := range key {
			quoted[i] = pgx.Identifier{k}.Sanitize()
		}
		by, order = " ORDER BY "+strings.Join(quoted, ", "), OrderPrimaryKey
	case r.Kind == RelTable:
		// An ordinary table has a ctid; a partitioned table has no rows of
		// its own, and is read in the order its partitions give.
		by, order = " ORDER BY ctid", OrderCtid
	}
	text = "/* idxr:sample */ SELECT " + strings.Join(list, ", ") + " FROM " + pgx.Identifier{r.Schema, r.Name}.Sanitize() +
		by + " LIMIT " + strconv.Itoa(n)
	return text, order, columns
}

// rows reads the rows of one sample query: at most n, each with width
// values. A value that is NULL is shown as NULL.
func (s *session) rows(text string, width, n int) (*Sample, error) {
	rows, err := s.tx.QueryContext(s.ctx, text)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &Sample{}
	values := make([]sql.NullString, width)
	targets := make([]any, width)
	for i := range values {
		targets[i] = &values[i]
	}
	for rows.Next() {
		if len(out.Rows) >= n {
			break
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		row := make([]string, width)
		for i, v := range values {
			row[i] = "NULL"
			if v.Valid {
				// The query cut the value; a server that did not is cut here.
				row[i], _ = cutBytes(v.String, 4*(MaxCellRunes+1))
			}
		}
		if err := s.spend(row...); err != nil {
			return nil, err
		}
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
