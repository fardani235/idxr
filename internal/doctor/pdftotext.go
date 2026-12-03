package doctor

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"time"
)

// versionLine is what pdftotext -v prints. The version is held to the
// characters a version has, so nothing else from the program's output is
// ever shown.
var versionLine = regexp.MustCompile(`(?m)^pdftotext version ([0-9][0-9A-Za-z.+~-]{0,31})\s*$`)

// parsePdftotextVersion finds the version in the output of pdftotext -v, or
// returns "".
func parsePdftotextVersion(output string) string {
	if m := versionLine.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

// pdftotextVersion runs program with -v. No file is named and no shell is
// involved; the output is bounded. Some releases exit with a failure status
// after printing the version, so the status is not looked at.
func pdftotextVersion(ctx context.Context, program string) (string, error) {
	cmd := exec.CommandContext(ctx, program, "-v")
	cmd.Env = []string{"LC_ALL=C"}
	out := &head{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second
	ownGroup(cmd)
	err := cmd.Run()
	// A version that was printed counts, also when the program then hung.
	if version := parsePdftotextVersion(string(out.buf)); version != "" {
		return version, nil
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("it did not answer in time")
		}
		return "", ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", errors.New("it could not be run")
	}
	return "", nil
}

// head keeps the first max bytes written to it.
type head struct {
	buf []byte
	max int
}

func (h *head) Write(p []byte) (int, error) {
	if room := h.max - len(h.buf); room > 0 {
		h.buf = append(h.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}
