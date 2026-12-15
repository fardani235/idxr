// Package pgsource keeps a local Markdown description of the schema of a
// PostgreSQL database in a managed folder, so idxr indexes and cites a
// table, a view, a function, or a type like any note.
//
// A sync reads the catalog in one read-only transaction, renders one file
// per object under <folder>/<schema>/{tables,views,functions,types} and
// <folder>/extensions, and records what it wrote in a hidden state database
// there. It never writes to the database.
//
// Everything the database returns is untrusted, and so is the state
// database, which sits in a folder anything can write. A name, a comment,
// and a default are cleaned to one line and escaped before they are written;
// a definition is put in a fence longer than any run of backticks inside it.
// Names that reach the file system are built from a safe character set, and
// every file operation is confined to the managed folder. A file the state
// does not record is never overwritten or removed, a recorded file is
// replaced or removed only while its header names its object, and the
// password is never part of a message.
package pgsource

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Folder is the name of the managed folder inside a workspace.
const Folder = "Database"

// The hidden files the source keeps in the managed folder. The indexer
// skips hidden entries, so it never reads them.
const (
	StateFile     = ".idxr-db.db"
	damagedPrefix = ".idxr-db.db.damaged-"
	lockName      = ".idxr-db.lock"
	tempPrefix    = ".tmp-"
)

// Limits on what the database, or an edited state, can make a run do or
// hold.
const (
	// MaxSamples is the most rows --samples copies from one table.
	MaxSamples = 5
	// MaxBodyBytes is the most of a function or procedure definition, and of
	// a view definition, that is written.
	MaxBodyBytes = 256 << 10
	// MaxObjects is the most objects one database may list. A catalog with
	// more is not copied at all, so nothing is removed by half a listing.
	MaxObjects = 100_000
	// MaxNameBytes is the longest directory or file name that is written.
	MaxNameBytes = 100
	// MaxCellRunes is the longest sampled cell that is written.
	MaxCellRunes = 80

	// maxDetailRows is the most rows one detail query (columns, constraints,
	// indexes, triggers, enum labels) may return.
	maxDetailRows = 2_000_000
	// maxNameRunes is the longest name that is written. PostgreSQL cuts an
	// identifier at 63 bytes; a server that does not is still bounded.
	maxNameRunes = 200
	// maxTypeRunes is the longest type, argument list, or signature.
	maxTypeRunes = 2000
	// maxCommentRunes is the longest comment, and maxDefaultRunes the
	// longest default expression.
	maxCommentRunes = 2000
	maxDefaultRunes = 1000
	// maxClauseBytes is the most of a constraint, index, trigger, or
	// partition-key definition that is written.
	maxClauseBytes = 16 << 10
	// maxFileBytes is the largest object file that is written or read back.
	maxFileBytes = 8 << 20
	// maxMessageBytes is the largest protocol message accepted from the
	// server.
	maxMessageBytes = 64 << 20
	// maxSnapshotBytes is the most text one read of the catalog keeps in
	// memory. A catalog with more is not copied at all.
	maxSnapshotBytes = 512 << 20
	// maxFolderEntries is the most entries of the folder a run looks at.
	maxFolderEntries = 400_000
	// maxErrorRunes is the longest error text that is recorded.
	maxErrorRunes = 300
	// maxStateRows is the most rows of the state a run reads.
	maxStateRows = MaxObjects
)

// The time limits of a run.
const (
	// ConnectTimeout bounds the connection, from the name lookup to the
	// authentication.
	ConnectTimeout = 30 * time.Second
	// CatalogTimeout bounds one catalog query, and SampleTimeout one sample
	// query: a table without a primary key is read in table order, which on
	// a large table is slow, and such a table is skipped instead of waited
	// for. LockTimeout bounds the wait for a lock another session holds.
	CatalogTimeout = 2 * time.Minute
	SampleTimeout  = 10 * time.Second
	LockTimeout    = 5 * time.Second
	// VerifyTimeout bounds the check of a connection, and ReadTimeout one
	// whole read of the catalog with its samples. The limits above are the
	// server's to keep; these two are kept here, so a server that stops
	// answering does not hold a run for ever.
	VerifyTimeout = time.Minute
	ReadTimeout   = 30 * time.Minute
)

// MinServerVersion is the oldest PostgreSQL the catalog queries are written
// for, as server_version_num.
const MinServerVersion = 120000

// ErrBusy says another db command is writing the folder.
var ErrBusy = errors.New("another db sync is writing this folder")

// errNoState says the folder holds no state yet.
var errNoState = errors.New("no object has been synced into this folder")

// ErrInterrupted says the last sync was killed before it finished, so the
// state holds a journal that has to be rolled back before it can be read.
// The next sync repairs it in place.
var ErrInterrupted = errors.New("the last db sync was interrupted")

// ErrNotSetUp says the options hold no connection or no password.
var ErrNotSetUp = errors.New("the database connection is not set up")

// NewerStateError refuses a state database written by a newer build.
type NewerStateError struct {
	Path  string
	Found int
}

func (e *NewerStateError) Error() string {
	return fmt.Sprintf("the db state %s has version %d, and this build reads up to version %d; use the newer idxr that wrote it",
		e.Path, e.Found, stateVersion)
}

// ConnectionError says the files in the folder were copied from another
// database than the configured one. Nothing is changed.
type ConnectionError struct {
	// Configured is the identity of the configured connection, and Found
	// the one the state records.
	Configured, Found string
}

func (e *ConnectionError) Error() string {
	return "the files in this folder were copied from " + e.Found + ", and the configured database is " + e.Configured
}

// FolderError says the managed folder, or a generated directory inside it,
// is not a real folder.
type FolderError struct{ Path string }

func (e *FolderError) Error() string {
	return e.Path + " is not a folder; the db source writes only to a real folder of that name"
}

// CatalogError says the catalog could not be read: the connection failed,
// the server refused it, or a query failed. Its text never holds the
// password.
type CatalogError struct {
	// Op is what was being done, such as "connect" or "read the tables".
	Op  string
	Err error
	// Auth says the server refused the user or the password.
	Auth bool
	// Cleartext says the server asked for the password in the clear over a
	// connection that is not verified, and was refused.
	Cleartext bool
}

func (e *CatalogError) Error() string { return e.Op + ": " + e.Err.Error() }
func (e *CatalogError) Unwrap() error { return e.Err }

// Settings are the public half of the connection.
type Settings struct {
	Host     string
	Port     int
	Database string
	User     string
	SSLMode  string
}

// Catalog reads one PostgreSQL database. The sync and the commands work on
// this interface, so their tests need no server.
type Catalog interface {
	// Verify connects, opens a read-only transaction, and checks that the
	// server is one the queries are written for. It reads no object.
	Verify(ctx context.Context) error
	// Read reads every copied object in one read-only snapshot. samples is
	// the number of rows to copy from every table, 0 for none. An error is
	// a read that failed as a whole; a table whose rows could not be
	// sampled is in the snapshot with its SampleError set.
	Read(ctx context.Context, samples int) (*Snapshot, error)
}

// Snapshot is what one read of the catalog found.
type Snapshot struct {
	Relations  []Relation
	Functions  []Function
	Types      []Type
	Extensions []Extension
}

// The kinds of a relation, as pg_class.relkind has them.
const (
	RelTable       = "r"
	RelPartitioned = "p"
	RelView        = "v"
	RelMatView     = "m"
)

// Relation is a table, a partitioned table, a view, or a materialized view.
type Relation struct {
	OID     int64
	Schema  string
	Name    string
	Kind    string // RelTable, RelPartitioned, RelView, or RelMatView
	Comment string
	// PartitionKey is the partition key of a partitioned table.
	PartitionKey string
	// Definition is the query of a view or a materialized view, and
	// DefinitionBytes its size before the server cut it.
	Definition      string
	DefinitionBytes int64
	Columns         []Column
	Constraints     []Constraint
	Indexes         []Index
	Triggers        []Trigger
	// Sample is the rows copied from a table, nil when none were asked for
	// or they could not be read; SampleError then says why.
	Sample      *Sample
	SampleError string
}

// Column is a column of a relation or an attribute of a composite type.
type Column struct {
	Name    string
	Type    string
	NotNull bool
	Default string
	// Generated is the letter of pg_attribute.attgenerated when Default is
	// the expression of a generated column: s for a stored one, v for a
	// virtual one. Identity is "always" or "by default" for an identity
	// column.
	Generated string
	Identity  string
	Comment   string
}

// Constraint is a constraint of a table or a domain. Kind is the letter of
// pg_constraint.contype.
type Constraint struct {
	Name       string
	Kind       string
	Definition string
}

// Index is an index of a table or a materialized view.
type Index struct {
	Name       string
	Definition string
}

// Trigger is a non-internal trigger of a relation.
type Trigger struct {
	Name       string
	Definition string
}

// Sample is the rows copied from one table.
type Sample struct {
	// Order says how the rows were ordered: "primary key", "ctid", or
	// "table order".
	Order   string
	Columns []string
	// Rows hold one text per column, already cut to MaxCellRunes.
	Rows [][]string
}

// Function is a function or a procedure.
type Function struct {
	OID    int64
	Schema string
	Name   string
	// Procedure is true for a procedure.
	Procedure bool
	// ArgTypes are the types of the input arguments, which tell overloads
	// apart; Arguments is the full argument list with names and defaults.
	ArgTypes  string
	Arguments string
	Returns   string
	Language  string
	// Volatility is the letter of pg_proc.provolatile.
	Volatility string
	// Definition is what pg_get_functiondef returns, which holds a plain
	// body and a SQL-standard body alike; DefinitionBytes is its size
	// before the server cut it.
	Definition      string
	DefinitionBytes int64
	Comment         string
}

// Type is a user-defined type. Kind is the letter of pg_type.typtype: b for
// a base type, c for a composite type, d for a domain, e for an enum, and r
// for a range.
type Type struct {
	OID     int64
	Schema  string
	Name    string
	Kind    string
	Comment string
	// Labels are the labels of an enum, in order.
	Labels []string
	// BaseType, NotNull, Default, and Constraints describe a domain.
	BaseType    string
	NotNull     bool
	Default     string
	Constraints []Constraint
	// Subtype is the element type of a range.
	Subtype string
	// Attributes are the attributes of a composite type.
	Attributes []Column
}

// Extension is an installed extension.
type Extension struct {
	OID     int64
	Name    string
	Version string
	Schema  string
	Comment string
}

// Options say which folder a command works on and how it reaches the
// database.
type Options struct {
	// Parent is the resolved folder the managed folder is in, and Name its
	// name there: the workspace's folder and Folder by default, or the
	// parent and the last element of db.folder. CreateParent says the
	// parent may be made, which is so for db.folder only.
	Parent       string
	Name         string
	CreateParent bool
	// Database is the name written in every file, and Connection the
	// identity the folder is bound to: host:port/database.
	Database   string
	Connection string
	// Catalog reads the database.
	Catalog Catalog
	// Samples is the number of rows to copy from every table, 0 to
	// MaxSamples.
	Samples int
	// DryRun reads and reports, and writes nothing at all.
	DryRun bool
	// Progress, when set, is called as objects are written.
	Progress func(Progress)
	// Scrub, when set, removes the password from a text before it is
	// written to a generated file, recorded in the state, or put in a
	// problem. The catalog's errors hold none; this is the second guard.
	Scrub func(string) string
	// Now replaces the clock; nil is time.Now.
	Now func() time.Time
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Progress is one step of a sync.
type Progress struct {
	// Done is the number of objects looked at so far, of Total.
	Done, Total int
}

// Result is what a sync did, or with DryRun what it would do.
type Result struct {
	// Listed is the number of objects the catalog listed. Each one is in
	// exactly one of Written, Unchanged, and Failed.
	Listed int
	// Written is the number of object files written: Added new ones and
	// Updated existing ones.
	Written int
	Added   int
	Updated int
	// Unchanged is the number of objects whose file was left as it is.
	Unchanged int
	// Removed is the number of object files removed.
	Removed int
	// Failed is the number of objects that could not be rendered or
	// written.
	Failed int
	// Sampled is the number of tables whose rows were copied.
	Sampled int
	// Adopted is the number of files taken into a state that did not record
	// them.
	Adopted int
	// Objects is the number of objects in the state after the run.
	Objects int
	// Rebuilt says the run made a new state.
	Rebuilt bool
	// Problems are one line per object or file the run could not handle.
	Problems []string
	// Notes are things the person should know that are not problems.
	Notes []string
}

// Status is the state of a folder as status shows it.
type Status struct {
	Objects int
	// Failed is the number of objects whose last sync failed.
	Failed    int
	LastSync  time.Time
	LastError string
	// Connection is the identity the folder is bound to, or "".
	Connection string
}
