# Verify-then-wake in the host poller (hadron-cli#3740)

Design as built. Server half: hadron-server#6262 (the host-key reads). Ruling: Holger, 2026-12-08, on hadron-server#6057. Most stall alarms are false positives, so the host first checks that the worker really is stalled, and only then wakes it.

## What it does

When the host poller (`team host run`) reads a due TASK wake whose reason is an `ALARM` of type `stall.*` or `alarm.dark-worker`, it may check the alarm's **subject worker**. It does so only when that worker is held by this host. The check looks at the subject's own terminal, and the worker is woken only if it really looks stalled.

- The alarm's own wake to the owner chain is delivered unchanged (cor:agt:050:19). The check is queued after it, on the subject's delivery chain.
- There is one check per alarm event. The same alarm rides the wake of every chain position it woke.
- MENTION, TICK and STOP reasons never start a check. An alarm with no subject starts none either: the subject is never guessed from the task's current assignee.

## Layers

| Layer | File | Job |
|---|---|---|
| Trigger | `internal/hostpoller/stall.go` | Picks out the stall alarms (`stallTargets`), resolves the subject to a recipient on this host, reads the window once per step, and enqueues `checkStall` on the subject's chain. Holds the skip set (`StallExemptStanding`). |
| Verifier | `internal/delivery/stall.go` | Runs under the worker's delivery lock. It reads fresh evidence: the terminal is identified and bound to the worker, the input is empty, there is idle proof, and Orca's `lastOutputAt` is older than the window. Only then does it type the one fixed line (`StallWakeText`). |
| Server adapter | `internal/cmd/team/host_wakes.go`, `host_stall.go` | Maps `DueTaskReason.alarm` onto `TaskReason.AlarmType` / `SubjectWorkerID`. `hostStallSource` reads the window and one worker's standing. |
| Wiring | `internal/cmd/team/host_delivery.go` | `wireDelivery` calls `EnableStallChecks`, so the checks run only while wakes are on. |

## Verdicts (host-side only)

`NOT_STALLED`, `WOKEN`, `HELD_BUSY`, `HELD_UNKNOWN`, `HELD_DRAFT`, `HELD_UNCONFIRMED`, `SKIPPED_EXEMPT`.

Each verdict is recorded once per alarm event under `<state>/delivery/stalls` (mode 0600). It holds codes and numbers only, never terminal text.

- A `SENDING` record is written before the send. An interrupted send therefore reads back as `HELD_UNCONFIRMED` and is never retyped.
- A draft in the input is a hold. It is never cleared.
- Nothing is posted, and `NOT_STALLED` changes nothing on the server: it never clears an UNAVAILABLE mark.

## Server reads (host key, no worker session)

| Read | Document | Fields |
|---|---|---|
| Which alarm, about whom | `DueWakes` | `task.alarm { type subjectWorker { id name } }` |
| The window | `HostAlarmWindow` | `hostDesiredState.hostAlarmWindowSeconds`. It must lie in 300..86400 (cor:agt:070:11); a value outside that range is refused. |
| The skip set | `HostStallStanding` | One row via the `worker` selector: `reason`, `wouldBeReason`, `lifecycle`, `openSessionId`, `dormant`, `wakePausedUntil` |

The skip set is any of:
- the worker is not listed on this host;
- the worker is dormant;
- a wake pause is still running (an unreadable pause also counts as held);
- the reason or the would-be reason is RETIRED, PAUSED, HALTED, LEAVE_ALONE, TEAM_PAUSED, RESETTING or NO_OPEN_TASK;
- the worker is short-lived and has no open session.

The would-be reason is read because LEAVE_ALONE and SWEEP_OFF mask the reason underneath.

### Compatibility

A server without #6262 rejects `alarm` at validation. The wake read then falls back to `DueWakesNoAlarm`, which is the same selection without the field, converted field for field. The fallback is pinned and retried every `refusedReprobeEvery`. Every wake is still delivered, and no check starts. Any other refusal is the read's own error and never triggers the fallback.

`HostAlarmWindow` and `HostStallStanding` fail closed on such a server: nothing is typed and no verdict is recorded.

## Out of scope (Holger's rulings, via Fiona; each becomes its own issue)

- **`alarm.dark-worker`.** It has no task, so it never arrives as a TASK wake. The trigger accepts the type, but today it only ever sees task-bound stall alarms.
- **Cross-host assignee.** The ALARM wake goes to the owner's host lane, so a stalled subject on another host is not checked.

## Spec

The relevant rules are cor:agt:050:19, 060:07, 060:11, 070:04, 070:11, 080:03, 080:07, 080:11, 080:23 and 100:05.

The window as a host-key read relies on Proposed cor:agt:070:04. Victor is adding it and routing it to Holger; the build does not wait. The wake text is Proposed (Holger to confirm), and that does not hold the build either.
