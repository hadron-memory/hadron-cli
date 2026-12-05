package cmdutil

import (
	"fmt"
	"io"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// cli#3377 (hadron-server#5526, issue #4175, cor:acl:140:01): what an install
// did with the Agent's grant requests. A request allows nothing until a person
// signs the grant it produces, so an installer who skips this report silently
// loses the Agent's requested capabilities — the report is why both
// installAgentIntoApp call sites (`app agent add` and `agent create
// --install-into`) render it, and why the OTHER install paths (createApp,
// imports; hadron-server#5525) printed nothing about grants until cli#3645:
// they now use the successor mutations (grant_report.go), and no output there
// may suggest a missing or empty report means "no requests".

// installGrantReport aliases the generated report type (the name genqlient
// composes is unusable at call sites).
type installGrantReport = gen.InstallAgentIntoAppInstallAgentIntoAppInstallAgentIntoAppPayloadGrantRequestsInstallGrantRequestsReport

// InstallGrantWrittenDTO is one request the install turned into — or found as —
// a pending grant.
type InstallGrantWrittenDTO struct {
	GrantID       string `json:"grantId"`
	RequestNodeID string `json:"requestNodeId"`
	// AppID is the App the request was evaluated in; set by the successor
	// mutations' reports (cli#3645), absent from the install path's.
	AppID string `json:"appId,omitempty"`
}

// InstallGrantSkippedDTO is one request that got no grant, and why: the
// server's own reason value, passed through unchanged.
type InstallGrantSkippedDTO struct {
	Reason        string `json:"reason"`
	RequestNodeID string `json:"requestNodeId"`
	AppID         string `json:"appId,omitempty"`
}

// InstallGrantRequestsDTO is the stable --json shape of the report: three
// bucket arrays, empty ones rendered as [] and never null.
type InstallGrantRequestsDTO struct {
	Written        []InstallGrantWrittenDTO `json:"written"`
	AlreadyPending []InstallGrantWrittenDTO `json:"alreadyPending"`
	Skipped        []InstallGrantSkippedDTO `json:"skipped"`
}

// installGrantSkipGlosses carries one stable gloss per InstallGrantSkipReason,
// worded from the schema's own descriptions so a reader can act on the line.
// The VALUE itself always passes through unchanged; only an unmapped value —
// a server newer than this CLI — is refused, loudly, never rendered as a
// blank skip row.
var installGrantSkipGlosses = map[string]string{
	string(gen.InstallGrantSkipReasonActionNotRegistered): "the action it names is not (or no longer) registered",
	string(gen.InstallGrantSkipReasonNotAllowed):          "the grant writer refused it for another reason",
	string(gen.InstallGrantSkipReasonNoAction):            "the request names no action",
	string(gen.InstallGrantSkipReasonRequestUnreadable):   "it sits in an encrypted system memory, so its terms cannot be read",
	string(gen.InstallGrantSkipReasonTermsInvalid):        "its terms cannot be written as a grant",
	string(gen.InstallGrantSkipReasonValuesInvalid):       "its values do not fit the action's declared parameters",
}

// InstallGrantRequestsFrom converts the generated report into the stable DTO,
// refusing the two shapes that must never render as ordinary output: an
// absent report (grantRequests is InstallGrantRequestsReport! on the server,
// so absence is a contract break, not "the agent had no requests") and an
// unmapped skip reason (a server newer than this CLI).
func InstallGrantRequestsFrom(r *installGrantReport) (*InstallGrantRequestsDTO, error) {
	if r == nil {
		return nil, exitcode.Newf(exitcode.Error,
			"server returned no grant-requests report (grantRequests is non-null on the server; this is a contract break, not an empty report)")
	}
	dto := &InstallGrantRequestsDTO{
		Written:        []InstallGrantWrittenDTO{},
		AlreadyPending: []InstallGrantWrittenDTO{},
		Skipped:        []InstallGrantSkippedDTO{},
	}
	for _, w := range r.Written {
		if w == nil {
			continue
		}
		dto.Written = append(dto.Written, InstallGrantWrittenDTO{GrantID: w.GrantId, RequestNodeID: w.RequestNodeId})
	}
	for _, w := range r.AlreadyPending {
		if w == nil {
			continue
		}
		dto.AlreadyPending = append(dto.AlreadyPending, InstallGrantWrittenDTO{GrantID: w.GrantId, RequestNodeID: w.RequestNodeId})
	}
	for _, s := range r.Skipped {
		if s == nil {
			continue
		}
		if _, known := installGrantSkipGlosses[string(s.Reason)]; !known {
			return nil, exitcode.Newf(exitcode.Error,
				"unknown InstallGrantSkipReason %q on skipped request node %s (a server newer than this CLI); refusing to render it as a blank row",
				string(s.Reason), s.RequestNodeId)
		}
		dto.Skipped = append(dto.Skipped, InstallGrantSkippedDTO{Reason: string(s.Reason), RequestNodeID: s.RequestNodeId})
	}
	return dto, nil
}

// WriteInstallGrantRequests renders the report's human form. Written grants
// are PENDING grants (cor:acl:140:07) — they allow nothing until a person
// signs them, and the line says so; skipped requests stay readable where they
// were, and the line says that too.
func WriteInstallGrantRequests(w io.Writer, r *InstallGrantRequestsDTO) error {
	if len(r.Written) == 0 && len(r.AlreadyPending) == 0 && len(r.Skipped) == 0 {
		_, err := fmt.Fprintln(w, "grant requests: none reported (the report covers only the Apps you manage, so this does not mean nothing was written)")
		return err
	}
	if _, err := fmt.Fprintf(w, "grant requests: %d written, %d already pending, %d skipped\n",
		len(r.Written), len(r.AlreadyPending), len(r.Skipped)); err != nil {
		return err
	}
	for _, x := range r.Written {
		if _, err := fmt.Fprintf(w, "  written (pending, allows nothing until a person signs it): grant %s from request node %s\n",
			output.SanitizeLine(x.GrantID), output.SanitizeLine(x.RequestNodeID)); err != nil {
			return err
		}
	}
	for _, x := range r.AlreadyPending {
		if _, err := fmt.Fprintf(w, "  already pending: grant %s from request node %s\n",
			output.SanitizeLine(x.GrantID), output.SanitizeLine(x.RequestNodeID)); err != nil {
			return err
		}
	}
	for _, x := range r.Skipped {
		if _, err := fmt.Fprintf(w, "  skipped: %s — %s (request node %s stays as it was)\n",
			output.SanitizeLine(x.Reason), output.SanitizeLine(installGrantSkipGlosses[x.Reason]), output.SanitizeLine(x.RequestNodeID)); err != nil {
			return err
		}
	}
	return nil
}
