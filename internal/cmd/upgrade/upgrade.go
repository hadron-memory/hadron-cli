// Package upgrade implements `hadron upgrade` (cli#3434): it prints how to
// upgrade THIS installation, and changes nothing. It never downloads or
// replaces the binary (self-update is out of scope), never signs in and never
// calls a Hadron server. The one request it makes is an unauthenticated
// lookup of the latest release on GitHub.
package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/build"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

const (
	repoURL     = "https://github.com/hadron-memory/hadron-cli"
	releasesURL = repoURL + "/releases"
	// cosignURL is the README's signature-verification step for the release
	// archives; the printed archive commands check the checksum, this checks
	// the checksum manifest's signature.
	cosignURL = repoURL + "#release-archives-macos-linux-windows"
	goModule  = "github.com/hadron-memory/hadron-cli/cmd/hadron"
	// modulePath is this module, as a binary's build info names it.
	modulePath = "github.com/hadron-memory/hadron-cli"

	// The tap the cask comes from (README "Homebrew (macOS)").
	brewTapCask = "hadron-memory/hadron-cli/hadron"

	lookupTimeout = 5 * time.Second
	maxLookupBody = 1 << 20
)

// ReleaseAPIURL is GitHub's latest-release endpoint for this repository. A
// variable only so tests can point the lookup at a fake server.
var ReleaseAPIURL = "https://api.github.com/repos/hadron-memory/hadron-cli/releases/latest"

// ReleaseChannel is build.Channel's value in a release-pipeline build.
const ReleaseChannel = "release"

// Install methods, as --json's `method` names them.
const (
	MethodHomebrew       = "homebrew"
	MethodGoInstall      = "go-install"
	MethodReleaseArchive = "release-archive"
	MethodUnknown        = "unknown"
)

// plainRelease is a plain release version: MAJOR.MINOR.PATCH, digits only, no
// leading zeros, an optional leading v and nothing else (no pre-release,
// build metadata or `git describe` suffix). Only such a value is ever put into
// a printed command (acceptance 7).
var plainRelease = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Env is everything the command reads from the world, so tests can fake each
// part: no test needs the network or touches an install.
type Env struct {
	Version string // the running build's version (build.Version)
	// Channel is build.Channel: ReleaseChannel only in a release-pipeline build.
	Channel string
	// GoModuleSum is the module checksum in the binary's build info. `go install
	// <module>@<version>` builds from the module proxy and records it; a build
	// from a checkout (go build, go install ., make build) records none.
	GoModuleSum string
	GOOS        string
	GOARCH      string
	// Executable returns the path of the running executable with symlinks
	// resolved, or an error when it cannot be told.
	Executable func() (string, error)
	// LatestRelease returns the latest release's version (no leading v), or an
	// error when it cannot be looked up or is not a plain release version.
	LatestRelease func(ctx context.Context) (string, error)
}

// DefaultEnv reads the real process and environment, and asks GitHub through
// client: the Factory's plain HTTP client, which carries no credential (the
// bearer token is added only inside the GraphQL client, never here).
func DefaultEnv(client *http.Client) Env {
	return Env{
		Version:     build.Version,
		Channel:     build.Channel,
		GoModuleSum: goModuleSum(),
		GOOS:        runtime.GOOS,
		GOARCH:      runtime.GOARCH,
		Executable: func() (string, error) {
			p, err := os.Executable()
			if err != nil {
				return "", err
			}
			return filepath.EvalSymlinks(p)
		},
		LatestRelease: func(ctx context.Context) (string, error) {
			return lookupLatestRelease(ctx, client)
		},
	}
}

type optionDTO struct {
	Method   string   `json:"method"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
}

type upgradeDTO struct {
	CurrentVersion string      `json:"currentVersion"`
	LatestVersion  *string     `json:"latestVersion"`
	LatestURL      *string     `json:"latestUrl"`
	ReleasesURL    string      `json:"releasesUrl"`
	UpToDate       *bool       `json:"upToDate"`
	LookupError    *string     `json:"lookupError"`
	OS             string      `json:"os"`
	Arch           string      `json:"arch"`
	Method         string      `json:"method"`
	Executable     *string     `json:"executable"`
	Shell          string      `json:"shell"`
	Commands       []string    `json:"commands"`
	Options        []optionDTO `json:"options"`
}

// NewCmdUpgrade builds `hadron upgrade` against the real world.
func NewCmdUpgrade(f *cmdutil.Factory) *cobra.Command {
	return NewCmdUpgradeWith(f, func() Env { return DefaultEnv(f.HTTPClient) })
}

// NewCmdUpgradeWith builds the command with the given environment, read when
// the command runs.
func NewCmdUpgradeWith(f *cmdutil.Factory, env func() Env) *cobra.Command {
	return &cobra.Command{
		Use:   "upgrade",
		Short: "Print how to upgrade this hadron installation",
		Long: `Print the steps that upgrade this hadron installation. It only prints:
nothing is downloaded, replaced or written, and it needs no sign-in or Hadron
server.

It shows the installed version, the latest release (looked up on GitHub,
without any Hadron credential) and the steps for how this copy was installed.
That is told only from what the build itself records (the Homebrew Caskroom
path, the release pipeline's stamp, a go install's module checksum), never
guessed from a version or a directory:

  Homebrew         brew upgrade --cask hadron
  go install       go install github.com/hadron-memory/hadron-cli/cmd/hadron@latest
  release archive  commands that download the archive and checksums.txt, stop
                   unless the checksum matches, then replace the binary at
                   its current path
  cannot tell      every option above; it picks none (a source or make build,
                   or an archive of a release older than this command)

A go install or source build reports version 'dev', so it is never called
current. If the latest release cannot be looked up (offline, rate limited),
the steps and the releases page are still printed and the latest version is
shown as unknown; the exit code is still 0.

Commands are POSIX shell; on Windows run them from Git Bash (WSL names the
drive /mnt/c, so the printed C:/ path needs converting there). --json
gives the same facts and commands as data.`,
		Example: `  hadron upgrade
  hadron upgrade --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dto := plan(cmd.Context(), env())
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				return render(w, dto)
			})
		},
	}
}

// plan works out everything the command reports. It never fails: what cannot
// be told is reported as unknown.
func plan(ctx context.Context, env Env) upgradeDTO {
	dto := upgradeDTO{
		CurrentVersion: env.Version,
		ReleasesURL:    releasesURL,
		OS:             env.GOOS,
		Arch:           env.GOARCH,
		Shell:          "posix",
		Commands:       []string{},
		Options:        []optionDTO{},
	}

	latest, err := lookup(ctx, env)
	if err != nil {
		msg := err.Error()
		dto.LookupError = &msg
	} else {
		url := releasesURL + "/tag/v" + latest
		dto.LatestVersion, dto.LatestURL = &latest, &url
		if current, ok := releaseVersion(env.Version); ok {
			upToDate := compareVersions(current, latest) >= 0
			dto.UpToDate = &upToDate
		}
	}

	exe := executablePath(env)
	if exe != "" {
		dto.Executable = &exe
	}
	dto.Method = detect(env, exe)

	if dto.UpToDate != nil && *dto.UpToDate {
		return dto // nothing to upgrade: no steps
	}
	if dto.Method == MethodUnknown {
		for _, m := range []string{MethodHomebrew, MethodGoInstall, MethodReleaseArchive} {
			dto.Options = append(dto.Options, steps(m, env, dto.LatestVersion, exe))
		}
		return dto
	}
	opt := steps(dto.Method, env, dto.LatestVersion, exe)
	dto.Options = append(dto.Options, opt)
	dto.Commands = opt.Commands
	return dto
}

func lookup(ctx context.Context, env Env) (string, error) {
	if env.LatestRelease == nil {
		return "", errors.New("no release lookup")
	}
	v, err := env.LatestRelease(ctx)
	if err != nil {
		return "", err
	}
	// Checked here too, whatever the lookup did: a value that is not a plain
	// release version never reaches a printed command (acceptance 7).
	if _, ok := releaseVersion(v); !ok {
		return "", errors.New("the latest release is not a plain release version")
	}
	return strings.TrimPrefix(v, "v"), nil
}

// lookupLatestRelease asks GitHub for the latest release. It sends no Hadron
// token, server address or config: only Accept and User-Agent headers.
func lookupLatestRelease(ctx context.Context, client *http.Client) (string, error) {
	if client == nil {
		client = &http.Client{}
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ReleaseAPIURL, nil)
	if err != nil {
		return "", fmt.Errorf("could not build the release lookup: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "hadron-cli")
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("could not reach GitHub")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// 403/429 is GitHub's rate limit; the body is not echoed.
		return "", fmt.Errorf("GitHub answered HTTP %d", resp.StatusCode)
	}
	var body struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxLookupBody)).Decode(&body); err != nil {
		return "", errors.New("GitHub's answer was not a release")
	}
	if _, ok := releaseVersion(body.TagName); !ok {
		return "", errors.New("the latest release is not a plain release version")
	}
	return strings.TrimPrefix(body.TagName, "v"), nil
}

// releaseVersion parses a plain release version into its three numbers.
func releaseVersion(v string) ([3]int, bool) {
	m := plainRelease.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, false
	}
	var out [3]int
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func compareVersions(a [3]int, latest string) int {
	b, _ := releaseVersion(latest)
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// executablePath is the resolved path of the running executable, or "" when it
// cannot be told or carries a control character (such a path is never put
// into a printed command; the commands then ask for the path instead).
func executablePath(env Env) string {
	if env.Executable == nil {
		return ""
	}
	p, err := env.Executable()
	if err != nil || p == "" {
		return ""
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return p
}

// detect tells the install method only from provenance the build itself
// carries, never from a version string or a directory alone: a `make build` at
// a tag also stamps a plain version, and a `go build -o ~/go/bin/hadron` also
// sits in GOBIN reporting dev (cli#3644 local F1). Anything else is unknown.
func detect(env Env, exe string) string {
	// Without the path a cask install cannot be ruled out, and the cask ships
	// the same release-stamped binary as the archives.
	if exe == "" {
		return MethodUnknown
	}
	// The cask installs into Homebrew's Caskroom and links from its bin; the
	// path is resolved, so the link's target is what we see. Read first: the
	// cask ships the release pipeline's binary, which is also release-stamped.
	if strings.Contains(filepath.ToSlash(exe), "/Caskroom/hadron/") {
		return MethodHomebrew
	}
	// Only the release pipeline stamps the channel; it ships the cask (above)
	// and the archives.
	if _, ok := releaseVersion(env.Version); ok && env.Channel == ReleaseChannel {
		return MethodReleaseArchive
	}
	// A go install from the module proxy is unstamped (dev) and records the
	// module's checksum, wherever GOBIN points.
	if env.Version == "dev" && env.GoModuleSum != "" {
		return MethodGoInstall
	}
	return MethodUnknown
}

// goModuleSum is the checksum of this module in the running binary's build
// info, or "" when it has none (any build from a checkout).
func goModuleSum() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok || bi.Main.Path != modulePath {
		return ""
	}
	return bi.Main.Sum
}

// shQuote quotes s for a POSIX shell: single quotes, with each ' written as '\”.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func steps(method string, env Env, latest *string, exe string) optionDTO {
	opt := optionDTO{Method: method, Commands: []string{}, Notes: []string{}}
	switch method {
	case MethodHomebrew:
		opt.Commands = append(opt.Commands, "brew upgrade --cask hadron")
		opt.Notes = append(opt.Notes,
			"If brew refuses to load the cask from an untrusted tap (Homebrew 7.0 and later), run this once, then upgrade again: brew trust --cask "+brewTapCask)
	case MethodGoInstall:
		opt.Commands = append(opt.Commands, "go install "+goModule+"@latest")
		opt.Notes = append(opt.Notes,
			"A go install build reports version 'dev', so this command cannot tell whether it is current.")
	case MethodReleaseArchive:
		opt.Commands = archiveCommands(env, latest, exe)
		opt.Notes = append(opt.Notes,
			"The checksum line stops the commands before anything is replaced if the archive does not match checksums.txt.",
			"To also verify the signature of checksums.txt, follow the cosign step: "+cosignURL)
		if env.GOOS == "windows" {
			opt.Notes = append(opt.Notes,
				"Run these from Git Bash, which takes the C:/ path as printed.",
				"In WSL the drive is /mnt/c: replace the path on the cp line with the one wslpath -u prints for it.",
				"In PowerShell, download the zip and checksums.txt from the release, compare Get-FileHash with checksums.txt, and replace hadron.exe yourself.")
		}
	}
	return opt
}

func archiveCommands(env Env, latest *string, exe string) []string {
	version := `V="${V:?set V to the release version from ` + releasesURL + `, for example 1.2.3}"`
	if latest != nil {
		version = "V=" + *latest // a plain release version (lookup checked it)
	}
	var target string
	var resolve []string
	if exe != "" {
		p := exe
		if env.GOOS == "windows" {
			p = strings.ReplaceAll(p, `\`, "/") // Git Bash takes C:/...; a backslash is an escape
		}
		target = shQuote(p)
	} else {
		// The commands cd into a temp directory before installing, so a relative
		// HADRON_PATH is made absolute against the caller's directory first (on
		// Windows a C:/... drive path is already absolute, for Git Bash; a POSIX
		// name like x:hadron is relative).
		target = `"$P"`
		abs := `/*`
		if env.GOOS == "windows" {
			abs = `/* | \\* | [A-Za-z]:[/\\]*` // Git Bash: a C:/ or C:\ drive path, or a backslash (UNC) path
		}
		resolve = []string{
			`  P="${HADRON_PATH:?set HADRON_PATH to the hadron binary to replace}"`,
			`  case "$P" in ` + abs + `) ;; *) P="$PWD/$P" ;; esac`,
		}
	}
	sum := "sha256sum -c -"
	if env.GOOS == "darwin" {
		sum = "shasum -a 256 -c -"
	}
	archive, extract, replace := "tar.gz", `tar -xzf "$F" hadron`, "install -m 755 hadron "+target
	if env.GOOS == "windows" {
		archive, extract, replace = "zip", `unzip -o "$F" hadron.exe`, "cp hadron.exe "+target
	}
	lines := []string{
		"(",
		"  set -e",
		"  " + version,
	}
	lines = append(lines, resolve...)
	return append(lines,
		"  F=hadron_${V}_"+env.GOOS+"_"+env.GOARCH+"."+archive,
		"  B="+releasesURL+"/download/v$V",
		`  cd "$(mktemp -d)"`,
		`  curl -fsSLO "$B/$F"`,
		`  curl -fsSLO "$B/checksums.txt"`,
		`  grep " $F\$" checksums.txt | `+sum,
		"  "+extract,
		"  "+replace,
		")",
	)
}

func methodLabel(m string) string {
	switch m {
	case MethodHomebrew:
		return "Homebrew"
	case MethodGoInstall:
		return "go install"
	case MethodReleaseArchive:
		return "release archive"
	}
	return "cannot tell"
}

func render(w io.Writer, d upgradeDTO) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Installed: hadron %s\n", d.CurrentVersion)
	if d.LatestVersion != nil {
		fmt.Fprintf(&b, "Latest:    %s (%s)\n", *d.LatestVersion, *d.LatestURL)
	} else {
		fmt.Fprintf(&b, "Latest:    unknown (%s); see %s\n", *d.LookupError, d.ReleasesURL)
	}
	fmt.Fprintf(&b, "Platform:  %s/%s\n", d.OS, d.Arch)
	if d.Executable != nil {
		fmt.Fprintf(&b, "Installed with: %s (%s)\n", methodLabel(d.Method), *d.Executable)
	} else {
		fmt.Fprintf(&b, "Installed with: %s (the executable's path cannot be told)\n", methodLabel(d.Method))
	}

	switch {
	case d.UpToDate != nil && *d.UpToDate:
		fmt.Fprintf(&b, "\nThis is the latest release; there is nothing to upgrade.\n")
	case d.Method == MethodUnknown:
		fmt.Fprintf(&b, "\nHow this copy was installed cannot be told, so pick the way you installed it.\n")
		for _, o := range d.Options {
			label := methodLabel(o.Method)
			if o.Method == MethodReleaseArchive {
				label = "a " + label
			}
			fmt.Fprintf(&b, "\nIf you installed it with %s:\n", label)
			writeOption(&b, o)
		}
	default:
		if d.CurrentVersion == "dev" {
			fmt.Fprintf(&b, "\nA 'dev' build cannot tell whether it is current.\n")
		}
		fmt.Fprintf(&b, "\nTo upgrade, run (POSIX shell):\n")
		writeOption(&b, d.Options[0])
	}
	if d.LatestVersion == nil {
		fmt.Fprintf(&b, "\nReleases: %s\n", d.ReleasesURL)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeOption(b *strings.Builder, o optionDTO) {
	b.WriteString("\n")
	for _, c := range o.Commands {
		fmt.Fprintf(b, "  %s\n", c)
	}
	for _, n := range o.Notes {
		fmt.Fprintf(b, "\n%s\n", n)
	}
}
