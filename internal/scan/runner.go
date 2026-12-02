// Package scan runs an external security scanner (JFrog Xray via `jf scan`, Black Duck
// Detect, trivy, grype, ...) on package files and container images, and records results.
package scan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"dnfrepo/internal/store"
)

const maxOutput = 64 << 10 // keep the last 64 KiB; scanners print their summary at the end

// Runner is one configured scanner command. It is nil when scanning is off.
type Runner struct {
	argv    []string
	timeout time.Duration
}

// NewRunner parses cmd into arguments (double quotes group words; there is no shell, so the
// {file} placeholder always arrives as exactly one argument). A blank cmd returns nil.
func NewRunner(cmd string, timeout time.Duration) *Runner {
	argv := splitArgs(cmd)
	if len(argv) == 0 {
		return nil
	}
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	return &Runner{argv: argv, timeout: timeout}
}

func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	in, quoted := false, false
	for _, c := range s {
		switch {
		case c == '"':
			quoted, in = !quoted, true
		case !quoted && (c == ' ' || c == '\t' || c == '\n'):
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(c)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}

// Run scans file: exit 0 is pass, any other exit is fail (findings), and a scanner that
// cannot start or times out is error. Output is stdout and stderr combined.
func (r *Runner) Run(ctx context.Context, file string) (status, output string) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	args := make([]string, len(r.argv))
	for i, a := range r.argv {
		args[i] = strings.ReplaceAll(a, "{file}", file)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	cmd.WaitDelay = 5 * time.Second // don't hang on children that keep the pipes open
	err := cmd.Run()
	out := buf.Bytes()
	if len(out) > maxOutput {
		out = append([]byte("...\n"), out[len(out)-maxOutput:]...)
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return store.ScanError, fmt.Sprintf("%s\nscanner timed out after %s", out, r.timeout)
	case err == nil:
		return store.ScanPass, string(out)
	case errors.As(err, &exit):
		return store.ScanFail, string(out)
	default:
		return store.ScanError, fmt.Sprintf("%s\n%v", out, err)
	}
}
