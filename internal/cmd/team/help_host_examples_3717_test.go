package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
)

// helpYAMLBlock extracts the indented YAML example that follows the line
// containing marker in a help text (or, when that sentence wraps, the first
// later line ending with a colon): blank lines after it are skipped,
// then lines are taken while they keep at least the first line's indent, up to
// a blank line. The block is returned dedented. It fails the test when the
// marker or the block is missing, so a reworded help text cannot make the pin
// pass vacuously.
func helpYAMLBlock(t *testing.T, help, marker string) string {
	t.Helper()
	lines := strings.Split(help, "\n")
	start := -1
	for i, l := range lines {
		if strings.Contains(l, marker) {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("help text has no line containing %q", marker)
	}
	// The introducing sentence may wrap: the example starts after the first
	// line, from the marker's on, that ends with a colon.
	for start-1 < len(lines) && !strings.HasSuffix(strings.TrimSpace(lines[start-1]), ":") {
		start++
	}
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start >= len(lines) {
		t.Fatalf("no example follows %q", marker)
	}
	indent := len(lines[start]) - len(strings.TrimLeft(lines[start], " "))
	if indent == 0 {
		t.Fatalf("the line after %q is not an indented example: %q", marker, lines[start])
	}
	prefix := strings.Repeat(" ", indent)
	var block []string
	for _, l := range lines[start:] {
		if strings.TrimSpace(l) == "" || !strings.HasPrefix(l, prefix) {
			break
		}
		block = append(block, strings.TrimPrefix(l, prefix))
	}
	return strings.Join(block, "\n") + "\n"
}

// loadHelpExample writes an extracted example to a temporary host.yaml and
// loads it with the same loader the commands use.
func loadHelpExample(t *testing.T, yaml string) *hostpoller.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "host.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := hostpoller.LoadConfig(path)
	if err != nil {
		t.Fatalf("the help's example is refused by the host-config loader:\n%s\nerror: %v", yaml, err)
	}
	if len(cfg.Warnings) != 0 {
		t.Fatalf("the help's example loads with warnings %q:\n%s", cfg.Warnings, yaml)
	}
	return cfg
}

// cli#3717: "team health sweep --help" promises "the smallest file that
// loads"; the example it prints must load (it showed the removed exec-path
// "launch: [claude]", which the loader refuses since cli#2914).
func TestHealthSweepHelpSmallestFileLoads3717(t *testing.T) {
	group := newCmdTeamHealth(&cmdutil.Factory{})
	sweep, _, err := group.Find([]string{"sweep"})
	if err != nil || sweep == nil || sweep.Name() != "sweep" {
		t.Fatalf("no sweep subcommand: %v", err)
	}
	yaml := helpYAMLBlock(t, sweep.Long, "The smallest file that loads")
	cfg := loadHelpExample(t, yaml)
	if len(cfg.Workers) != 1 {
		t.Fatalf("the smallest example should name one worker, got %d", len(cfg.Workers))
	}
}

// cli#3717 gate: the other help texts that print a host file are checked too.
// "team host run --help" prints a quickstart file and the full shape.
func TestHostRunHelpExamplesLoad3717(t *testing.T) {
	long := newCmdTeamHostRun(&cmdutil.Factory{}).Long
	for _, marker := range []string{"3. Write host.yaml", "The configuration (YAML):"} {
		t.Run(marker, func(t *testing.T) {
			loadHelpExample(t, helpYAMLBlock(t, long, marker))
		})
	}
}
