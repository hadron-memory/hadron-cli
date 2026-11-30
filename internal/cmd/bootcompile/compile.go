// Package bootcompile implements the three boot-prompt compile commands. By
// default they act as the signed-in person; with --as-worker (cli#1872) the
// compile mutation carries this worktree's bound worker session. Authority,
// source selection and output addresses belong to the server.
package bootcompile

import (
	"fmt"
	"io"
	"strings"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
	"github.com/spf13/cobra"
)

type compileDTO struct {
	CompiledNodeRef string `json:"compiledNodeRef"`
	Revision        int    `json:"revision"`
	ContentHash     string `json:"contentHash"`
	PointerSet      bool   `json:"pointerSet"`
	ApprovalIssued  bool   `json:"approvalIssued"`
}

// BatchOptions are the flags of `team worker compile` with no worker
// argument (cli#1463): compile the App's workers in one run.
type BatchOptions struct {
	All   bool     // compile every live worker, not only changed ones
	Only  []string // restrict to these workers (names, ids or URNs)
	Apply bool     // write; without it the run is a dry run
	// SetPointer is nil for the server default (set) and false for
	// --no-set-pointer, exactly as the single-worker compile sends it.
	SetPointer *bool
	// AsWorker (cli#1872) sends the compile mutations through the bound
	// worker session; the batch resolves it before any request.
	AsWorker bool
}

// Batch runs the batch compile.
type Batch func(*cobra.Command, BatchOptions) error

// NewAgent compiles the Agent's source into its system memory.
func NewAgent(f *cmdutil.Factory) *cobra.Command { return newCommand(f, "agent", nil, nil) }

// NewAppAgent compiles an installed Agent's source for an App.
func NewAppAgent(f *cmdutil.Factory) *cobra.Command { return newCommand(f, "app", nil, nil) }

// NewWorker resolves a worker name in the selected App before compiling it.
// With no worker argument it runs batch over the App's workers.
func NewWorker(f *cmdutil.Factory, resolve func(*cobra.Command, string, func(string) error) (string, error), batch Batch) *cobra.Command {
	return newCommand(f, "worker", resolve, batch)
}

func newCommand(f *cmdutil.Factory, kind string, resolve func(*cobra.Command, string, func(string) error) (string, error), batch Batch) *cobra.Command {
	var noSetPointer, all, apply, asWorker bool
	var only []string
	use, example := "compile <agent>", "  hadron agent compile hrn:agent:acme.com:iris"
	target := "Agent's system memory"
	if kind == "app" {
		use = "compile <app> <agent>"
		example = "  hadron app agent compile hrn:app:acme.com:eng-team hrn:agent:acme.com:iris"
		target = "App's install memory for this Agent"
	}
	recipe := ""
	// before is the prerequisite and the steps around a compile, for the Agent and
	// App-Agent pages (cli#1053 slice 1). The worker page keeps its own recipe below.
	before := ""
	switch kind {
	case "agent":
		before = `
BEFORE YOU COMPILE: write the prompt. The source is the node boot:source (role
boot-prompt) in the Agent's system memory; with no source the server refuses
(exit 5). Compile turns that source into a compiled node (boot:compiled), and
that is all it does. Three separate steps:
  1. write the source          hadron node update ... (loc boot:source)
  2. hadron agent compile <agent>
  3. hadron node approve <compiled node>   (a compile alone is not served)

`
	case "app":
		before = `
BEFORE YOU COMPILE: the Agent needs a source prompt: the node boot:source (role
boot-prompt) in its system memory; with none the server refuses (exit 5). This
App's own customisation of the Agent lives in the App's install memory ("hadron
app agent customize" shows it). Compile turns the source the server selects into
a compiled node in that install memory, and that is all it does. Three separate
steps: write the source, run this command, then "hadron node approve <compiled
node>"; a compile alone is not served. The pointer (the setting that names which
compiled node is served as the boot prompt) is set by a compile by default.

`
	}
	if kind == "worker" {
		use = "compile [<worker>]"
		example = `  # Every worker whose sources changed since its last compile: a dry run,
  # then compile, then approve each printed revision after reading it
  hadron team worker compile --app acme.com:eng-team
  hadron team worker compile --app acme.com:eng-team --apply
  hadron team worker compile --app acme.com:eng-team --only Iris,Theo --apply

  # 1. write the worker's source (needs its id: team worker get Iris --json)
  hadron node add --install hrn:app:acme.com:eng-team/hrn:agent:acme.com:backend-engineer \
      --loc boot:workers:<worker-id>:source --role boot-prompt --name "Iris boot" \
      --content "You are {{worker.name}}, the {{worker.role}}. ..."
  # 2. compile it (sets the worker's pointer), then 3. approve what it printed
  hadron team worker compile Iris --app acme.com:eng-team
  hadron node approve hrn:node:acme.com:eng-team-install:boot:workers:<worker-id>:compiled`
		target = "worker's App install memory"
		recipe = `

A WORKER HAS NO SOURCE UNTIL YOU WRITE ONE (exit 5, BOOT_PROMPT_NO_SOURCE).
The server reads it from boot:workers:<worker-id>:source, role boot-prompt, in
the App's install memory for the worker's Agent, and writes the result to
boot:workers:<worker-id>:compiled there. Three separate steps, three effects:
  1. node add --install <app>/<agent> ...   write the source (example below)
  2. team worker compile <worker>           compile; sets the worker's pointer
  3. node approve <compiled node>           approve; only now is it served
A served worker prompt replaces the App's and the Agent's (worker pointer,
else the App install's, else the Agent's): the newest APPROVED revision is
served, so a compile alone changes nothing a worker sees.

WITHOUT A WORKER ARGUMENT the command compiles the App's workers in one run.
By default it picks only the workers whose sources changed since their last
compile: the server marks such a compiled prompt RECOMPILE_AVAILABLE, and a
worker with no compiled prompt yet gets its first compile. Retired workers
are never included. Nothing is written without --apply; the dry run lists
what each worker would get:
  toCompile  a source changed, or no compiled prompt yet
  unchanged  no newer source revision: not compiled (no needless revision)
  unknown    the server could not answer for this worker: not compiled
             (if the staleness read itself fails, every compiled worker is
             unknown with that read's exit code; --all still compiles them)
After --apply each selected worker is compiled once, by id, and lands in
  compiled   with the revision and the node approve line to run after review
  skipped    BOOT_PROMPT_NO_SOURCE or BOOT_PROMPT_TARGET_RETIRED
  failed     any other refusal, with its server code
  unknown    the response was lost (exit 7): one read checks whether a new
             revision landed (outcome landed, not-landed or unknown); the
             compile is never sent twice
--all compiles every live worker, changed or not. --only a,b limits the run to
those workers; a name that is not a live worker in the App is refused before
anything is written. The batch never approves: it prints the approve lines.

Blind spot: a NEW install-memory override at an address the last compile read
from the Agent is not recorded there, so it is not flagged. Use --all after
adding one.

Exit code: 0 when every worker is compiled, unchanged or skipped; otherwise the
highest of 7 for a lost response, 1 for an undecided worker and each failure's
own code.`
	}
	short := "Compile a boot prompt without approving or serving it"
	if kind == "worker" && batch != nil {
		short = "Compile a worker's boot prompt, or every changed one in the App, without approving it"
	}
	pointerHelp := "The pointer is set by default; --no-set-pointer leaves it unchanged."
	if kind == "agent" {
		pointerHelp = "The pointer is the setting that names which compiled node is served as the boot\nprompt (\"hadron agent set-boot-prompt\" sets it by hand). A compile sets it by\ndefault; --no-set-pointer leaves it unchanged."
	}
	refsHelp := "Agent and App references are ids or fully-qualified URNs."
	switch kind {
	case "app":
		pointerHelp = "An App-Agent compile sets the pointer by default (no --no-set-pointer\nflag); with --as-worker the server never sets it, and compiles\nonly when the App-Agent pointer already names the compiled node."
	case "worker":
		refsHelp = `A worker is an id or a fully-qualified worker URN, resolved independently of
ambient scope when acting as yourself, or a name in the selected App (--app,
the configured App context or a binding for this server). A missing, corrupt or
unknown/different-server binding cannot select an App for a name: pass --app
or a fully-qualified worker URN. With --as-worker, the resolved worker's App
must match the binding's App, even for an explicit id or URN.`
	}
	// The Agent and App-Agent pages carry the revised wording (cli#1053 slice 1);
	// the worker page keeps its original text byte for byte.
	actsAs, resultPara := `Acts as you by default: sign in as a manager of the target Agent or App, and
no worker-session header is sent. With --as-worker it sends this worktree's
bound worker session instead, and needs no grant: the server compiles where that
session may write the memory that holds the compiled node, as a new unapproved
revision of a compiled node that already exists. It never creates the node,
never sets or moves a pointer (pointerSet is false whatever --no-set-pointer
says) and never provisions an organisation grant (BOOT_PROMPT_GRANT_REQUIRED).
A session that may not write that memory, or whose compile would create the
node or change a pointer, is refused BOOT_PROMPT_COMPILE_NOT_PERMITTED.
--as-worker never falls back to you: without a usable binding for this server
and App it refuses (exit 2) without sending a mutation. App/worker identity
reads may be needed first. An unreadable target App is refused exactly like a
missing App; credential and transport errors keep their normal exits. The CLI
checks none of this; the server's refusals print with their codes (exit 8).
Compile does not sign: where an organisation has switched on signing of
compiled boot prompts (its own setting, not the passkey switch), a person still
signs each compiled prompt.
`, `Compile does not approve or serve a prompt. The result reports the compiled
node, revision, content hash, whether the pointer was set and approvalIssued
(false). It does not report the revision's approval status: use node get.`
	if kind != "worker" {
		actsAs = `Acts as you by default: sign in as a manager of the target Agent or App, and
no worker-session header is sent.

--as-worker sends this worktree's bound worker session instead of acting as
you, and needs no grant: the server compiles where that session may write the
memory that holds the compiled node, as a new unapproved revision of a compiled
node that already exists. It never creates the node, never sets or moves a
pointer (pointerSet is false whatever --no-set-pointer says) and never
provisions an organisation grant (BOOT_PROMPT_GRANT_REQUIRED). A session that
may not write that memory, or whose compile would create the node or change a
pointer, is refused BOOT_PROMPT_COMPILE_NOT_PERMITTED.
--as-worker never falls back to you: without a usable binding for this server
and App it refuses (exit 2) without sending a mutation. App/worker identity
reads may be needed first. An unreadable target App is refused exactly like a
missing App; credential and transport errors keep their normal exits. The CLI
checks none of this; the server's refusals print with their codes (exit 8).
Compile does not sign: where an organisation has switched on signing of
compiled boot prompts (its own setting, not the passkey switch), a person still
signs each compiled prompt.
`
		resultPara = `Compile does not approve or serve a prompt. The result reports the compiled
node, revision, content hash, whether the pointer was set and approvalIssued
(always false here: compile never approves). It does not report the revision's
approval status: use node get.`
	}
	cmd := &cobra.Command{
		Use: use, Short: short,
		Long: fmt.Sprintf(`Compile the server-selected source boot prompt into the
%s.

Each successful compile writes a revision, even if the text is unchanged.
Sources and output addresses are chosen by the server, not by flags.
%s%s

%s%s

%s

Exit codes: 2 for malformed or disallowed include/input; 4 for an unavailable
include (missing and unreadable have one answer); 5 for a retired target,
missing or invalid source, unavailable include revision or conflict; 8 for
permission or grant refusals. A lost response is exit 7, naming its cause:
check the compiled node with node get before compiling again. The command
sends the mutation once and never retries it.%s`, target, before, pointerHelp, actsAs, refsHelp, resultPara, recipe),
		Example: example, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if kind == "worker" && batch != nil {
				// Changed, not len: `--only=` parses to an empty slice, and a
				// dropped filter would compile the whole App.
				onlySet := cmd.Flags().Changed("only")
				batchFlags := all || apply || onlySet
				if len(args) == 1 && batchFlags {
					return exitcode.Newf(exitcode.Usage, "--all, --only and --apply compile the App's workers in one run; pass no worker argument with them")
				}
				if len(args) == 0 {
					opts := BatchOptions{All: all, Apply: apply}
					for _, name := range only {
						if name = strings.TrimSpace(name); name != "" {
							opts.Only = append(opts.Only, name)
						}
					}
					if onlySet && len(opts.Only) == 0 {
						return exitcode.Newf(exitcode.Usage, "--only needs at least one worker")
					}
					if noSetPointer {
						v := false
						opts.SetPointer = &v
					}
					opts.AsWorker = asWorker
					return batch(cmd, opts)
				}
			}
			for _, arg := range args {
				if strings.TrimSpace(arg) == "" {
					return exitcode.Newf(exitcode.Usage, "the target reference is empty")
				}
			}
			var setPointer *bool
			if noSetPointer {
				v := false
				setPointer = &v
			}
			// --as-worker resolves its session before any request, so a refusal
			// sends nothing (cli#1872).
			var mutCtx cmdutil.WorkerWriteContext
			if asWorker {
				// `app agent compile` names its App positionally: the binding
				// must be for that App too (cli#1887).
				var targetApps []string
				if kind == "app" {
					appRef, e := cmdutil.CanonicalAppRef("<app>", args[0])
					if e != nil {
						return e
					}
					targetApps = append(targetApps, appRef)
				}
				m, err := f.ResolveWorkerWrite(cmd.Context(), targetApps...)
				if err != nil {
					return err
				}
				mutCtx = m
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// Only the compile mutation carries the session; reads (the worker
			// name resolution above) keep the person's context.
			sendCtx := cmd.Context()
			send := func() error {
				if mutCtx == nil {
					return nil
				}
				c, e := mutCtx(cmd.Context())
				sendCtx = c
				return e
			}
			var result *gen.BootCompileResult
			switch kind {
			case "agent":
				if e := send(); e != nil {
					return e
				}
				r, e := gen.CompileAgentBootPrompt(sendCtx, client, args[0], setPointer)
				err = e
				if e == nil && r.CompileAgentBootPrompt != nil {
					result = &r.CompileAgentBootPrompt.BootCompileResult
				}
			case "app":
				appRef, e := cmdutil.CanonicalAppRef("<app>", args[0])
				if e != nil {
					return e
				}
				if e := send(); e != nil {
					return e
				}
				r, e := gen.CompileAppAgentBootPrompt(sendCtx, client, appRef, args[1])
				err = e
				if e == nil && r.CompileAppAgentBootPrompt != nil {
					result = &r.CompileAppAgentBootPrompt.BootCompileResult
				}
			case "worker":
				workerRef, e := resolve(cmd, args[0], func(targetApp string) error {
					if mutCtx == nil {
						return nil
					}
					// Ignore the returned write context here: all resolution
					// reads keep the caller's ordinary context.
					_, err := mutCtx(cmd.Context(), targetApp)
					return err
				})
				if e != nil {
					return e
				}
				if e := send(); e != nil {
					return e
				}
				r, e := gen.CompileWorkerBootPrompt(sendCtx, client, workerRef, setPointer)
				err = e
				if e == nil && r.CompileWorkerBootPrompt != nil {
					result = &r.CompileWorkerBootPrompt.BootCompileResult
				}
			}
			if err != nil {
				return compileError(err)
			}
			if result == nil || result.Node == nil || result.Node.Urn == "" {
				return exitcode.Newf(exitcode.Error, "server returned no compiled boot prompt; check with node get before compiling again")
			}
			if result.RevNo < 1 {
				return exitcode.Newf(exitcode.Error, "server returned an invalid revision number %d for the compiled boot prompt; check with node get before compiling again", result.RevNo)
			}
			dto := compileDTO{result.Node.Urn, result.RevNo, result.ContentHash, result.PointerSet, result.ApprovalIssued}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				pointer := "unchanged"
				if dto.PointerSet {
					pointer = "set"
				}
				who := ""
				if asWorker {
					who = " as the bound worker"
				}
				_, err := fmt.Fprintf(w, "compiled%s %s revision %d; pointer %s.\nA compile issues no approval: read the revision's approval status with node get.\n", who, dto.CompiledNodeRef, dto.Revision, pointer)
				return err
			})
		},
	}
	if kind == "worker" && batch != nil {
		cmd.Args = cobra.MaximumNArgs(1)
		cmd.Flags().BoolVar(&all, "all", false, "with no worker: compile every live worker, not only those whose sources changed")
		cmd.Flags().StringSliceVar(&only, "only", nil, "with no worker: compile only these workers (comma-separated names, ids or URNs)")
		cmd.Flags().BoolVar(&apply, "apply", false, "with no worker: compile (without it the batch is a dry run)")
	}
	cmd.Flags().BoolVar(&asWorker, "as-worker", false, cmdutil.AsWorkerCompileFlagUsage)
	if kind == "app" {
		cmd.Args = cobra.ExactArgs(2)
	} else {
		cmd.Flags().BoolVar(&noSetPointer, "no-set-pointer", false, "compile without changing the boot-prompt pointer")
	}
	return cmd
}

func compileError(err error) error {
	mapped := api.MapError(err)
	if api.HasErrorCode(err, "CONFLICT") {
		return exitcode.Newf(exitcode.Conflict, "the compile conflicted with another change; check the compiled node with node get before compiling again")
	}
	if exitcode.FromError(mapped) == exitcode.Unavailable {
		// cli#1157: name the cause class (fixed phrases and a status number,
		// never the server's body) and keep the one recovery: check, don't retry.
		cause, ok := api.TransportCause(err)
		if !ok {
			cause = "the server reported the service unavailable"
		}
		return exitcode.Newf(exitcode.Unavailable, "the outcome is unknown (%s); check the compiled node with node get before compiling again", cause)
	}
	return mapped
}
