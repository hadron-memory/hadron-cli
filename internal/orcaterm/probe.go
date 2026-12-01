package orcaterm

// The screen facts behind the `hadron orca terminal` probes (cli#1390): what
// sits in the composer, how long the last turn ran, how much context the
// harness says is left, and which model it draws. Each reader answers only
// what the screen POSITIVELY shows and says "not shown" otherwise: a probe
// reports a typed unknown, never a guess.

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ComposerText is the text typed into a recognized composer: Orca's draft
// when it reports one, else what the family's composer box shows. ok is false
// when no composer is recognized or it holds nothing.
func ComposerText(sc *Screen, family string) (text string, ok bool) {
	if !sc.usable() {
		return "", false
	}
	if sc.Draft != "" {
		return sc.Draft, true
	}
	return typedText(sc.Tail, family)
}

// A finished turn's duration, as each harness draws it: Claude Code's
// "✻ Worked for 1m 10s · done 3:54 PM" and Codex's "Worked for 1m 14s •
// 7:16 PM". Hours, minutes and seconds are each optional, at least one is
// present, and the line is the same stamp LastTurnAt reads.
var turnDuration = regexp.MustCompile(`Worked for (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)? ?[·•]`)

// LastTurnDuration is how long the newest finished turn on screen ran, in
// seconds, or ok false when the screen shows no finished-turn stamp. It reads
// exactly the line LastTurnAt reads (given the same now), so the two describe
// one turn; a stamp line that draws no duration is ok false, never another
// line's.
func LastTurnDuration(sc *Screen, family string, now time.Time) (seconds int, ok bool) {
	i, at := lastTurnStamp(sc, family, now)
	if at == nil {
		return 0, false
	}
	m := turnDuration.FindStringSubmatch(squash(sc.Tail[i]))
	if m == nil || (m[1] == "" && m[2] == "" && m[3] == "") {
		return 0, false
	}
	total := 0
	for k, unit := range []int{3600, 60, 1} {
		if m[k+1] != "" {
			n, err := strconv.Atoi(m[k+1])
			if err != nil {
				return 0, false
			}
			total += n * unit
		}
	}
	return total, true
}

// ContextMeasure names what a harness's context figure is a share of. The two
// harnesses draw different things, so the figure is never reported without it.
type ContextMeasure string

const (
	// ContextWindow: Codex's "62% context left", a share of the model's whole
	// context window.
	ContextWindow ContextMeasure = "context_window"
	// UntilAutoCompact: Claude Code's "Context left until auto-compact: 7%",
	// what is left before the harness compacts the conversation. Claude Code
	// draws it only when the figure is low.
	UntilAutoCompact ContextMeasure = "until_auto_compact"
)

var (
	claudeContextLeft = regexp.MustCompile(`Context left until auto-compact: (\d{1,3})%`)
	codexContextLeft  = regexp.MustCompile(`(?:^|· |\s)(\d{1,3})% context left\b`)
)

// ContextLeft is the context figure the harness draws in its footer, as a
// percentage, with what it measures; ok is false when the footer shows none.
func ContextLeft(sc *Screen, family string) (percent int, measure ContextMeasure, ok bool) {
	var re *regexp.Regexp
	switch family {
	case "claude":
		re, measure = claudeContextLeft, UntilAutoCompact
	case "codex":
		re, measure = codexContextLeft, ContextWindow
	default:
		return 0, "", false
	}
	if !sc.usable() {
		return 0, "", false
	}
	for _, line := range footer(sc.Tail, family) {
		m := re.FindStringSubmatch(squash(line))
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n > 100 {
			return 0, "", false
		}
		return n, measure, true
	}
	return 0, "", false
}

// footer is the lines under the composer, newest first: below Claude Code's
// bottom rule (the last of the box's two, with the `❯` prompt opening the box
// between them) or below Codex's `›` prompt line. Both harnesses draw their
// context figure there, however many lines the footer has; a figure higher up
// is transcript text (a reply quoting a footer), not the harness's own. No
// composer on screen is no footer: two rules with no prompt between them are
// transcript (cli#3465 blind F1).
func footer(tail []string, family string) []string {
	below := -1
	switch family {
	case "claude":
		if rules := ruleIndexes(tail); len(rules) >= 2 {
			open, closing := rules[len(rules)-2], rules[len(rules)-1]
			if closing > open+1 && strings.HasPrefix(tail[open+1], "❯") {
				below = closing
			}
		}
	case "codex":
		below = lastPromptLine(tail)
	}
	if below < 0 {
		return nil
	}
	var out []string
	for i := len(tail) - 1; i > below; i-- {
		out = append(out, tail[i])
	}
	return out
}

var (
	// Claude Code's start banner, the line under "Claude Code vX": the logo,
	// then "<model> · <plan or billing>" ("▝▜██████▀  Sonnet 5.5 · Claude Max").
	// It scrolls away with the first turns, so a model is often not shown.
	claudeBannerModel = regexp.MustCompile(`^[▐▛█▝▜▀▘▗▖▙▟ ]+([^·]+?) · \S`)
	claudeBannerTitle = regexp.MustCompile(`^[▐▛█▝▜▀▘▗▖▙▟ ]+Claude Code v\d`)
	// Codex's footer under its composer: "<model> [<effort>] · <dir> [· ...]"
	// ("GPT-6.1 Terra medium · ~/orca/..."). The model and effort are the text
	// before the first " · ", and the second segment is a path.
	codexFooterModel = regexp.MustCompile(`^(\S.*?) · [~/]`)
	codexEffort      = map[string]bool{"default": true, "minimal": true, "low": true, "medium": true, "high": true, "xhigh": true}
)

// ShownModel is the model name the screen draws, or ok false when it draws
// none: Claude Code's start banner (only until it scrolls away) or Codex's
// footer. The name is the harness's display text ("Sonnet 5.5",
// "GPT-6.1 Terra"), not a model id.
func ShownModel(sc *Screen, family string) (model string, ok bool) {
	if !sc.usable() {
		return "", false
	}
	switch family {
	case "claude":
		// The newest banner wins: a restart in the same terminal draws a
		// second one below the first.
		for i := len(sc.Tail) - 2; i >= 0; i-- {
			if !claudeBannerTitle.MatchString(sc.Tail[i]) {
				continue
			}
			if m := claudeBannerModel.FindStringSubmatch(sc.Tail[i+1]); m != nil {
				if name := squash(m[1]); name != "" {
					return name, true
				}
			}
		}
	case "codex":
		at := lastPromptLine(sc.Tail)
		if at < 0 {
			return "", false
		}
		for _, l := range sc.Tail[at+1:] {
			m := codexFooterModel.FindStringSubmatch(squash(l))
			if m == nil {
				continue
			}
			words := strings.Fields(m[1])
			if n := len(words); n > 1 && codexEffort[strings.ToLower(words[n-1])] {
				words = words[:n-1]
			}
			if len(words) > 0 {
				return strings.Join(words, " "), true
			}
		}
	}
	return "", false
}

// A family word counts only as a whole word: at the start of the name or
// after a non-letter, and followed by the end or a non-letter. Digits may
// follow ("glm5", "claude-opus-5-5"), but "Akimi 2" holds no kimi.
var (
	glmWord    = familyWord("glm")
	kimiWord   = familyWord("kimi")
	claudeWord = familyWord("opus", "sonnet", "haiku", "fable")
)

func familyWord(words ...string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|\P{L})(?:` + strings.Join(words, "|") + `)(?:\P{L}|$)`)
}

// ModelFamily is the team's family name for a model name a screen draws:
// claude for Anthropic's model names, glm and kimi for theirs, and "" for
// a name on no list (never guessed). A name beginning claude is claude
// whatever else it holds (cli#3465 blind F2); otherwise glm, then kimi, then
// Anthropic's model words. A Codex screen's family is codex whatever its
// model, so it is not asked here.
func ModelFamily(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.HasPrefix(m, "claude"):
		return "claude"
	case glmWord.MatchString(m):
		return "glm"
	case kimiWord.MatchString(m):
		return "kimi"
	case claudeWord.MatchString(m):
		return "claude"
	}
	return ""
}
