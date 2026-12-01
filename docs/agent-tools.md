# Adding a host agent tool

A tool is a built-in local integration, not an arbitrary command supplied by the platform. Adding one requires a fixed launch template and first-session binding, account selection and its environment variable, delivery and idle-screen detection rules, and a settings check where the tool needs one. Document whether context size, usage and reset measurements are supported; unsupported operations must report that they are unavailable rather than infer a value. Add focused launch, account, screen and refusal tests and update host doctor and the accounts-file documentation. A tool addition needs no server change.

The accounts file accepts `tool: claude-code` or `tool: codex`. Without the key, `claude`, `glm` and `kimi` imply Claude Code and `codex` implies Codex. Other families must name a tool. `program` remains an optional host-local absolute path; it does not define a new launch template.
