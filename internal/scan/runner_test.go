package scan

import (
	"context"
	"strings"
	"testing"
	"time"

	"dnfrepo/internal/store"
)

func TestRunnerStatuses(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		cmd, want, out string
	}{
		{`sh -c "echo scanned $0" {file}`, store.ScanPass, "scanned /x/a.rpm"},
		{`sh -c "echo CVE-2026-1 >&2; exit 3" {file}`, store.ScanFail, "CVE-2026-1"},
		{`/no/such/scanner {file}`, store.ScanError, "no such file"},
		{`sleep 5`, store.ScanError, "timed out"},
	} {
		r := NewRunner(c.cmd, 200*time.Millisecond)
		st, out := r.Run(ctx, "/x/a.rpm")
		if st != c.want || !strings.Contains(out, c.out) {
			t.Errorf("%s: %s %q", c.cmd, st, out)
		}
	}
}

func TestRunnerNeverUsesAShellForTheFile(t *testing.T) {
	// a filename with shell syntax reaches the scanner as one literal argument
	r := NewRunner(`printf %s {file}`, time.Second)
	st, out := r.Run(context.Background(), "a;b $(x).rpm")
	if st != store.ScanPass || out != "a;b $(x).rpm" {
		t.Fatalf("%s %q", st, out)
	}
}

func TestRunnerKeepsTheTailOfLongOutput(t *testing.T) {
	r := NewRunner(`sh -c "head -c 200000 /dev/zero | tr '\\0' x; echo END"`, time.Second)
	_, out := r.Run(context.Background(), "f")
	if len(out) > maxOutput+100 || !strings.HasSuffix(strings.TrimSpace(out), "END") {
		t.Fatalf("len %d, tail %q", len(out), out[len(out)-10:])
	}
}

func TestNilRunnerIsOff(t *testing.T) {
	if NewRunner("  ", time.Second) != nil {
		t.Fatal("blank command should disable scanning")
	}
}
