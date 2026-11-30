package agent

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// cli#3263 — `agent tasks lint`, a thin wrapper over hadron-server#5170's agentTaskLint read. The CLI computes no
// finding: severity, rule id, task URNs, quote and message are the server's, rendered as given and in its order. It
// resolves nothing either (a dead link's target is never looked up, titled or glossed: the server words a link into a
// memory the caller cannot read exactly like a link to a missing node, and so does the CLI). It owns the layout and
// the exit code only.

// taskLintFindingDTO is one finding, the server's fields unchanged (severity as its enum, ERROR/WARNING/INFO).
type taskLintFindingDTO struct {
	Severity string   `json:"severity"`
	Rule     string   `json:"rule"`
	TaskUrns []string `json:"taskUrns"`
	Quote    *string  `json:"quote"`
	Message  string   `json:"message"`
}

// taskLintReportDTO is the --json contract: the server's report field for field.
type taskLintReportDTO struct {
	TaskCount  int                  `json:"taskCount"`
	ErrorCount int                  `json:"errorCount"`
	Findings   []taskLintFindingDTO `json:"findings"`
}

// hasError is the exit rule: the run has an ERROR finding. It fails closed, so a run whose errorCount and rows
// disagree is never read as clean.
func (r taskLintReportDTO) hasError() bool {
	if r.ErrorCount > 0 {
		return true
	}
	for _, f := range r.Findings {
		if f.Severity == string(gen.RoleTaskLintSeverityError) {
			return true
		}
	}
	return false
}

func newCmdAgentTasksLint(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "lint <agentRef>",
		Short: "Check the Agent's tasks as a set: duplicates, dead links, orphans, structure",
		Long: `Check the tasks the Agent's workers see as one set and report what needs
attention: two tasks under one trigger, near-duplicate abstracts, links that do
not resolve, runnable tasks no index lists, index entries that are not tasks,
export name collisions and template structure. The set is the one "hadron agent
tasks list" shows, read with your access: a task you cannot read is never named.

The server runs the checks. The CLI prints its findings as given, in its order:
each finding's severity (ERROR, WARNING or INFO), its rule id (stable, so a
script may match on it), the task URN(s) involved, the quoted text or edge when
there is one, and one line saying what to do. A link the server cannot follow
is reported the same way whether its target is missing or in a memory you
cannot read; the CLI looks nothing up. The lint only reports: it changes and
blocks nothing.

The first line gives the server's counts: "tasks: N, findings: N, errors: N".
--json is the server's report: {taskCount, errorCount, findings:[{severity,
rule, taskUrns, quote, message}]}, findings [] when there are none and quote
null when a finding has no text.

Exit codes: exit 0 when the run has no ERROR finding (warnings and info notes
still print), exit 5 when it has at least one, in text and --json alike. An
unknown Agent and one you cannot read are both not found (exit 4). An Agent
with more tasks than the server lints at once is refused with the server's
message (exit 2). An answer that carries no lint report is exit 1 with nothing
printed: it is never read as a clean run.

Leading and trailing whitespace around <agentRef> are dropped before it is sent, as
"hadron agent tasks list" does; an empty or blank reference is refused with
exit 2 and nothing is sent.

--deep (the model-assisted run) is not available yet: the server offers only
the default run. The flag is refused in every form, --deep=false included, with
exit 2 and nothing sent; it never falls back to the default run.

Needs a server at 0.71.0 or later; an older server refuses the call (exit 2).`,
		Example: `  hadron agent tasks lint hrn:agent:acme.com:support-bot
  hadron agent tasks lint hrn:agent:acme.com:support-bot --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Any use of --deep is refused, --deep=false included: the guard is on the flag being given, not its
			// value, so the flag has no binding (cli#3441).
			if cmd.Flags().Changed("deep") {
				return exitcode.Newf(exitcode.Usage, "--deep is not available: the server offers only the default lint run; nothing was sent")
			}
			// Trimmed as `agent tasks list` trims its ref (the help says so); a blank one sends nothing.
			ref := strings.TrimSpace(args[0])
			if ref == "" {
				return exitcode.Newf(exitcode.Usage, "the agent reference is empty")
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.AgentTaskLint(cmd.Context(), client, ref)
			if err != nil {
				// The server's code rides the --json error envelope (serverCode), so a script tells
				// ROLE_TASK_LINT_TOO_LARGE from the --deep refusal, which share exit 2.
				return api.MapErrorKeepingCode(err)
			}
			if resp == nil || resp.AgentTaskLint == nil {
				return exitcode.Newf(exitcode.Error, "the server answered without a lint report; no clean result can be reported")
			}
			r := resp.AgentTaskLint
			dto := taskLintReportDTO{TaskCount: r.TaskCount, ErrorCount: r.ErrorCount, Findings: []taskLintFindingDTO{}}
			for _, fd := range r.Findings {
				urns := []string{}
				urns = append(urns, fd.TaskUrns...)
				dto.Findings = append(dto.Findings, taskLintFindingDTO{
					Severity: string(fd.Severity),
					Rule:     fd.Rule,
					TaskUrns: urns,
					Quote:    fd.Quote,
					Message:  fd.Message,
				})
			}
			if err := output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				return writeTaskLint(w, dto)
			}); err != nil {
				return err
			}
			if dto.hasError() {
				return exitcode.Silent(exitcode.Conflict)
			}
			return nil
		},
	}
	cmd.Flags().Bool("deep", false, "the model-assisted run: not available yet, refused in every form (--deep=false too) with exit 2, nothing sent")
	return cmd
}

// writeTaskLint is the text layout: the counts, then per finding a head line (severity, rule, URNs) and indented lines
// for the quote (when there is one) and the message. Every server string is printed as one neutralised line.
func writeTaskLint(w io.Writer, r taskLintReportDTO) error {
	if _, err := fmt.Fprintf(w, "tasks: %d, findings: %d, errors: %d\n", r.TaskCount, len(r.Findings), r.ErrorCount); err != nil {
		return err
	}
	for _, f := range r.Findings {
		head := []string{output.SanitizeLine(f.Severity), output.SanitizeLine(f.Rule)}
		for _, u := range f.TaskUrns {
			head = append(head, output.SanitizeLine(u))
		}
		if _, err := fmt.Fprintln(w, strings.Join(head, " ")); err != nil {
			return err
		}
		if f.Quote != nil {
			if _, err := fmt.Fprintf(w, "  %s\n", output.SanitizeLine(*f.Quote)); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "  %s\n", output.SanitizeLine(f.Message)); err != nil {
			return err
		}
	}
	return nil
}
