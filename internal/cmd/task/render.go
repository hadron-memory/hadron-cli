package task

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	urnlib "github.com/hadron-memory/urn-lib-go"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

type renderTaskDTO struct {
	Rendered string `json:"rendered"`
}

// warnConflictingMemory says on stderr that -m was ignored because a qualified
// reference names a different memory (cli#2417 F1). It is best effort: a failed
// stderr write is dropped so the render's output and exit code stay as they are.
//
// Memories compare as their colon-joined atoms, so the legacy "::" and flat
// spellings of one memory agree, and a compound App memory
// (<org>::<agent>:app-mem:<slug>) or a legacy handle owner (@user::<slug>) keep
// their full identity. It stays silent whenever either side has no memory name
// to compare: a bare loc, a node ID, a reference that does not parse, and a -m
// that is not a name (a memory ID, say). Only a provable conflict warns.
func warnConflictingMemory(errOut io.Writer, memory, ref string) {
	memory, ref = strings.TrimSpace(memory), strings.TrimSpace(ref)
	if memory == "" || !cmdutil.IsQualifiedNodeRef(ref) {
		return
	}
	want, ok := memoryAtoms(memory, false)
	if !ok {
		return
	}
	parts, err := urnlib.SplitNodeUrn(ref)
	if err != nil {
		return
	}
	got, ok := memoryAtoms(parts.MemoryURN, true)
	if !ok || got == want {
		return
	}
	_, _ = fmt.Fprintf(errOut, "warning: -m %s ignored: %s names its own memory (%s)\n",
		output.SafeCell(memory), output.SafeCell(ref), output.SafeCell(memoryDisplay(parts.MemoryURN)))
}

// memoryAtoms normalizes a memory name to its colon-joined atoms; ok is false
// unless it names a memory. A name the URN parser already extracted from a node
// reference (fromParser) is trusted for its shape and only its atoms are
// checked; a -m value must itself have a supported shape: a legacy "::" form the
// node-URN parser accepts, <root>:<slug>, or <root>:<agent>:app-mem:<slug>.
func memoryAtoms(memory string, fromParser bool) (string, bool) {
	body := memory
	lower := strings.ToLower(memory)
	for _, prefix := range []string{"hrn:memory:", "urn:memory:", "hrn:mem:", "urn:mem:"} {
		if strings.HasPrefix(lower, prefix) {
			body = memory[len(prefix):]
			break
		}
	}
	// Any other scheme (hrn:node:…, hrn:action:…) names something that is not a memory.
	if body == memory && urnlib.HasSchemePrefix(memory) {
		return "", false
	}
	// A -m written as a memory URN must parse as one.
	if !fromParser && body != memory {
		if u, err := urnlib.ParseUrn(memory); err != nil || u.Type != "memory" {
			return "", false
		}
	}
	atoms := strings.Split(strings.ReplaceAll(body, "::", ":"), ":")
	if !fromParser {
		if strings.Contains(body, "::") {
			// Legacy spellings (compound, nested, handle-owned): the parser decides.
			parts, err := urnlib.SplitNodeUrn("hrn:node:" + body + "::probe")
			if err != nil || parts.MemoryURN != strings.Join(atoms, ":") {
				return "", false
			}
		} else if len(atoms) != 2 && (len(atoms) != 4 || atoms[2] != "app-mem") {
			return "", false
		}
	}
	for i, atom := range atoms {
		// A legacy handle owner (@user) is the one atom that carries an "@".
		if i == 0 {
			atom = strings.TrimPrefix(atom, "@")
		}
		if urnlib.ValidateAtomShape(memory, atom) != nil {
			return "", false
		}
	}
	return strings.Join(atoms, ":"), true
}

// memoryDisplay spells the reference's memory: the flat hrn:mem: URN for an
// ordinary <root>:<slug>, and the lossless legacy <root>::<rest> for a compound
// or handle-owned one, which a flat URN cannot carry.
func memoryDisplay(memoryURN string) string {
	if root, slug, ok := cmdutil.MemoryParts(memoryURN); ok {
		return cmdutil.CanonicalMemoryRef(root + ":" + slug)
	}
	root, rest, _ := strings.Cut(memoryURN, ":")
	return root + "::" + rest
}

func newCmdRender(f *cmdutil.Factory) *cobra.Command {
	var memory, argsText string
	cmd := &cobra.Command{
		Use:   "render <node-ref> | <loc> -m <memory>",
		Short: "Print a node's prompt with its arguments filled in (no execution, no run row)",
		Long: `Render a node with the server's renderRunNode Query. Pass a node ID or
fully-qualified node URN, or a bare loc with -m/--memory. The server owns
admission, argument substitution, dependency access and assembly.

A qualified reference supplies its own memory; -m composes only a bare loc. A -m
naming a different memory than the reference's own is ignored, with a one-line
best-effort warning on stderr. It is given only when a memory name can be read from
both the -m value and the reference and the names differ (a memory ID, or any other
value, gets no warning); stdout, --json and the exit code are unchanged.

--args accepts one JSON object inline or from @file; omitted arguments remain
omitted, while an explicit {} is sent as an empty object. Invalid arguments
refuse before any request.

Human stdout is the returned string verbatim, without a label or added newline.
--json returns {"rendered":"…"}. An empty string is a successful result.

task render calls only the renderRunNode Query. It runs no model, creates no
run row and records no action-run, but the server still records the content
reads, including actually inlined dependencies. Compare task run: without --app
it calls the runTask mutation and also records an action-run; with --app it
executes. App context never enables execution in task render. There is no retry
or fallback to task run, and a render is not a promise about a
later execution's prompt.`,
		Example: `  hadron task render hrn:node:acme.com:kb:tasks:brief
  hadron task render tasks:brief -m acme.com:kb --args '{"topic":"release"}'
  hadron task render tasks:brief -m acme.com:kb --args @args.json --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, positional []string) error {
			var argsObject *json.RawMessage
			if cmd.Flags().Changed("args") {
				raw := []byte(argsText)
				if path, ok := strings.CutPrefix(argsText, "@"); ok {
					var err error
					raw, err = os.ReadFile(path)
					if err != nil {
						return exitcode.Newf(exitcode.Usage, "--args: cannot read file: %v", err)
					}
				}
				var object map[string]json.RawMessage
				if err := json.Unmarshal(raw, &object); err != nil || object == nil {
					return exitcode.Newf(exitcode.Usage, "--args must be one JSON object, inline or @file")
				}
				value := json.RawMessage(raw)
				argsObject = &value
			}
			// Compose references without a lookup/read filter: renderRunNode itself
			// resolves and admits the caller's reference.
			refMemory := memory
			if cmdutil.IsQualifiedNodeRef(positional[0]) {
				refMemory = ""
			}
			ref, err := cmdutil.BatchNodeRef(refMemory, positional[0])
			if err != nil {
				return err
			}
			warnConflictingMemory(f.IOStreams.ErrOut, memory, positional[0])
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.RenderRunNode(cmd.Context(), client, ref, argsObject)
			if err != nil {
				return api.MapError(err)
			}
			// The server declares renderRunNode String!, so an absent or null field
			// is a broken reply, not an empty render. Refuse it: no retry and no
			// fallback (a render records a read, cor:dmo:080:02), and nothing is
			// printed. A valid "" is a success (cli#2268).
			if resp == nil || resp.RenderRunNode == nil {
				return exitcode.Newf(exitcode.Error, "the server's reply had no renderRunNode (missing or null), so nothing was rendered")
			}
			dto := renderTaskDTO{Rendered: *resp.RenderRunNode}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				_, err := io.WriteString(w, dto.Rendered)
				return err
			})
		},
	}
	cmd.Flags().StringVarP(&memory, "memory", "m", "", "memory to compose a bare node loc against")
	cmd.Flags().StringVar(&argsText, "args", "", "one JSON object, inline or @file (omitted unless explicitly given)")
	return cmd
}
