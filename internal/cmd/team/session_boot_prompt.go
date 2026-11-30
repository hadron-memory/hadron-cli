package team

import (
	"fmt"
	"io"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/bootpreview"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// hadron-cli#3341 (Part C of hadron-server#5531): `team session boot-prompt` prints the boot prompt of the worker
// bound in this worktree, with no name or URN to know. It is what the worker's NEXT bind would be served now
// (cor:agt:040:10, the read `worker get` makes), never the session's bind-time revision: a newly approved revision
// must reach a worker that recovers after a reset (Victor's condition A). A bind that would be refused prints the
// typed code and exits 5, never a fallback text (condition B).
//
// READ-ONLY and header-free, as `session recover` is: no X-Hadron-Session, so no heartbeat and nothing recorded.

// bootPromptCommand is the command line the recovery prompt and `session recover` name.
const bootPromptCommand = "hadron team session boot-prompt"

// sessionBootPromptDTO is the stable --json shape of `team session boot-prompt`.
type sessionBootPromptDTO struct {
	Worker      bootPromptWorkerDTO   `json:"worker"`
	NextBind    bootPromptNextDTO     `json:"nextBind"`
	SessionBind *bootPromptSessionDTO `json:"sessionBind"`
	// SessionBindUnavailable is true when the session's bind-time record could not be read; sessionBind is then null
	// because the read failed, not because there was none.
	SessionBindUnavailable bool `json:"sessionBindUnavailable"`
	// SessionBindUnavailableReason says why (hadron-cli#3346 D4): "read-failed", "ambiguous" (the history holds
	// more or less than one record, or its count disagrees with its items) or "not-bind"; null when it was read.
	SessionBindUnavailableReason *string `json:"sessionBindUnavailableReason"`
	Prompt                       *string `json:"prompt"`
}

// The reasons a session's bind record is unavailable (sessionBindUnavailableReason).
const (
	sessionBindReadFailed = "read-failed"
	sessionBindAmbiguous  = "ambiguous"
	sessionBindNotBind    = "not-bind"
)

type bootPromptWorkerDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// bootPromptNextDTO is what the next bind would be served now: a level, compiled node and revision, or the typed
// refusal. Exactly one of revision and refusal is set.
type bootPromptNextDTO struct {
	PointerLevel   *string `json:"pointerLevel"`
	CompiledNodeID *string `json:"compiledNodeId"`
	Revision       *int    `json:"revision"`
	Refusal        *string `json:"refusal"`
}

// bootPromptSessionDTO is the revision this session was served at its bind (cor:agt:040:03), a record only.
type bootPromptSessionDTO struct {
	SessionID      string `json:"sessionId"`
	PointerLevel   string `json:"pointerLevel"`
	CompiledNodeID string `json:"compiledNodeId"`
	Revision       int    `json:"revision"`
}

func newCmdSessionBootPrompt(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "boot-prompt",
		Short: "Print the boot prompt of the worker bound in this worktree, as its next bind would get it",
		Long: `Print your boot prompt: the rendered boot prompt of the worker bound in this
worktree, with no name or URN to give. Read it in full after a context reset;
it is your instructions.

It is what the worker's NEXT bind would be served now, read for the session
bound here, not the revision this session was served when it was bound: a
revision approved since then is the one printed. The first line names the level,
compiled node and revision. When this session was bound on another revision, a
second line says so. The text follows after a blank line, as served, ending
in exactly one newline (one is added, or extra trailing ones are dropped).

When a bind would be refused (BOOT_PROMPT_NOT_SET, BOOT_PROMPT_TARGET_DELETED,
BOOT_PROMPT_NOT_APPROVED, BOOT_PROMPT_NOT_SIGNED, or another typed refusal), it
prints that code and exits 5, even when the server shows you no worker. No
other text is printed in its place, not even the revision this session was bound
on.

The session must still be open on the server: an ended session, or one with no
worker, has no boot prompt to read and prints no prompt text (under --json, the
failure envelope, with the server's code, goes to stdout).

READ-ONLY. It sends no session identity header, so it records no heartbeat and
nothing is recorded as served. It needs a worker binding; without one it exits
2 and names ` + "`team session start`" + `.

--json prints {"worker":{id,name},"nextBind":{pointerLevel,compiledNodeId,
revision,refusal},"sessionBind":{sessionId,pointerLevel,compiledNodeId,revision}
or null,"sessionBindUnavailable","sessionBindUnavailableReason","prompt"}.
revision and refusal are never both set; prompt is null on a refusal.
sessionBind is null when this session has no bind record, or when it could not
be read: sessionBindUnavailable is then true, and sessionBindUnavailableReason
says why: "read-failed" (the read itself failed), "ambiguous" (the history is
not exactly one record: none-with-items, several, a count that disagrees with
its items, or a null item), "not-bind" (the one record is not the session's
bind). The reason is null otherwise.

Exits: 2 no binding; 4 the server knows no such session of yours, or does not
show you the prompt; 5 the next bind would be refused (the code is printed);
7 the server could not be reached or answered nothing; 14 the bound session has
ended (SESSION_ENDED); 16 the bound session has no worker
(SESSION_NOT_WORKER_BOUND).`,
		Example: `  hadron team session boot-prompt
  hadron team session boot-prompt --json | jq -r .nextBind.revision`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSessionBootPrompt(cmd, f)
		},
	}
}

func runSessionBootPrompt(cmd *cobra.Command, f *cmdutil.Factory) error {
	ctx := cmd.Context()
	b, _, err := readBinding(ctx)
	if err != nil {
		return err
	}
	if b == nil || b.SessionID == "" || b.WorkerID == "" {
		return exitcode.Newf(exitcode.Usage, "`session boot-prompt` reads the bound worker, and this worktree has no worker session binding — `hadron team session start --as <name>` binds it")
	}
	if err := checkBindingServer(f, b); err != nil {
		return err
	}
	client, err := f.GraphQLClient()
	if err != nil {
		return err
	}
	resp, err := gen.SessionBootPrompt(ctx, client, b.SessionID, b.WorkerID)
	if err != nil {
		return mapSessionBootPromptError(err, b.SessionID, b.WorkerName)
	}
	if resp == nil || resp.SessionBootPrompt == nil {
		return exitcode.Newf(exitcode.Unavailable, "the server answered without the boot prompt of session %s", output.SafeCell(b.SessionID))
	}
	// The decision is read BEFORE the worker (hadron-cli#3372 G3, #3366 E12): sessionBootPrompt and worker(ref:) are
	// separate fields with separate read gates. A refusal in the first is an answer the server chose to give this
	// caller, so a worker the credential is not shown must not swallow its code (exit 4 instead of 5). The worker is
	// only needed for the text and the name; the binding already holds both ids.
	preview := bootpreview.Project(resp.SessionBootPrompt, "WORKER", nil)
	w := resp.Worker
	worker := bootPromptWorkerDTO{ID: b.WorkerID, Name: b.WorkerName}
	if w != nil {
		worker = bootPromptWorkerDTO{ID: w.Id, Name: w.Name}
	} else if preview.BootPromptRefusal == nil {
		return exitcode.Newf(exitcode.NotFound, "the server does not return worker %s for this credential", output.SafeCell(b.WorkerID))
	}
	dto := sessionBootPromptDTO{
		Worker: worker,
		NextBind: bootPromptNextDTO{PointerLevel: preview.PointerLevel, CompiledNodeID: preview.CompiledNodeID,
			Revision: preview.ServedRevSeq, Refusal: preview.BootPromptRefusal},
	}
	if dto.NextBind.Revision == nil && dto.NextBind.Refusal == nil {
		// Neither a revision nor a refusal the CLI can name: never guess one.
		return exitcode.Newf(exitcode.Unavailable, "the server's answer names neither the revision a bind would be served nor a refusal")
	}
	if dto.NextBind.Revision != nil {
		if w == nil || w.Prompt == nil {
			// The session read answers on the caller's own session; the text sits behind the worker read gate.
			return exitcode.Newf(exitcode.NotFound, "the next bind of %s would be served revision %d, but the server does not show its text to this credential", output.SafeCell(worker.Name), *dto.NextBind.Revision)
		}
		dto.Prompt = w.Prompt
	}
	var unavailable string
	dto.SessionBind, unavailable = readSessionBind(cmd, client, b.SessionID)
	if unavailable != "" {
		dto.SessionBindUnavailable, dto.SessionBindUnavailableReason = true, &unavailable
	}

	if err := output.Write(f.IOStreams, f.JSON, dto, func(out io.Writer) error {
		if _, err := fmt.Fprintf(out, "boot prompt: %s\n", preview.Label()); err != nil {
			return err
		}
		if line := sessionBindLine(dto); line != "" {
			if _, err := fmt.Fprintln(out, line); err != nil {
				return err
			}
		}
		if dto.Prompt == nil {
			return nil
		}
		// Exactly one final newline (hadron-cli#3346 D6; #3358 blind F3): none is added to, extra ones are trimmed.
		text := strings.TrimRight(*dto.Prompt, "\n") + "\n"
		_, err := fmt.Fprintf(out, "\n%s", text)
		return err
	}); err != nil {
		return err
	}
	if dto.NextBind.Refusal != nil {
		return exitcode.Newf(exitcode.Conflict, "the next bind of %s would be refused: %s; no boot prompt is printed in its place", output.SafeCell(workerLabel(worker)), *dto.NextBind.Refusal)
	}
	return nil
}

// mapSessionBootPromptError names the refusals of Query.sessionBootPrompt, which judges the caller's own open
// session first (hadron-cli#3353). The CLI writes the messages: the server's are worded for the resume claim that
// shares the gate. The server's code stays on the error for the --json envelope.
func mapSessionBootPromptError(err error, sessionID, workerName string) error {
	id := output.SafeCell(sessionID)
	if workerName == "" {
		workerName = "<name>"
	}
	var mapped error
	switch {
	case api.HasErrorCode(err, "SESSION_ENDED"):
		mapped = exitcode.Newf(exitcode.SessionEnded, "the bound session %s has ended (SESSION_ENDED), so it has no boot prompt to read — `hadron team session start --as %s` binds a new one", id, output.SafeCell(workerName))
	case api.HasErrorCode(err, "SESSION_NOT_WORKER_BOUND"):
		mapped = exitcode.Newf(exitcode.SessionNotWorkerBound, "the bound session %s has no worker on the server (SESSION_NOT_WORKER_BOUND), so it has no boot prompt — `hadron team session whoami --check` shows the binding", id)
	case sessionNotVisible(err):
		// The one input of Query.sessionBootPrompt is the binding's session id: the server answers an unknown
		// session, another worker's and a caller it is not bound for alike, as an absent one.
		mapped = exitcode.Newf(exitcode.NotFound, "the server knows no session %s of this credential's — `hadron team session whoami --check` shows the binding", id)
	default:
		return api.MapError(err)
	}
	return api.WithServerCode(mapped, err)
}

// sessionNotVisible reports the server's masked answer for Query.sessionBootPrompt: BAD_USER_INPUT as the ONLY error
// and at that field's own path. The same request reads worker(ref:), so a BAD_USER_INPUT from there, or one riding
// beside another failure, is not "no such session" (hadron-cli#3372 G2, #3366 E13: a real failure must not be
// folded into not-visible). It creates no oracle: a masked caller sees the same answer for every hidden session.
func sessionNotVisible(err error) bool {
	return api.OnlyErrorCodesAtField(err, "sessionBootPrompt", "BAD_USER_INPUT")
}

// workerLabel names the worker in a message: the name, else the id the binding holds.
func workerLabel(w bootPromptWorkerDTO) string {
	if w.Name != "" {
		return w.Name
	}
	return w.ID
}

// readSessionBind reads the revision the bound session was served at its bind. A failure is reported with its
// reason (sessionBindUnavailableReason), "" when the record was read or there is none, and never hides the next
// bind's text.
func readSessionBind(cmd *cobra.Command, client graphql.Client, sessionID string) (*bootPromptSessionDTO, string) {
	// Two items, not one: a second record must be seen, never cut off by the page (hadron-cli#3346 D8).
	r, err := gen.SessionServedPrompts(cmd.Context(), client, sessionID, 2, 0, 1, 0)
	if err != nil || r == nil || r.Session == nil {
		return nil, sessionBindReadFailed
	}
	page := r.Session.ServedPrompts
	if page.Total == 0 && len(page.Items) == 0 {
		return nil, ""
	}
	// A session is served once, at its bind (cor:agt:040:03). Anything but exactly one record, by the count AND by
	// the items, is not compared: the list's order is not part of the contract, so items[0] of a longer history
	// could be the wrong record, and a count that disagrees with its items is not trusted either way.
	if page.Total != 1 || len(page.Items) != 1 {
		return nil, sessionBindAmbiguous
	}
	s := page.Items[0]
	if s == nil {
		// A null item in a page that otherwise adds up is a malformed page, not a failed read (hadron-cli#3366 E5).
		return nil, sessionBindAmbiguous
	}
	if s.Kind != gen.ServedPromptKindBind {
		return nil, sessionBindNotBind
	}
	return &bootPromptSessionDTO{SessionID: sessionID, PointerLevel: string(s.PointerLevel), CompiledNodeID: s.CompiledNodeId, Revision: s.ServedRevSeq}, ""
}

// sessionBindLine says when this session was bound on another revision than the next bind gets; "" when the same,
// or when nothing can be compared.
func sessionBindLine(d sessionBootPromptDTO) string {
	s := d.SessionBind
	switch {
	case d.SessionBindUnavailable:
		return "the revision this session was bound on could not be read"
	case s == nil:
		return ""
	case d.NextBind.Refusal != nil:
		return fmt.Sprintf("this session was bound on revision %d (a record only, not what a bind gets now)", s.Revision)
	case d.NextBind.CompiledNodeID != nil && *d.NextBind.CompiledNodeID != s.CompiledNodeID:
		return fmt.Sprintf("this session was bound on %s revision %d; the next bind gets %s revision %d", output.SafeCell(s.CompiledNodeID), s.Revision, output.SafeCell(*d.NextBind.CompiledNodeID), *d.NextBind.Revision)
	case d.NextBind.Revision != nil && *d.NextBind.Revision != s.Revision:
		return fmt.Sprintf("this session was bound on revision %d; the next bind gets revision %d", s.Revision, *d.NextBind.Revision)
	}
	return ""
}
