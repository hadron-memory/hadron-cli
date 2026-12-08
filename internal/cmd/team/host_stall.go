package team

// Verify-then-wake's server reads (hadron-cli#3740, hadron-server#6262):
// the App's host alarm window and one worker's standing for the skip set,
// both with the host key and without a worker session (cor:agt:070:04).
// Any failure, a server without #6262 included, is an error: the poller
// then types nothing and records no verdict.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
)

// Bounds of hostAlarmWindowSeconds (cor:agt:070:11). A value outside them
// breaks the contract and judges nothing.
const (
	minAlarmWindowSeconds = 300
	maxAlarmWindowSeconds = 86400
)

// hostStallSource is hostpoller.StallSource over the host key. hostID is
// read per call: the poller learns it at registration.
type hostStallSource struct {
	srv    *hostServer
	hostID func() string
}

var errNoHostID = errors.New("this host is not registered yet")

func (s hostStallSource) AlarmWindow(ctx context.Context) (time.Duration, error) {
	host := s.hostID()
	if host == "" {
		return 0, errNoHostID
	}
	resp, err := gen.HostAlarmWindow(api.WithoutSession(ctx), s.srv.client, s.srv.app, host)
	if err != nil {
		return 0, api.MapError(err)
	}
	st := resp.HostDesiredState
	if st == nil || st.HostId != host {
		return 0, errors.New("the alarm window read returned no matching host")
	}
	sec := st.HostAlarmWindowSeconds
	if sec < minAlarmWindowSeconds || sec > maxAlarmWindowSeconds {
		return 0, fmt.Errorf("the alarm window %ds is outside %d..%d", sec, minAlarmWindowSeconds, maxAlarmWindowSeconds)
	}
	return time.Duration(sec) * time.Second, nil
}

func (s hostStallSource) StallExempt(ctx context.Context, workerID string) (bool, error) {
	host := s.hostID()
	if host == "" {
		return false, errNoHostID
	}
	resp, err := gen.HostStallStanding(api.WithoutSession(ctx), s.srv.client, s.srv.app, host, workerID)
	if err != nil {
		return false, api.MapError(err)
	}
	st := resp.HostDesiredState
	if st == nil || st.HostId != host {
		return false, errors.New("the standing read returned no matching host")
	}
	standing := hostpoller.WorkerStanding{}
	for _, row := range st.Workers {
		if row == nil || row.WorkerId != workerID || standing.Listed {
			return false, errors.New("the standing read returned a worker it did not name, or twice")
		}
		standing = standingFrom(row, s.srv.clock())
	}
	return hostpoller.StallExemptStanding(standing), nil
}

// standingFrom maps one desired-state row. A wake pause that has already
// run out does not hold; one the build cannot read holds (no guess either
// way would be safe, and skipping is the side that types nothing).
func standingFrom(row *gen.HostStallStandingHostDesiredStateWorkersWorkerDesiredState, now time.Time) hostpoller.WorkerStanding {
	out := hostpoller.WorkerStanding{
		Listed:      true,
		Reason:      string(row.Reason),
		ShortLived:  row.Lifecycle == gen.AgentLifecycleShortLived,
		OpenSession: row.OpenSessionId != nil && *row.OpenSessionId != "",
		Dormant:     row.Dormant,
	}
	if row.WouldBeReason != nil {
		out.WouldBeReason = string(*row.WouldBeReason)
	}
	if row.WakePausedUntil != nil {
		until, err := time.Parse(time.RFC3339, *row.WakePausedUntil)
		out.WakePaused = err != nil || until.After(now)
	}
	return out
}
