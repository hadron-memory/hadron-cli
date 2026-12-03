package team

import (
	"strings"
	"testing"
)

func TestStandingDirectionsSection(t *testing.T) {
	cases := []struct {
		name, note, want string
		ok               bool
	}{
		{"between headings", "# S\nx\n\n## Standing directions\nA\nB\n\n## Other\nC\n", "A\nB", true},
		{"to the end", "## Standing Directions\nonly\n", "only", true},
		{"deeper heading stays inside", "## Standing directions\nA\n### sub\nB\n## Next\nC", "A\n### sub\nB", true},
		{"higher heading ends it", "### Standing directions\nA\n## Up\nB", "A", true},
		{"absent", "# S\nnothing here\n", "", false},
		{"not a heading", "#Standing directions\nA", "", false},
	}
	for _, c := range cases {
		got, ok := standingDirections(c.note)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got (%q,%v), want (%q,%v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

// TestRenderRecoverSaysTheTaskPageDidNotEnd2734 pins the recover text's
// TasksMore line (BLIND round 2, cli#2734): TasksMore is the server's hasMore,
// not a full-page guess, so the line says the page did not end — "a full
// page" was wrong for a short page — and is said only when true.
func TestRenderRecoverSaysTheTaskPageDidNotEnd2734(t *testing.T) {
	for _, tc := range []struct {
		name string
		more bool
	}{
		{"hasMore true", true},
		{"hasMore false", false},
	} {
		var b strings.Builder
		if err := renderRecover(&b, recoverDTO{TasksMore: tc.more}); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := b.String()
		if strings.Contains(got, "full page: more tasks") {
			t.Errorf("%s: the old full-page guess is gone from the task line: %q", tc.name, got)
		}
		if !tc.more && strings.Contains(got, "more tasks may exist") {
			t.Errorf("%s: hasMore false says nothing about more tasks: %q", tc.name, got)
		}
		if tc.more && !strings.Contains(got, "(the task page did not end: more tasks may exist)") {
			t.Errorf("%s: hasMore true says the page did not end: %q", tc.name, got)
		}
	}
}

func rcvPtr[T any](v T) *T { return &v }

func renderRecoverText(t *testing.T, d recoverDTO) string {
	t.Helper()
	var b strings.Builder
	if err := renderRecover(&b, d); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// cli#3584 item 2: one line when the state note is older than the worker's last recorded activity, with both times;
// nothing extra when the note is newer.
func TestRenderRecoverFlagsAStateNoteOlderThanTheLastActivity3584(t *testing.T) {
	note := &recoverNoteDTO{URN: "hrn:node:a:b:state", UpdatedAt: "2026-12-03T08:28:00Z", Content: "# State\n"}
	stale := renderRecoverText(t, recoverDTO{StateNote: note, Worker: recoverWorkerDTO{LastActiveAt: rcvPtr("2026-12-03T10:17:00Z")}})
	if n := strings.Count(stale, "before your last recorded activity"); n != 1 {
		t.Fatalf("want one age line, got %d:\n%s", n, stale)
	}
	for _, want := range []string{"2026-12-03T08:28:00Z", "2026-12-03T10:17:00Z"} {
		if !strings.Contains(stale, want) {
			t.Errorf("age line lacks %s:\n%s", want, stale)
		}
	}
	for name, d := range map[string]recoverDTO{
		"note newer":        {StateNote: note, Worker: recoverWorkerDTO{LastActiveAt: rcvPtr("2026-12-03T08:00:00Z")}},
		"no activity known": {StateNote: note},
		"no note":           {Worker: recoverWorkerDTO{LastActiveAt: rcvPtr("2026-12-03T10:17:00Z")}},
		"unparseable":       {StateNote: note, Worker: recoverWorkerDTO{LastActiveAt: rcvPtr("soon")}},
	} {
		if strings.Contains(renderRecoverText(t, d), "last recorded activity") {
			t.Errorf("%s: no age line expected", name)
		}
	}
}

func mentionsDTO(n, head int) recoverDTO {
	wm := 100
	d := recoverDTO{Mentions: recoverMentionsDTO{Watermark: &wm, Head: &head, Items: []teamChatMessageDTO{}}}
	for i := 0; i < n; i++ {
		d.Mentions.Items = append(d.Mentions.Items, teamChatMessageDTO{Seq: wm + 10 + i, Body: "SECRET-BODY-" + strings.Repeat("x", i)})
	}
	return d
}

// cli#3584 item 3: count and seq range, never a body, plus the command; "read mark is N behind" past 500.
func TestRenderRecoverMentionsAreCountAndRangeOnly3584(t *testing.T) {
	out := renderRecoverText(t, mentionsDTO(20, 150))
	if strings.Contains(out, "SECRET-BODY") {
		t.Errorf("a mention body was printed:\n%s", out)
	}
	for _, want := range []string{"20", "#110", "#129", "hadron team chat read --mentions-me --since 100 --all"} {
		if !strings.Contains(out, want) {
			t.Errorf("mentions line lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "behind") {
		t.Errorf("50 behind is not stale:\n%s", out)
	}
	if out := renderRecoverText(t, mentionsDTO(20, 8100)); !strings.Contains(out, "read mark is 8000 behind") {
		t.Errorf("a read mark 8000 behind must say so:\n%s", out)
	}
	if out := renderRecoverText(t, mentionsDTO(2, 600)); strings.Contains(out, "behind") {
		t.Errorf("exactly 500 behind is not past 500:\n%s", out)
	}
	zero := renderRecoverText(t, mentionsDTO(0, 100))
	if !strings.Contains(zero, "mentions after watermark #100: 0") || strings.Contains(zero, "hadron team chat read") {
		t.Errorf("none prints the count 0 and no read command:\n%s", zero)
	}
	more := mentionsDTO(20, 150)
	more.Mentions.More = true
	if out := renderRecoverText(t, more); !strings.Contains(out, "20 or more") {
		t.Errorf("a full page says it is a floor:\n%s", out)
	}
}

// cli#3584 item 4: each standing direction once, as the byte-for-byte section of the state note.
func TestRenderRecoverPrintsStandingDirectionsOnce3584(t *testing.T) {
	dirs := "Do not read the chat.\nAsk Holger first."
	d := recoverDTO{
		StateNote:          &recoverNoteDTO{URN: "u", UpdatedAt: "2026-12-03T08:00:00Z", Content: "# State\n\n## Standing directions\n" + dirs + "\n\n## Waiting on\nx\n"},
		StandingDirections: &dirs,
	}
	out := renderRecoverText(t, d)
	if n := strings.Count(out, "Do not read the chat."); n != 1 {
		t.Errorf("a direction appears %d times, want once:\n%s", n, out)
	}
	if !strings.Contains(out, "## Standing directions\n"+dirs+"\n") {
		t.Errorf("the surviving copy is not the note's section verbatim:\n%s", out)
	}
	if strings.Contains(out, "(verbatim)") {
		t.Errorf("the second block is back:\n%s", out)
	}
}

func TestRenderRecoverOneMentionNamesItsSeqOnce3584(t *testing.T) {
	out := renderRecoverText(t, mentionsDTO(1, 150))
	if !strings.Contains(out, "1 (#110)") || strings.Contains(out, " to #110") {
		t.Errorf("one mention reads \"1 (#110)\":\n%s", out)
	}
}
