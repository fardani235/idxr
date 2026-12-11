package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/safetext"
)

const cacheHelp = `idxr cache shows the index cache and removes one index from it.

Usage:
  idxr cache list [--json]                    list the indexes in the cache
  idxr cache size [--json]                    print their total size
  idxr cache remove FOLDER|ID [--json]        remove the index of one folder

The cache holds one directory per indexed folder in idxr/ under the user cache
directory (~/.cache/idxr/ on Linux), named by its id: 32 lowercase hex
characters made from the folder path. An index holds a copy of the text of its
folder's notes, and is built again by the next idxr index or ask.

list prints one line per entry, largest first: the id, the size, the time of
its last change, "held" when a run is opening or writing it, and the folder it
was built from. The folder is "(unknown)" when it cannot be read: a damaged
index, an empty directory, or one that never recorded a folder. Such an entry
is removed by its id. The last change is the newest time of the index files,
without the shared-memory file or an empty write-ahead log, so a read-only
question does not move it. The size
counts every file, the write-ahead log too; a link counts as its own length
and a hard link once per name.

size prints the total size and the number of entries.

remove removes one entry and nothing else: not the folder, not its notes, not
the configuration, not another entry. FOLDER is the folder the index was built
for; it may be gone, in which case give the path list shows. An existing
folder is taken as a folder even when its name looks like an id. An entry is
refused when a run holds it, and when its index records another folder than
the one given. A terminal chat that has the index open and is idle holds no
lock and is not seen; on Linux it keeps answering from the removed files until
it is closed, and on Windows the removal fails.

To start over completely, delete the whole cache directory and the
configuration file; remove takes one index only.

cache needs no configuration and reads none, opens no model and no index for
a search, and applies no folder rule, because it names an index, not a
folder to read. It uses the user cache directory, which XDG_CACHE_HOME moves.
The list, the size, and the removal go to standard output; problems go to
standard error. A missing cache directory is an empty cache.

Exit status: 0 done, 1 the entry is held, absent, not a directory, or records
another folder, or the cache directory cannot be used, 2 usage error.

Flags:
`

// cacheDocument is the --json output of the cache command. Its keys are a
// contract; see documentVersion. caches is always present: the entries for
// list and size, the removed one for remove. size adds total and count, and
// remove adds removed, the id, which is "" when nothing was removed.
type cacheDocument struct {
	Version int           `json:"version"`
	Command string        `json:"command"`
	Action  string        `json:"action"`
	OK      bool          `json:"ok"`
	Caches  []cacheRecord `json:"caches"`
	Total   *int64        `json:"total,omitempty"`
	Count   *int          `json:"count,omitempty"`
	Removed *string       `json:"removed,omitempty"`
	Error   string        `json:"error"`
}

// cacheRecord is one entry. size is in bytes; last_change is RFC 3339, UTC,
// and "" when unknown, as folder is.
type cacheRecord struct {
	ID         string `json:"id"`
	Folder     string `json:"folder"`
	Size       int64  `json:"size"`
	LastChange string `json:"last_change"`
	Held       bool   `json:"held"`
}

func newCacheRecord(e index.CacheEntry) cacheRecord {
	r := cacheRecord{ID: e.ID, Folder: e.Folder, Size: e.Size, Held: e.Held}
	if !e.LastChange.IsZero() {
		r.LastChange = utc(e.LastChange)
	}
	return r
}

// cacheArity is how many arguments each subcommand takes after its name.
var cacheArity = map[string]int{"list": 0, "size": 0, "remove": 1}

func runCache(e *cmdEnv, args []string) int {
	flags := flag.NewFlagSet("idxr cache", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "write one JSON document to standard output")
	c := &common{name: "cache", flags: flags}
	doc := cacheDocument{Version: documentVersion, Command: "cache", Caches: []cacheRecord{}}
	end := func(status int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if *asJSON {
			doc.OK = status == exitOK
			doc.Error = failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}
	usage := func(problem string) int { return end(exitUsage, c.usage(problem)) }

	positional, err := interleaved(flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		flags.SetOutput(e.stderr)
		fmt.Fprint(e.stderr, cacheHelp)
		flags.PrintDefaults()
		return exitOK
	case err != nil:
		*asJSON = *asJSON || wantsJSON(args)
		return usage(sentence(err.Error()))
	}
	if len(positional) == 0 {
		return usage("Give a subcommand: list, size, or remove")
	}
	sub := positional[0]
	want, known := cacheArity[sub]
	if !known {
		return usage("Unknown subcommand " + strconv.Quote(safetext.Truncate(sub, 40)) + "; give list, size, or remove")
	}
	doc.Action = sub
	switch sub {
	case "size":
		doc.Total, doc.Count = new(int64), new(int)
	case "remove":
		doc.Removed = new(string)
	}
	switch {
	case len(positional)-1 != want && want == 0:
		return usage(sub + " takes no argument")
	case len(positional)-1 != want:
		return usage("Give one folder or id: idxr cache remove FOLDER|ID")
	case sub == "remove" && strings.TrimSpace(positional[1]) == "":
		return usage("The folder or id given is empty")
	}

	base, err := index.CacheBase(e.cacheBase)
	if err != nil {
		return end(exitFailure, sentence(err.Error())+".")
	}

	if sub == "remove" {
		return removeCacheEntry(e, &doc, *asJSON, base, positional[1], end)
	}

	entries, err := index.ListCache(base)
	if err != nil {
		return end(exitFailure, "The cache directory "+base+" cannot be read: "+sentence(err.Error())+".")
	}
	// Largest first: the list is read to find what to reclaim.
	slices.SortStableFunc(entries, func(a, b index.CacheEntry) int {
		if a.Size != b.Size {
			if a.Size > b.Size {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	var total int64
	for _, en := range entries {
		doc.Caches = append(doc.Caches, newCacheRecord(en))
		total += en.Size
	}
	if sub == "size" {
		*doc.Total, *doc.Count = total, len(entries)
	}
	if !*asJSON {
		text := cacheSizeText(total, len(entries))
		if sub == "list" {
			text = cacheListText(entries)
		}
		if _, err := io.WriteString(e.stdout, text); err != nil {
			e.say("The result could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}

// removeCacheEntry is cache remove. arg is a folder or an id: a folder that
// exists is that folder, else an id is an id, else the argument is the path
// of a folder that is gone, compared as the list shows it.
func removeCacheEntry(e *cmdEnv, doc *cacheDocument, asJSON bool, base, arg string, end func(int, string) int) int {
	quoted := strconv.Quote(safetext.Truncate(arg, 200))
	// The entries the argument can name, in order: an id, and the folder an
	// index for it must record, "" for an id given as such.
	type candidate struct{ id, folder string }
	var candidates []candidate
	existing := false
	if root, err := index.ResolveRoot(arg); err == nil {
		existing = true
		candidates = []candidate{{index.CacheID(root), root}}
	} else if index.IsCacheID(arg) {
		candidates = []candidate{{arg, ""}}
	} else {
		// A folder that is gone: the path as given, made absolute, then with
		// the links in the part that is still there resolved, which is how
		// the index was keyed when the folder existed.
		path, err := config.ExpandHome(arg)
		if err == nil {
			path, err = filepath.Abs(path)
		}
		if err != nil {
			return end(exitFailure, "The folder "+quoted+" cannot be read: "+sentence(err.Error())+".")
		}
		candidates = []candidate{{index.CacheID(path), path}}
		if real := index.ResolveExisting(path); real != path {
			candidates = append(candidates, candidate{index.CacheID(real), real})
		}
	}

	var (
		removed index.CacheEntry
		err     error
	)
	for _, c := range candidates {
		if removed, err = index.RemoveCacheEntry(base, c.id, c.folder); !errors.Is(err, index.ErrNoEntry) {
			break
		}
	}

	var held *index.HeldError
	var mismatch *index.FolderMismatchError
	var leftover *index.LeftoverError
	switch {
	case err == nil:
	case errors.Is(err, index.ErrNoCache):
		return end(exitFailure, "The cache directory "+base+" does not exist, so there is no index to remove.")
	case errors.Is(err, index.ErrNoEntry):
		hint := " Run idxr cache list to see the entries."
		if existing && index.IsCacheID(arg) {
			hint = " " + quoted + " is an existing folder here, so it was taken as a folder; run the command from another directory to name the id."
		}
		return end(exitFailure, "There is no index in the cache for "+quoted+"."+hint)
	case errors.Is(err, index.ErrNotEntry):
		return end(exitFailure, "The cache entry "+quoted+" is not a directory, and only an index directory is removed. Nothing was removed.")
	case errors.As(err, &held):
		return end(exitFailure, "A run holds the index "+held.ID+" (its "+held.Lock+" is taken): it is being opened or written. "+
			"Nothing was removed; try again when the run ends.")
	case errors.As(err, &mismatch):
		return end(exitFailure, "The index "+mismatch.ID+" records the folder "+safetext.Line(mismatch.Recorded)+", not "+
			safetext.Line(mismatch.Given)+". Nothing was removed.")
	case errors.As(err, &leftover):
		doc.Caches = append(doc.Caches, newCacheRecord(removed))
		*doc.Removed = removed.ID
		return end(exitFailure, "The index "+removed.ID+" was taken out of the cache, but "+safetext.Line(leftover.Path)+
			" could not be deleted: "+sentence(leftover.Err.Error())+". Delete that directory to reclaim the space.")
	default:
		return end(exitFailure, "The index for "+quoted+" could not be removed: "+sentence(err.Error())+". Nothing was removed.")
	}
	doc.Caches = append(doc.Caches, newCacheRecord(removed))
	*doc.Removed = removed.ID
	if !asJSON {
		folder := "an unknown folder"
		if removed.Folder != "" {
			folder = safetext.Line(removed.Folder)
		}
		line := fmt.Sprintf("Removed %s, %s, the index of %s. The folder and the configuration are unchanged.\n",
			removed.ID, humanBytes(removed.Size), folder)
		if _, err := io.WriteString(e.stdout, line); err != nil {
			e.say("The result could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}

// cacheListText is the text of list: one entry per line, with the id, the
// size, the local time of the last change, the lock state, and the folder.
func cacheListText(entries []index.CacheEntry) string {
	var b strings.Builder
	for _, en := range entries {
		last := "-"
		if !en.LastChange.IsZero() {
			last = en.LastChange.Local().Format(stamp)
		}
		held := "-   "
		if en.Held {
			held = "held"
		}
		folder := "(unknown)"
		if en.Folder != "" {
			folder = safetext.Line(en.Folder)
		}
		fmt.Fprintf(&b, "%s  %10s  %16s  %s  %s\n", en.ID, humanBytes(en.Size), last, held, folder)
	}
	return b.String()
}

// cacheSizeText is the text of size.
func cacheSizeText(total int64, count int) string {
	return fmt.Sprintf("%s (%d bytes) in %s\n", humanBytes(total), total, plural(count, "entry", "entries"))
}

// humanBytes is a size in binary units with one decimal.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
