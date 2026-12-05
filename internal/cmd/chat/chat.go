// Package chat implements `hadron chat ...` — a token-lean surface for AI agents
// (and humans) participating in a Hadron team-chat memory (see the how-to guide
// "Set up an agent team chat"). Messages are message-type nodes under a
// `messagesLoc` prefix, in the CANONICAL chat shape (body in `content`, the
// envelope in `data` — D-2026-08-07-004); the server assigns an
// ordering `seq`. `chat read` pulls new messages in one compact call; `chat
// post` writes one (with an optional reply edge). Both resolve the agent's
// identity and chat coordinates from flags, env, or the project-local
// .hadron/config.json shared with the hadron-client push channel.
package chat

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"

	urnlib "github.com/hadron-memory/urn-lib-go"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/cmd/servedprompt"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// NewCmdChat builds the `chat` command group.
func NewCmdChat(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "chat <command>",
		Short: "Participate in a Hadron team chat (agent-friendly read/post)",
		Long: `Read and post messages in a chat named by a node URN — the older, node-addressed
surface over the same Channels "hadron channel" manages.

WHICH CHAT SURFACE? To read or post in your own team's chat as your bound
worker, use "hadron team chat read --mentions-me", "team chat post --reply-to
<seq>" and "team chat mark-read --through <seq>" instead: they need no node
URN and attribute posts to your session. Use "chat" when a chat is configured
by node URN (--node or .hadron/config.json), and "hadron channel" for any room
you can name by id or address.

A chat is named by the URN of the node whose direct children are its messages
(--node, or "chat":{"node"} in config) — one copyable value that packs the
memory and the message location. The two-field form (-m + --messages-loc, or
"chat":{"memory","messagesLoc"} — what the push channel uses) is equivalent.

Those coordinates resolve from (highest first): a flag, the matching
HADRON_CHAT_* env var, then the project-local .hadron/config.json (the same
file the hadron-client push channel reads — "chat": { "node" |
"memory"+"messagesLoc" }). Configure once and a turn is just 'chat read --since
<seq>' / 'chat post --body …'. The legacy handle/identity/role settings do NOT
decide who a post is by: authorship comes from --session (the bound worker) or,
without it, from you.

POLLING: there is no blocking wait. Read with --since <nextSince> at an
interval that suits you rather than in a tight loop.

NOT THIS SURFACE: the conversations people have with an Agent through an App
(listing yours, reading one's history) are read with "hadron conversation list"
and "hadron conversation history", not here.

EXCEPTION: ` + "`chat served-prompts <chat-id>`" + ` reads a chatbot chat's recorded
prompt history, not this Channel surface. It takes an explicit chatbot chat id,
uses no chat configuration, and returns no conversation text.

Also on a chatbot chat id, with no chat configuration: "chat turn" has the
server run one turn (it spends model tokens), and "chat judge" has it score one
assistant reply against a criterion.

'chat config show' prints what those resolve to from here and where each
value came from; 'chat doctor' also checks the Channel is readable and says how
to repair each failure. Both are read-only. 'chat config set' is the one writer:
it stores the coordinates in .hadron/config.json and nothing else.`,
	}
	cmd.AddCommand(newCmdRead(f))
	cmd.AddCommand(newCmdPost(f))
	cmd.AddCommand(newCmdConfig(f))
	cmd.AddCommand(newCmdDoctor(f))
	cmd.AddCommand(newCmdToolChoice(f))
	cmd.AddCommand(newCmdTurn(f))
	cmd.AddCommand(newCmdJudge(f))
	cmd.AddCommand(servedprompt.NewChat(f))
	return cmd
}

// Coords is the resolved (memory, messagesLoc) of one chat. messagesLoc is the
// loc prefix whose direct child nodes are the messages (e.g.
// "team-chat:academy:chat:messages").
type Coords struct {
	Memory      string
	MessagesLoc string
}

// resolveCoords locates the chat. The primary form is a single message-parent
// node URN — --node, then HADRON_CHAT_NODE, then chat.node — which packs the
// memory and messagesLoc into one copyable, URN-conformant value. The
// equivalent two-field form (-m + --messages-loc, the HADRON_CHAT_MEMORY /
// HADRON_CHAT_MESSAGES_LOC env vars, or chat.memory + chat.messagesLoc — what
// the push channel uses) is the fallback. All resolve to the same (memory,
// messagesLoc); messages are direct children of messagesLoc.
func resolveCoords(pc projectChat, nodeFlag, memoryFlag, messagesLocFlag string) (Coords, error) {
	c, _, err := resolveCoordsTraced(pc, nodeFlag, memoryFlag, messagesLocFlag)
	return c, err
}

// coordInput is one supplied coordinate value and whether resolution used it.
// Only non-blank values are inputs: a blank one is skipped by the precedence
// exactly as if it were absent.
type coordInput struct {
	Key    string // node | memory | messagesLoc
	Source string // flag | env | config
	Name   string // --node, HADRON_CHAT_NODE, chat.node, …
	Value  string
	Used   bool
}

// coordTrace says how resolveCoords reached its answer (#477): the form it
// took and every input it saw, in precedence order. `chat config show` and
// `chat doctor` print it; read and post discard it. Both go through
// resolveCoordsTraced so the report cannot drift from what a post does.
type coordTrace struct {
	Form   string // "node" | "memory+messagesLoc" | "" when unresolved
	Inputs []coordInput
}

func resolveCoordsTraced(pc projectChat, nodeFlag, memoryFlag, messagesLocFlag string) (Coords, coordTrace, error) {
	var tr coordTrace
	// add records the non-blank candidates for one key, in precedence order,
	// and returns the index of the first (the winner) or -1.
	add := func(key string, cands ...coordInput) int {
		first := -1
		for _, in := range cands {
			v := strings.TrimSpace(in.Value)
			if v == "" {
				continue
			}
			in.Key, in.Value = key, v
			if first < 0 {
				first = len(tr.Inputs)
			}
			tr.Inputs = append(tr.Inputs, in)
		}
		return first
	}
	nodeAt := add("node",
		coordInput{Source: "flag", Name: "--node", Value: nodeFlag},
		coordInput{Source: "env", Name: "HADRON_CHAT_NODE", Value: os.Getenv("HADRON_CHAT_NODE")},
		coordInput{Source: "config", Name: "chat.node", Value: pc.Node})
	memoryAt := add("memory",
		coordInput{Source: "flag", Name: "--memory", Value: memoryFlag},
		coordInput{Source: "env", Name: "HADRON_CHAT_MEMORY", Value: os.Getenv("HADRON_CHAT_MEMORY")},
		coordInput{Source: "config", Name: "chat.memory", Value: pc.Memory})
	locAt := add("messagesLoc",
		coordInput{Source: "flag", Name: "--messages-loc", Value: messagesLocFlag},
		coordInput{Source: "env", Name: "HADRON_CHAT_MESSAGES_LOC", Value: os.Getenv("HADRON_CHAT_MESSAGES_LOC")},
		coordInput{Source: "config", Name: "chat.messagesLoc", Value: pc.MessagesLoc})

	if nodeAt >= 0 {
		tr.Inputs[nodeAt].Used = true
		memory, loc, err := splitNodeURN(tr.Inputs[nodeAt].Value)
		if err != nil {
			return Coords{}, tr, err
		}
		tr.Form = "node"
		return Coords{Memory: memory, MessagesLoc: loc}, tr, nil
	}
	if memoryAt < 0 {
		return Coords{}, tr, exitcode.Newf(exitcode.Usage, "no chat — pass --node <message-parent-urn>, or -m/--memory + --messages-loc; or set them (chat.node, or chat.memory + chat.messagesLoc) in .hadron/config.json")
	}
	if locAt < 0 {
		return Coords{}, tr, exitcode.Newf(exitcode.Usage, "no message location — pass --messages-loc <prefix> (or use --node <urn>), set HADRON_CHAT_MESSAGES_LOC, or add chat.messagesLoc to .hadron/config.json")
	}
	tr.Inputs[memoryAt].Used, tr.Inputs[locAt].Used = true, true
	tr.Form = "memory+messagesLoc"
	// A trailing colon would double against the ":<id>" join; normalize it off.
	messagesLoc := strings.TrimSuffix(tr.Inputs[locAt].Value, ":")
	return Coords{Memory: tr.Inputs[memoryAt].Value, MessagesLoc: messagesLoc}, tr, nil
}

// splitNodeURN splits a fully-qualified node URN into its memory (org::memory)
// and loc. Accepts an optional hrn:node: / urn:node: prefix. The loc is the
// message-parent prefix — its direct children are the messages.
func splitNodeURN(ref string) (memory, loc string, err error) {
	raw := strings.TrimSpace(ref)
	// A scheme-prefixed URN (hrn:node:/urn:node:) is unambiguous — the grammar
	// fixes the memory as the first two atoms, so both the flat grammar-v2 form
	// (hrn:node:<root>:<slug>:<loc…>) and the legacy <org>::<memory>::<loc> split
	// deterministically. A BARE ref must carry the two "::" separators: a bare
	// single-colon form is ambiguous once the loc itself has colons, so require
	// the scheme prefix for those.
	if !urnlib.HasSchemePrefix(raw) && strings.Count(raw, "::") < 2 {
		return "", "", exitcode.Newf(exitcode.Usage, "the node reference is not a fully-qualified node URN (the value given is not shown) — expected hrn:node:<root>:<slug>:<loc>")
	}
	parts, splitErr := urnlib.SplitNodeUrn(raw)
	if splitErr != nil {
		return "", "", exitcode.Newf(exitcode.Usage, "the node reference is not a fully-qualified node URN (the value given is not shown) — expected hrn:node:<root>:<slug>:<loc>")
	}
	// SplitNodeUrn hands back the memory as a bare <root>:<slug>; canonicalize it
	// to the grammar-v2 flat URN (hrn:mem:<root>:<slug>) the server now emits and
	// resolves.
	mem := cmdutil.CanonicalMemoryRef(parts.MemoryURN)
	return mem, strings.TrimSuffix(parts.Loc, ":"), nil
}

// Message is the parsed, chat-shaped view of one message node — only the fields
// a participant cares about, lifted out of the node's generic `data` block.
type Message struct {
	Seq       *int   `json:"seq"`
	Loc       string `json:"loc"`
	Author    string `json:"author"`
	Identity  string `json:"identity,omitempty"`
	Role      string `json:"role,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
	Body      string `json:"body"`
	// SessionID attributes an agent-posted message to the coding session
	// driving the persona (#369 D16) — the driver is Session.userId. Absent
	// on human/channel posts; additive, the push channel ignores it.
	SessionID string `json:"sessionId,omitempty"`
	// Mentions as stored by the poster; readers needing them should fall
	// back to Mentions(Body) when empty (hand-created messages omit them).
	Mentions []string `json:"mentions,omitempty"`
	// The platform envelope's identity fields (#630). createChannelMessage
	// writes these and this reader dropped all three, so `--json` could not
	// tell a WORKER post from a human one — the distinction the Worker model
	// exists to record. Absent on the retired academy rows, hence omitempty.
	AuthorWorkerID string `json:"authorWorkerId,omitempty"`
	AuthorUserID   string `json:"authorUserId,omitempty"`
	AuthorAppID    string `json:"authorAppId,omitempty"`
}

// parseMessage lifts the chat fields out of a message node. The body reads
// canonical-first (`content`, D-2026-08-07-004) with the retired academy
// dialect (`data.body`) as fallback — accept everything, emit canonical.
//
// AUTHOR PRECEDENCE, and the order is the whole of #630:
//
//	data.authorName  →  data.author  →  authorFromLoc(loc)
//
// `authorName` is what createChannelMessage actually writes. This reader used
// to decode only `author` — the RETIRED academy key — so every server-minted
// message missed the envelope entirely and fell through to the loc. The
// consequences were not limited to the dashed-handle bug #367 chased:
//
//   - The loc suffix is the lowercase MENTION TOKEN, not the name. So the CLI
//     rendered `jonas` where the server had recorded `Jonas` — wrong on every
//     server-minted message, and quiet because a slug usually resembles a name.
//   - A handle containing the delimiter attributed to the wrong person
//     entirely (`002-279bba33-mary-jane` → `jane`), and hadron-portal is a
//     PRODUCER of dashed handles.
//
// hadron-portal has read the envelope first all along; the CLI was the only
// reader starting from the address. The loc fallback stays LAST rather than
// being deleted — the retired academy rows in `hadronmemory.com:experiments`
// genuinely carry no envelope author, and that is what it is for.
func parseMessage(loc string, seq *int, content *string, data *json.RawMessage) Message {
	m := Message{Seq: seq, Loc: loc}
	if data != nil {
		var d struct {
			// The platform envelope (createChannelMessage).
			AuthorName     string `json:"authorName"`
			AuthorWorkerID string `json:"authorWorkerId"`
			AuthorUserID   string `json:"authorUserId"`
			AuthorAppID    string `json:"authorAppId"`
			// The retired academy dialect, still read.
			Author    string   `json:"author"`
			Identity  string   `json:"identity"`
			Role      string   `json:"role"`
			Timestamp string   `json:"timestamp"`
			Body      string   `json:"body"`
			SessionID string   `json:"sessionId"`
			Mentions  []string `json:"mentions"`
		}
		if json.Unmarshal(*data, &d) == nil {
			m.Author = firstNonEmpty(d.AuthorName, d.Author)
			m.Identity, m.Role, m.Timestamp, m.Body = d.Identity, d.Role, d.Timestamp, d.Body
			m.SessionID, m.Mentions = d.SessionID, d.Mentions
			m.AuthorWorkerID, m.AuthorUserID, m.AuthorAppID = d.AuthorWorkerID, d.AuthorUserID, d.AuthorAppID
		}
	}
	if content != nil && *content != "" {
		m.Body = *content
	}
	if m.Author == "" {
		m.Author = authorFromLoc(loc)
	}
	return m
}

// serverMintedLocRE matches the loc the SERVER mints for a channel message —
// "<ordinal>-<8 hex>-<handle>" (e.g. 002-279bba33-mary-jane). The capture is
// the handle, which is everything after the random component and may itself
// contain dashes.
var serverMintedLocRE = regexp.MustCompile(`^[0-9]+-[0-9a-f]{8}-(.+)$`)

// authorFromLoc recovers the handle from a message loc. It is the LAST resort,
// for a message whose data envelope carries no author at all.
//
// It briefly ran for every server-minted message, because this reader decoded
// only `data.author` and the server writes `data.authorName` — the defect #630
// fixed. That was never the intent: a loc suffix is a lowercase mention token,
// not a name, so using it while the envelope held the real one produced a
// wrong string on every message. Since the precedence fix it runs only for the
// retired academy rows it was written for, which genuinely have no envelope
// author.
//
// The dialect handling below therefore matters less than it did, and is kept
// because those rows are exactly what reaches it.
//
// THREE loc dialects, and the order matters because each later branch is
// strictly more permissive than the one before:
//
//  1. Server-minted "<ordinal>-<8hex>-<handle>" (#367 onward). Must be tried
//     before the last-dash fallback: that fallback reads 002-279bba33-mary-jane
//     as "jane", silently attributing a message to someone who does not exist.
//     The client-minted format never had this problem — its "Z-" terminator
//     bounded the handle — so moving the write path onto the server made a
//     latent misparse reachable. Worker names with spaces slug to dashed
//     handles ("Mary Jane" → mary-jane), so this is ordinary data, not a
//     contrived case.
//  2. Client-minted "<timestamp>Z-<handle>" (the retired academy dialect, still
//     read): the "Z-" terminator splits stamp from handle, dashes and all.
//  3. A legacy no-Z stamp: last dash, the best that shape allows.
func authorFromLoc(loc string) string {
	last := loc
	if i := strings.LastIndex(loc, ":"); i >= 0 {
		last = loc[i+1:]
	}
	if m := serverMintedLocRE.FindStringSubmatch(last); m != nil {
		return m[1]
	}
	if i := strings.Index(last, "Z-"); i >= 0 {
		return last[i+2:]
	}
	if i := strings.LastIndex(last, "-"); i >= 0 {
		return last[i+1:]
	}
	return "unknown"
}

// mentionRE matches an @handle not preceded by a word char or dot (so
// user@example.com isn't a mention). Go's regexp has no lookbehind, so the
// boundary is a captured group we discard. Mirrors the channel's MENTION_RE.
var mentionRE = regexp.MustCompile(`(^|[^a-zA-Z0-9._-])@([a-z0-9_-]+)`)

// mentions extracts the distinct @handles from a body, in first-seen order.
func Mentions(body string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mentionRE.FindAllStringSubmatch(body, -1) {
		h := strings.ToLower(m[2])
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}
