package cmdutil

import (
	"fmt"
	"io"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// cli#3645 (hadron-server#5525, merged as #6037; cor:acl:140:01): the OTHER
// install doors — `app install` (createApp), `agent import publish`,
// `agent subscription add` (createAgentOrgGrant) and `agent clone` — show the
// grant-request report their successor mutations (`<op>WithGrantReport`)
// return. install_grants.go renders the report of installAgentIntoApp; this
// file reuses its DTO and adds what those paths need beyond it:
//
//   - the report covers ONLY the Apps the caller manages, so an empty report is
//     never worded as "no requests" and never proves nothing was written;
//   - skipped entries are shown with their reasons, because the report is the
//     only copy of them (nothing else records a skip);
//   - the write has already committed when the report is read, so a report this
//     CLI cannot fully read (a reason it does not know, or none at all) is
//     rendered or flagged, never turned into a failure of the write — a
//     failed exit would invite the retry that double-creates;
//   - a server that predates the successors is served by the legacy mutation,
//     chosen ONLY by an unknown-operation validation error (see
//     WithGrantReportFallback).

// GrantReportStatus says where a command's grant-request report came from.
const (
	// GrantReportReported: the successor mutation answered with a report.
	GrantReportReported = "reported"
	// GrantReportUnavailable: the server predates the successor mutation, so
	// the legacy one ran and nothing is known about the grant requests.
	GrantReportUnavailable = "unavailable"
	// GrantReportMissing: the successor answered without its non-null report, a
	// contract break; the write is reported as it committed.
	GrantReportMissing = "missing"
)

// GrantReportSource is what every generated per-operation report type shares,
// promoted from the GrantReportFields fragment.
type GrantReportSource interface {
	GetWritten() []*gen.GrantReportFieldsWrittenInstallGrantWritten
	GetAlreadyPending() []*gen.GrantReportFieldsAlreadyPendingInstallGrantWritten
	GetSkipped() []*gen.GrantReportFieldsSkippedInstallGrantSkipped
}

// GrantReportOutcome is the part of a command's DTO that carries the report:
// embed it, and the --json shape gains grantRequestsStatus and (when a report
// came back) grantRequests.
type GrantReportOutcome struct {
	Status string                   `json:"grantRequestsStatus"`
	Report *InstallGrantRequestsDTO `json:"grantRequests,omitempty"`
}

// GrantReportFrom converts a successor's report into the outcome. A nil report
// is GrantReportMissing, not an empty report.
func GrantReportFrom[R any, P interface {
	*R
	GrantReportSource
}](r P) GrantReportOutcome {
	if r == nil {
		return GrantReportOutcome{Status: GrantReportMissing}
	}
	dto := &InstallGrantRequestsDTO{
		Written:        []InstallGrantWrittenDTO{},
		AlreadyPending: []InstallGrantWrittenDTO{},
		Skipped:        []InstallGrantSkippedDTO{},
	}
	for _, w := range r.GetWritten() {
		if w != nil {
			dto.Written = append(dto.Written, InstallGrantWrittenDTO{GrantID: w.GrantId, RequestNodeID: w.RequestNodeId, AppID: w.AppId})
		}
	}
	for _, w := range r.GetAlreadyPending() {
		if w != nil {
			dto.AlreadyPending = append(dto.AlreadyPending, InstallGrantWrittenDTO{GrantID: w.GrantId, RequestNodeID: w.RequestNodeId, AppID: w.AppId})
		}
	}
	for _, s := range r.GetSkipped() {
		if s != nil {
			dto.Skipped = append(dto.Skipped, InstallGrantSkippedDTO{Reason: string(s.Reason), RequestNodeID: s.RequestNodeId, AppID: s.AppId})
		}
	}
	return GrantReportOutcome{Status: GrantReportReported, Report: dto}
}

// GrantReportUnavailableOutcome is the outcome after the legacy fallback.
func GrantReportUnavailableOutcome() GrantReportOutcome {
	return GrantReportOutcome{Status: GrantReportUnavailable}
}

// WithGrantReportFallback runs the successor mutation, and the legacy one ONLY
// when the server rejects the successor's name as an unknown field: the
// framework's own pre-execution refusal, read from the rejected-field position
// (api.IsFrameworkValidationOnlyFor), never from a quoted name anywhere in the
// text. After that refusal nothing ran, so the legacy mutation cannot
// double-create. An execution error of the successor — a typed refusal, a
// transport failure, an unusable answer — is returned as it is: the write may
// have committed, so there is NO fallback and no retry (a second create would
// duplicate it). fellBack tells the caller to word the missing report.
func WithGrantReportFallback[T any](successorField string, successor, legacy func() (T, error)) (res T, fellBack bool, err error) {
	res, err = successor()
	if err == nil {
		return res, false, nil
	}
	// The document also selects the report fragment, whose appId (hadron-server
	// #6037) and report type (#5526) a server older than the successor may lack
	// too: the framework answers all of it in one validation envelope, still
	// before anything ran. Only those names widen the predicate, and the
	// successor itself must be among the rejected fields.
	if !api.IsFrameworkValidationRejectingSuccessor(err, successorField, []string{"appId"}, []string{"InstallGrantRequestsReport", "InstallGrantWritten", "InstallGrantSkipped"}) {
		return res, false, err
	}
	res, err = legacy()
	return res, true, err
}

// grantSkipGloss is the gloss of one skip reason; a reason this CLI does not
// know (a server newer than it) is passed through and flagged, because the
// write behind it has already committed.
func grantSkipGloss(reason string) string {
	if g, ok := installGrantSkipGlosses[reason]; ok {
		return g
	}
	return "a reason this CLI does not know; the server's value is shown unchanged"
}

// WriteGrantReportOutcome renders the human form after a command's own line.
// Its wording never says the agent had no requests: the report covers only
// the Apps the caller manages.
func WriteGrantReportOutcome(w io.Writer, o GrantReportOutcome) error {
	switch o.Status {
	case GrantReportUnavailable:
		_, err := fmt.Fprintln(w, "grant requests: no report from this server (it predates the grant-request report), so nothing is known about the Agent's grant requests")
		return err
	case GrantReportMissing:
		_, err := fmt.Fprintln(w, "grant requests: the server sent no report (a contract break, not an empty report); check the Agent's grant requests before relying on this install")
		return err
	}
	r := o.Report
	if r == nil {
		return nil
	}
	if len(r.Written) == 0 && len(r.AlreadyPending) == 0 && len(r.Skipped) == 0 {
		_, err := fmt.Fprintln(w, "grant requests: none reported (the report covers only the Apps you manage, so this does not mean nothing was written)")
		return err
	}
	if _, err := fmt.Fprintf(w, "grant requests: %d written, %d already pending, %d skipped (only the Apps you manage are covered)\n",
		len(r.Written), len(r.AlreadyPending), len(r.Skipped)); err != nil {
		return err
	}
	for _, x := range r.Written {
		if _, err := fmt.Fprintf(w, "  written (pending, allows nothing until a person signs it): grant %s from request node %s%s\n",
			output.SanitizeLine(x.GrantID), output.SanitizeLine(x.RequestNodeID), inApp(x.AppID)); err != nil {
			return err
		}
	}
	for _, x := range r.AlreadyPending {
		if _, err := fmt.Fprintf(w, "  already pending: grant %s from request node %s%s\n",
			output.SanitizeLine(x.GrantID), output.SanitizeLine(x.RequestNodeID), inApp(x.AppID)); err != nil {
			return err
		}
	}
	for _, x := range r.Skipped {
		if _, err := fmt.Fprintf(w, "  skipped: %s — %s (request node %s stays as it was%s; this report is the only record of the skip)\n",
			output.SanitizeLine(x.Reason), output.SanitizeLine(grantSkipGloss(x.Reason)), output.SanitizeLine(x.RequestNodeID), inAppPlain(x.AppID)); err != nil {
			return err
		}
	}
	return nil
}

func inApp(appID string) string {
	if appID == "" {
		return ""
	}
	return " in App " + output.SanitizeLine(appID)
}

func inAppPlain(appID string) string {
	if appID == "" {
		return ""
	}
	return ", in App " + output.SanitizeLine(appID)
}
