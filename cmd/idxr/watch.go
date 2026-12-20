package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"idxr/internal/config"
	idxsession "idxr/internal/session"
	"idxr/internal/watch"
)

const watchHelp = `idxr watch keeps the index of a folder up to date while the folder is edited.

Usage:
  idxr watch [flags] [folder]

It selects the folder as idxr index does: the active workspace's folder;
--workspace NAME, or IDXR_WORKSPACE, selects another workspace; a folder
given here, with --folder, or in IDXR_FOLDER is used for this run only, wins
over a workspace, and is not saved. --workspace together with a folder is a
usage error. The configuration is read once, when watch starts.

watch runs one incremental index when it starts, then watches the folder and
its subfolders for changes to .md, .markdown, .pdf, .txt, .html, .docx, and
.epub files. A run starts
when no change has come for half a second; changes made during a run cause
one more run after it, never a second run at the same time. Hidden entries,
those whose name starts with a dot, are not watched, and symbolic links are
not followed. A full incremental run also happens every 5 minutes, so a
change the system did not report is picked up; where changes cannot be
watched, that scan is all watch does, and it says so.

Each run takes the index's write lock while it writes, as idxr index does,
and waits for another run that holds it; an idle watch holds no lock. Stop
watch before removing its index with idxr cache remove.

Everything a person reads goes to standard error: the start line, each run's
summary, warnings, problems, and failures. Standard output stays empty,
except with --json, which writes one JSON object per line: "ready" when
watching starts, "run" after each run with the keys of the idxr index
document, "error" for a failure before watching starts, and "stopped" at
the end. A failed run is reported and watching goes on.

ctrl+c or SIGTERM cancels the active run, which leaves the previous index in
use, and stops; a second signal stops at once.

Exit status: 1 failure before watching starts, 2 usage error, 130 or 143
stopped by a signal.

Flags:
`

// watchEvent is one line of watch --json: the ready, error, and stopped
// events. Its keys are a contract; see documentVersion.
type watchEvent struct {
	Version int    `json:"version"`
	Command string `json:"command"`
	Event   string `json:"event"`
	Folder  string `json:"folder"`
	Error   string `json:"error"`
}

// watchRunEvent is the run event: the index document with the event name.
type watchRunEvent struct {
	indexDocument
	Event string `json:"event"`
}

// The schedule of watch, and the watcher it uses. They are variables so a
// test can shorten the schedule and replace the watcher.
var (
	watchDebounce = watch.Debounce
	watchPeriod   = watch.Period
	startWatcher  = func(root string) (changeSource, error) {
		w, err := watch.Start(root)
		if err != nil {
			// Not a nil *Watcher in an interface, which is not nil.
			return nil, err
		}
		return w, nil
	}
)

// changeSource is what watch needs of a watcher.
type changeSource interface {
	Changes() <-chan struct{}
	Warnings() <-chan string
	Rescan()
	Close() error
}

func runWatch(e *cmdEnv, args []string) int {
	c := newFlags("watch")
	c.flags.Lookup("json").Usage = "write one JSON object per line to standard output for each event"
	folder := ""
	// fail reports a failure before watching starts and returns status.
	fail := func(status int, failure string) int {
		e.say(failure)
		if c.json {
			if err := e.writeDocument(watchEvent{Version: documentVersion, Command: "watch", Event: "error",
				Folder: folder, Error: failure}); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}

	switch err := c.parse(e, args, watchHelp); {
	case err == errHelp:
		return exitOK
	case err != nil:
		return fail(exitUsage, c.usage(sentence(err.Error())))
	}
	given, problem := c.runFolder()
	if problem != "" {
		return fail(exitUsage, c.usage(problem))
	}

	// The same checks as index, before anything is watched: the
	// configuration, the workspace, the folder, and the egress rule.
	sess, err := e.open(c.workspace, given, false)
	if err != nil {
		if e.ctx.Err() != nil {
			return e.stopWatch(c.json, "")
		}
		return fail(exitFailure, openFailure(err))
	}
	baseCfg := sess.Config
	defer func() {
		if sess != nil {
			sess.Close()
		}
	}()
	folder = sess.RootPath

	// A stream nobody reads any more ends the watch: ctx is cancelled and
	// the status says it failed.
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	var writeErr error
	emit := func(v any) {
		if writeErr != nil || !c.json {
			return
		}
		if err := e.writeDocument(v); err != nil {
			writeErr = err
			cancel()
		}
	}

	w, err := startWatcher(folder)
	var changes <-chan struct{}
	var warnings <-chan string
	if err != nil {
		reason := sentence(err.Error())
		if errors.Is(err, watch.ErrUnsupported) {
			reason = "This system does not report file changes to idxr"
		}
		e.say(reason + ". The folder is scanned for changes every " + every(watchPeriod) + " instead.")
	} else {
		defer w.Close()
		changes, warnings = w.Changes(), w.Warnings()
	}

	if !c.quiet {
		e.say("watching " + folder + "; press ctrl+c to stop")
	}
	emit(watchEvent{Version: documentVersion, Command: "watch", Event: "ready", Folder: folder})

	// refresh keeps the session's open folder equal to the folder now at
	// its path. A folder can be renamed or removed and replaced while watch
	// runs; the watcher then watches the new path, and the old os.Root must
	// not be used for indexing it.
	refresh := func() error {
		info, err := os.Lstat(folder)
		if err != nil {
			return fmt.Errorf("the folder %s cannot be read: %w", folder, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("the folder %s is not a directory", folder)
		}
		if sess != nil {
			if opened, err := sess.Root.Stat("."); err == nil && os.SameFile(info, opened) {
				return nil
			}
			sess.Close()
			sess = nil
		}
		fresh, err := e.openWatchAt(baseCfg, folder)
		if err != nil {
			return err
		}
		sess = fresh
		return nil
	}

	loop := &watch.Loop{
		Debounce: watchDebounce,
		Period:   watchPeriod,
		Changes:  changes,
		Warnings: warnings,
		Warn:     e.say,
		Run: func(ctx context.Context) {
			doc := newIndexDocument("watch")
			doc.Folder = folder
			if err := refresh(); err != nil {
				failure := openFailure(err)
				if ctx.Err() != nil {
					doc.Cancelled = true
					failure = fmt.Sprintf(cancelledText, plural(0, "file", "files"))
				}
				e.say(failure)
				doc.Error = failure
				emit(watchRunEvent{indexDocument: doc, Event: "run"})
				return
			}
			sum, runErr := e.indexer(sess, c.quiet).Run(ctx)
			// The reason for a rebuild belongs to the first run only. Until
			// a run completes, the index itself keeps the reason, and the
			// indexer reports it from there.
			sess.Rebuilt = ""
			status, failure := e.reportIndexRun(sess, sum, runErr, c.json, c.quiet, &doc)
			if status == exitOK {
				e.say(indexSummary(folder, sum))
			} else {
				e.say(failure)
			}
			doc.Error = failure
			emit(watchRunEvent{indexDocument: doc, Event: "run"})
		},
	}
	if err == nil {
		loop.Periodic = w.Rescan
	}
	loop.Serve(ctx)

	if writeErr != nil {
		e.say("The result could not be written: " + writeErr.Error())
		return exitFailure
	}
	return e.stopWatch(c.json, folder)
}

// openWatchAt opens the session for the same folder at root with the
// configuration watch started with. It is used when the watched folder was
// replaced while watch runs.
func (e *cmdEnv) openWatchAt(cfg config.Config, root string) (*idxsession.Session, error) {
	return idxsession.Open(idxsession.Options{
		ConfigPath: e.configPath,
		CacheBase:  e.cacheBase,
		StateDir:   e.stateDir,
		Folder:     root,
		Getenv:     e.getenv,
		SecretsFor: e.secretsFor,
		PDF:        e.pdf,
		OCR:        e.ocr,
		Context:    e.ctx,
		Config:     &cfg,
	})
}

// stopWatch reports a watch stopped by a signal and returns its status.
func (e *cmdEnv) stopWatch(json bool, folder string) int {
	if folder != "" {
		e.say("Stopped watching " + folder + ".")
	} else {
		e.say("Stopped before watching started.")
	}
	if json {
		if err := e.writeDocument(watchEvent{Version: documentVersion, Command: "watch", Event: "stopped", Folder: folder}); err != nil {
			e.say("The result could not be written: " + err.Error())
		}
	}
	return e.interrupted()
}

// every says a period in words: "5 minutes".
func every(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return plural(int(d/time.Minute), "minute", "minutes")
	}
	return d.String()
}
