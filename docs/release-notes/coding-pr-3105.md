# `hadron team pr` moves to `hadron coding pr`

Unreleased (cli#3105). Only the command path changes: the subcommands (`schedule`, `freeze`, `seat`,
`verdict`, `withdraw`, `readiness`, `ready`), flags, arguments, `--json` output, exit codes and refusals are
the same.

`hadron team pr …` keeps working as a **hidden alias**. It is not listed by `hadron team --help` or by shell
completion, sends the same request, and prints the same stdout and `--json` output and exit code. It
additionally prints one deprecation line on **stderr only**, naming `hadron coding pr <verb>`. Scripts that
read stdout are unaffected; scripts that treat any stderr output as a failure should move to the new path.

The alias will be removed in a later release, once the role instructions that name it are rewritten.
