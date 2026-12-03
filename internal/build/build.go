// Package build holds version metadata stamped at build time via
// -ldflags (see Makefile and .goreleaser.yaml).
package build

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
	// Channel is stamped "release" by the release pipeline (.goreleaser.yaml)
	// and by nothing else, so `hadron upgrade` can tell a release archive or
	// cask build from a `make build` that also carries a plain version
	// (cli#3434). Empty everywhere else.
	Channel = ""
)
