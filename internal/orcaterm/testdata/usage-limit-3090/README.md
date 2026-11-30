# Usage-limit screens, 2026-11-30 (cli#3090)

`orca terminal read --screen --json` of three team workers' Claude Code
terminals (2.1.332, z.ai glm-5.3, Orca 1.4.247), read on the host at about
02:07Z while their five-hour usage limit held. Tail lines and `draft` are
verbatim; each tail is cut to its last lines (earlier transcript dropped), and
the other fields of the read are omitted. The three differ in where the banner
wraps, which follows the terminal's width.

`draft: "R"` is not typed text. The composer shows Claude Code's dim
placeholder "Resend your message to try again"; the terminal's raw bytes are
`❯ ESC[7mR ESC[27m ESC[2mesend your message to try again`, and Orca drops the
dim cells but keeps the cursor cell.

The reset time carries no zone: it is z.ai's, UTC+8 (`11:22:43` = `03:22:43Z`).
