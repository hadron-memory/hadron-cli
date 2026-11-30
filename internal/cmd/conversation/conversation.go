// Package conversation implements `hadron conversation ...`: a read-only
// surface over the App conversation runtime (cli#3326, a slice of #64). It
// lists the caller's conversations with an agent and reads one conversation's
// history. It never starts, sends to, edits or deletes a conversation and makes
// no LLM call; every operation behind it is a query.
//
// It is deliberately not under `hadron chat`, which is the node-addressed team
// chat (Channels), a different surface.
package conversation

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// maxPage is the CLI's cap on --limit; the server serves 200 at most.
const maxPage = 200

// NewCmdConversation builds the `conversation` group.
func NewCmdConversation(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "conversation <command>",
		Short: "Read App conversations: list them, read one's history (read-only)",
		Long: `Read the conversations people have with an Agent through an App: list yours
with "conversation list", read one conversation's messages with "conversation
history". Both only read: nothing here starts, sends to, renames or deletes a
conversation, and no model is called.

WHICH CHAT SURFACE? These are App conversations, not the team chat. To read or
post in your team's chat use "hadron team chat read --mentions-me" and "hadron
team chat post"; "hadron chat" is the older node-addressed surface over the
same team Channels. A conversation here is addressed by an Agent (to list) or
a conversation id (to read), never by a Channel or a node URN.

Who may read a conversation is decided by the memory it lives in, not by the
conversation: "list" lists the conversations you can see for the Agent, and
"history" answers for any conversation id the server lets you read. A refusal
is the server's, shown as it came.

Both commands act as the signed-in person and ignore this worktree's worker
binding.`,
	}
	cmd.AddCommand(newCmdLs(f))
	cmd.AddCommand(newCmdHistory(f))
	return cmd
}

func checkLimit(limit, min int) error {
	if limit < min || limit > maxPage {
		return exitcode.Newf(exitcode.Usage, "--limit takes %d..%d", min, maxPage)
	}
	return nil
}

// ---- ls ---------------------------------------------------------------------

type conversationDTO struct {
	ID               string  `json:"id"`
	Loc              string  `json:"loc"`
	Title            string  `json:"title"`
	ConversationName *string `json:"conversationName"`
	StageName        *string `json:"stageName"`
	HomeMemoryURN    string  `json:"homeMemoryUrn"`
	HomeMemoryClass  string  `json:"homeMemoryClass"`
	CreatedBy        *string `json:"createdBy"`
	CreatedAt        string  `json:"createdAt"`
	LastMessageAt    *string `json:"lastMessageAt"`
	MessageCount     int     `json:"messageCount"`
}

type conversationPageDTO struct {
	Items      []conversationDTO `json:"items"`
	Total      int               `json:"total"`
	HasMore    bool              `json:"hasMore"`
	NextOffset *int              `json:"nextOffset"`
}

func newCmdLs(f *cmdutil.Factory) *cobra.Command {
	var limit, offset int
	cmd := &cobra.Command{
		Use:     "list <agent>",
		Aliases: []string{"ls"},
		Short:   "List your conversations with an Agent",
		Long: `List the conversations you can see for one Agent, newest first by last update:
the ones you started, plus the shared conversations of Apps you belong to.
Give the Agent by id or hrn:agent: URN.

One page. --limit (default 20, 0..200) and --offset select it; --limit 0 reads
the count only. When more remain, --json carries hasMore and nextOffset (use it
as the next --offset), and text prints "next offset". Pages are not a snapshot:
a conversation updated between calls can move.

An unknown Agent, or one with nothing readable by you, returns an empty page;
the server's refusals (not signed in, not allowed) are shown as it sent them.
Messages are not listed; read them with "hadron conversation history <id>".
--json returns {items, total, hasMore, nextOffset}.`,
		Example: "  hadron conversation list hrn:agent:acme.com:support\n  hadron conversation list 01a1de5478427698b7f177702d1751c0 --limit 50 --offset 50 --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			agent, err := cmdutil.InstallRef(args[0], "agent")
			if err != nil {
				return err
			}
			if err := checkLimit(limit, 0); err != nil {
				return err
			}
			if offset < 0 || offset > math.MaxInt32 {
				return exitcode.Newf(exitcode.Usage, "--offset takes 0..%d", math.MaxInt32)
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			// No WithSession: myChatsPage is the person's own read.
			resp, err := gen.MyConversationsPage(cmd.Context(), client, agent, limit, offset)
			if err != nil {
				return api.MapError(err)
			}
			if resp == nil || resp.MyChatsPage == nil {
				return exitcode.Newf(exitcode.Error, "server returned no conversations page")
			}
			p := resp.MyChatsPage
			dto := conversationPageDTO{Items: []conversationDTO{}, Total: p.Total, HasMore: p.HasMore}
			for _, c := range p.Items {
				if c == nil {
					continue
				}
				dto.Items = append(dto.Items, conversationDTO{
					ID: c.Id, Loc: c.Loc, Title: c.Title,
					ConversationName: c.ConversationName, StageName: c.StageName,
					HomeMemoryURN: c.HomeMemoryUrn, HomeMemoryClass: string(c.HomeMemoryClass),
					CreatedBy: c.CreatedBy, CreatedAt: c.CreatedAt,
					LastMessageAt: c.LastMessageAt, MessageCount: c.MessageCount,
				})
			}
			if dto.HasMore && len(dto.Items) > 0 {
				n := offset + len(dto.Items)
				dto.NextOffset = &n
			}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				if len(dto.Items) > 0 {
					t := output.NewTable(w, "ID", "TITLE", "MESSAGES", "LAST MESSAGE", "HOME MEMORY")
					for _, c := range dto.Items {
						t.Row(output.SafeCell(c.ID), output.SafeCell(c.Title), strconv.Itoa(c.MessageCount),
							output.SafeCell(cell(c.LastMessageAt)), output.SafeCell(c.HomeMemoryURN))
					}
					if err := t.Flush(); err != nil {
						return err
					}
				}
				if dto.NextOffset != nil {
					if _, err := fmt.Fprintf(w, "next offset: %d\n", *dto.NextOffset); err != nil {
						return err
					}
				}
				_, err := fmt.Fprintf(w, "total: %d; rows on this page: %d; has more: %t\n", dto.Total, len(dto.Items), dto.HasMore)
				return err
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "page size, 0..200; 0 returns only the count")
	cmd.Flags().IntVar(&offset, "offset", 0, "page start, from 0")
	return cmd
}

func cell(s *string) string {
	if s == nil {
		return "—"
	}
	return *s
}

// ---- history ----------------------------------------------------------------

type messageDTO struct {
	Seq       *int   `json:"seq"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
}

type historyDTO struct {
	ChatID        string       `json:"chatId"`
	Messages      []messageDTO `json:"messages"`
	Limit         int          `json:"limit"`
	BeforeSeq     *int         `json:"beforeSeq"`
	NextBeforeSeq *int         `json:"nextBeforeSeq"`
}

func newCmdHistory(f *cmdutil.Factory) *cobra.Command {
	var limit, beforeSeq int
	cmd := &cobra.Command{
		Use:   "history <conversation-id>",
		Short: "Read a conversation's messages (newest window, oldest first)",
		Long: `Read the messages of one conversation, by its id (from "conversation list").

--limit (default 20, 1..200) is a WINDOW, not a page size or an offset: with no
cursor you get the newest N messages, printed oldest first, in the order the
server returned them. --before-seq <seq> considers only messages with a
sequence number below it and returns the newest N of those, so to read
backwards pass the OLDEST seq you hold (--json names it as nextBeforeSeq when
the window came back full).

There is no total. A window shorter than --limit is the end of the messages
under that cursor; a full one may or may not have more before it. A message with
no sequence number is older than every numbered one: it is returned, but it can
never be a cursor, so very old conversations may not page back through them.

Each message shows what the server returns: its role, content and time. Who
said it is not worked out here. Who may read a conversation is decided by the
memory it lives in; a refusal is the server's, shown as it came. An empty
window is a success. Read-only. --json returns
{chatId, messages, limit, beforeSeq, nextBeforeSeq}.`,
		Example: "  hadron conversation history 01a1de5478427698b7f177702d1751c1\n  hadron conversation history 01HZ0000000000000000000CHT --limit 50 --before-seq 120 --json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if id == "" {
				return exitcode.Newf(exitcode.Usage, "pass a conversation id")
			}
			if err := checkLimit(limit, 1); err != nil {
				return err
			}
			var before *int
			if cmd.Flags().Changed("before-seq") {
				if beforeSeq < 1 || beforeSeq > math.MaxInt32 {
					return exitcode.Newf(exitcode.Usage, "--before-seq takes 1..%d", math.MaxInt32)
				}
				before = &beforeSeq
			}
			client, err := f.GraphQLClient()
			if err != nil {
				return err
			}
			resp, err := gen.ConversationHistory(cmd.Context(), client, id, limit, before)
			if err != nil {
				return api.MapError(err)
			}
			if resp == nil {
				return exitcode.Newf(exitcode.Error, "server returned no conversation history")
			}
			dto := historyDTO{ChatID: id, Messages: []messageDTO{}, Limit: limit, BeforeSeq: before}
			for _, m := range resp.ChatHistory {
				if m == nil {
					continue
				}
				dto.Messages = append(dto.Messages, messageDTO{Seq: m.Seq, Role: m.Role, Content: m.Content, CreatedAt: m.CreatedAt})
			}
			if len(dto.Messages) == limit && dto.Messages[0].Seq != nil {
				n := *dto.Messages[0].Seq
				dto.NextBeforeSeq = &n
			}
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				for _, m := range dto.Messages {
					seq := "-"
					if m.Seq != nil {
						seq = strconv.Itoa(*m.Seq)
					}
					if _, err := fmt.Fprintf(w, "[%s] %s %s\n%s\n\n", seq, output.SafeCell(m.Role), output.SafeCell(m.CreatedAt), output.SafeBlock(m.Content, 8000, "  ")); err != nil {
						return err
					}
				}
				if dto.NextBeforeSeq != nil {
					_, err := fmt.Fprintf(w, "older: --before-seq %d\n", *dto.NextBeforeSeq)
					return err
				}
				if len(dto.Messages) == 0 {
					_, err := fmt.Fprintln(w, "No messages in this window.")
					return err
				}
				return nil
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "window size: the newest N messages, 1..200")
	cmd.Flags().IntVar(&beforeSeq, "before-seq", 0, "only messages with a seq below this; pass the oldest seq you hold to read backwards")
	return cmd
}
