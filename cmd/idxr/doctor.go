package main

import (
	"strings"

	"idxr/internal/doctor"
)

const doctorHelp = `idxr doctor checks whether this machine can index and answer, and prints a
report: one line per check with its status (ok, warn, fail, or skip), and a
hint below a check that needs an action.

Usage:
  idxr doctor [flags]

It checks the runtime, the configuration, the workspaces, the folder,
pdftotext, the OCR programs (tesseract and pdftoppm), the index, free disk
space, the local model service, the chat model, the embedding model, and the
egress log. A missing OCR program is a warning: scanned PDF pages are then
not OCRed. It runs without a
configuration: that is then the failed check, and the checks that need one
are skipped. It examines the active workspace; --workspace NAME, or
IDXR_WORKSPACE, examines another, and --folder examines a folder that is in no
workspace. Another workspace whose folder is missing is reported as skip.

doctor changes nothing: it does not create or update the index, write the
configuration, or touch the folder. It reads the egress log without a lock, a
mode change, or a state directory created for it. It sends no note text,
question, or file name anywhere. A remote endpoint is asked for its model list
only, and only when sending to it was confirmed in the setup screen for the
folder; the configured model names are compared with that list.

With meaning-based search configured and available, the embedding model line
ends with the relevance floor a question runs with, the embedding model it
belongs to (the model of the index, or the configured model before the folder
is indexed), and where it came from: the model table, the setting
search.min_cosine, or the default of a model this build does not know. When
meaning-based search cannot run (no embeddings yet, a model mismatch, or a
model that cannot be checked), the line says why and names no floor.

The report goes to standard output. A warning does not change the status.

Exit status: 0 no check failed, 1 a check failed, 2 usage error, 130 or 143
interrupted.

Flags:
`

// doctorDocument is the --json output of the doctor command. Its keys are a
// contract; see documentVersion.
type doctorDocument struct {
	Version int           `json:"version"`
	Command string        `json:"command"`
	OK      bool          `json:"ok"`
	Checks  []doctorCheck `json:"checks"`
	Error   string        `json:"error"`
}

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint"`
}

const interruptedText = "Interrupted."

func runDoctor(e *cmdEnv, args []string) int {
	c := newReportFlags("doctor")
	doc := doctorDocument{Version: documentVersion, Command: "doctor", Checks: []doctorCheck{}}
	// end writes the document and returns status. failure is the document's
	// error; it is empty exactly when status is 0. A failure of the command
	// itself is also said on standard error. A failed check is not: it is in
	// the report.
	end := func(status int, failure string, say bool) int {
		if say {
			e.say(failure)
		}
		if c.json {
			doc.Error = failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The report could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}

	switch err := c.parse(e, args, doctorHelp); {
	case err == errHelp:
		return exitOK
	case err != nil:
		return end(exitUsage, c.usage(sentence(err.Error())), true)
	}
	switch {
	case c.flags.NArg() > 0:
		c.json = c.json || wantsJSON(c.flags.Args())
		return end(exitUsage, c.usage("doctor takes no argument; give a folder with --folder"), true)
	case c.folderGiven() && strings.TrimSpace(c.folder) == "":
		return end(exitUsage, c.usage("The folder given with --folder is empty"), true)
	case c.workspaceProblem(c.folder) != "":
		return end(exitUsage, c.usage(c.workspaceProblem(c.folder)), true)
	}

	report := doctor.Run(e.ctx, doctor.Options{
		Version:    version,
		ConfigPath: e.configPath,
		CacheBase:  e.cacheBase,
		StateDir:   e.stateDir,
		Workspace:  strings.TrimSpace(c.workspace),
		Folder:     c.folder,
		Getenv:     e.getenv,
		SecretsFor: e.secretsFor,
		PDF:        e.pdf,
		OCR:        e.ocr,
		Probes:     e.probes,
	})
	for _, check := range report.Checks {
		doc.Checks = append(doc.Checks, doctorCheck{
			Name: check.Name, Status: string(check.Status), Detail: check.Detail, Hint: check.Hint,
		})
	}
	doc.OK = report.OK() && !report.Interrupted

	// The checks that finished are reported, also when the run was cut short.
	if !c.json {
		if err := report.WriteText(e.stdout); err != nil {
			e.say("The report could not be written: " + err.Error())
			return exitFailure
		}
	}
	switch {
	case report.Interrupted:
		return end(e.interrupted(), interruptedText, true)
	case !report.OK():
		return end(exitFailure, report.Failure(), false)
	}
	return end(exitOK, "", false)
}
