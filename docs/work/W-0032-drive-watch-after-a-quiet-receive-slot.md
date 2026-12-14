# W-0032 — Drive watch: a transmission after a quiet receive slot goes unwatched

**Status:** Opened 2026-12-14 on the operator's direction ("yes, open W-0032 and start the
diagnosis"), second in the backlog's functional order. Diagnosed from the code and the station's
`smd.log`, read only. **Way A ruled the same day** ("use your recommendation, count poll answers at
the arm gate"); **built tests first and committed the same day** ("commit both, then wait for
Codex's review"); **not yet reviewed, not at the station.** The criteria were built to as
drafted and remain open to the operator's and Codex's review.
**Outcome:** during an FT8 session on the station's rig, every transmission is watched for drive
when the meter is known to be answering, including one that follows a receive slot in which the
rig pushed no meter reading; a meter that answers nothing is still never reported as a dead
transmitter.

`W-0032` is an immutable identity. Its status may change, while priority and ranked position live
only in [`docs/backlog.md`](../backlog.md).

## What happened (station session, 2026-12-12)

At 13:37:00.300 CAT `smd.log` reads "bridge: drive detection went dark — a transmitter failure would
not be reported" (`armed` → `no_meter`, `tx_gen` 913, `meter_sel` PO). That transmission was the 73
to KG6DX, the fourth of the contact; the first three were watched (`drive_watch` `armed`, `tx_gen`
907, 909, 911). It was not watched, and its own meter record shows normal output throughout:
`keyed_ms` 13364, widest gap between meter readings 459 ms, PO peak 106. Recorded in the inbox the
same day; W-0029, *Part 9 at the station: the first operating session*, holds the session.

The log, which starts on 2026-07-16, holds three such transmissions out of 7,296 per-transmission
meter records (`bridge: ft8 tx meters`, with or without meter data):

| When (CAT) | `tx_gen` | The transmission's own meter | The one before |
| --- | --- | --- | --- |
| 2026-08-08 07:29:15 | 5 | PO peak 23, widest gap 274 ms; abandoned by the operator after 4 s | CQ, watched, ended 07:28:58 |
| 2026-09-15 11:37:15 | 1033 | PO peak 105, widest gap 1950 ms | CQ, watched, ended 11:36:58 |
| 2026-12-12 13:37:00 | 913 | PO peak 106, widest gap 459 ms | report, watched, ended 13:36:43 |

The shape is the same each time: a transmission keyed one receive slot (about 16 s) after a watched
one, with output present while keyed. In each case nothing was wrong with the transmitter; the watch
was simply not running.

## Why (the code; `internal/bridge/drivealarm.go`, `meters.go`, `meterpoll.go`)

1. **The arm gate.** `armDriveWatch` arms only if `meterSeenSinceTx` is set
   (`drivealarm.go:145`); otherwise it records `no_meter` and the transmission is not watched. The
   flag is cleared when each transmission is disarmed (`drivealarm.go:314`) and set by
   `noteMeterPush` (`:320`), which `observeMeter` calls only for a **pushed** meter frame, `RM0`
   (`meters.go:307`). The reason, in the code: with no evidence that the instrument is alive,
   silence means nothing, and alarming would blame the transmitter for a broken instrument
   (`drivealarm.go:36-42, 141-144`).
2. **Pushes come on change.** The rig pushes `RM0` unprompted in AI mode, and pushes on change; the
   code records this as measured on the station (2026-07-29 to 2026-08-08, `drivealarm.go:13-17`,
   `meters.go:298-301`). The same comments record the receive-time push at about 26 Hz
   (`drivealarm.go:37-39`). **Inference, not checked:** in a receive slot where the reading does not
   change, the rig pushes nothing, so the next transmission finds no evidence. The log does not
   record receive-time frames, so the 16.5 s between 13:36:43.819 and 13:37:00.300 cannot be
   examined.
3. **The meter was answering all the same.** The ADR 0064 poll (`RM4;RM5;` on the FTdx10) runs every
   250 ms by default throughout a live FT8 capture session, receive and transmit alike
   (`meterpoll.go:12-23, 67-69`). The bridge warns "ft8 meter poll answers missing" after eight
   unanswered polls in a row (`meterpoll.go:49, 150-157`); no such line appears on 2026-12-12 (the
   last is 2026-11-17), and the capture was live (a decode at 13:37:00.094). So the meter was
   answering reads through the quiet slot. Poll answers are deliberately not counted as
   instrument-alive evidence (`meters.go:293-303`): counted in the gap measurement, they would cap
   every measured silence at the poll's interval.
4. **What has changed since that rule.** Since 2026-08-08 the alarm itself takes the poll as a second
   witness: pushed silence past 3 s raises the alarm only if no poll has measured PO above zero in
   the same window (`drivealarm.go:527-550`). A dead drive still answers the poll, at zero, so it
   still alarms. The arm gate is the one place left where only a push counts.

**What went unprotected:** a drive collapse in a transmission after a quiet receive slot would not
have raised the drive alarm while keyed. It would have shown only afterwards, in that transmission's
meter record.

## Ways to do it (for the operator; not decided)

- **A — let a poll answer count at the arm gate only.** A poll answered since the last transmission
  counts as evidence that the instrument is alive, for the arming decision; the gap measurement
  stays push-only. Rigs without the poll (the FT-710 and IC-7300 definitions declare none) keep
  today's rule. Claude's recommendation: it uses evidence already arriving every 250 ms, adds no
  CAT traffic, and the alarm's second witness already treats the poll as a reading of RF.
- **B — arm late.** When the gate fails at the key, arm on the first meter evidence that arrives
  while keyed (a push or a poll answer), with silence measured from then. Catches a later collapse
  in the slot, but a drive that never comes up at all, after a quiet slot, stays unwatched unless
  poll answers count as in A.
- **C — ask once before keying.** With no evidence at the key, send one meter read and arm on its
  answer. Adds a CAT exchange at the moment of keying, which A does not need while the poll runs.
- **D — leave it.** Three in 7,296 transmissions, each logged as a warning; to miss a fault it needs
  a quiet receive slot followed by a collapse in the next slot.

## Acceptance criteria (drafted for A; built to; not ruled)

| # | Criterion | Nearest confusable outcome it must be distinguished from |
| --- | --- | --- |
| AC1 | On the FTdx10 in an FT8 session, a transmission that follows a receive slot with no pushed meter frame but answered polls is watched: its meter record reads `drive_watch` `armed` and no went-dark warning is logged. | A transmission reported as watched when nothing about the meter was known. |
| AC2 | With neither a push nor a poll answer since the previous transmission ended, the transmission is not watched and the went-dark warning is logged, as today. | A dead meter link reported as a dead transmitter. |
| AC3 | A drive that collapses (no push, polls answering at zero) in a transmission that followed a quiet receive slot raises the drive alarm within the existing 3 s. | A collapse after a quiet slot passing silently, as it would today. |
| AC4 | A poll answer received while the previous transmission was still keyed does not count for the next one; only evidence after its end does. | Evidence from one transmission arming the next. |
| AC5 | The widest-gap measurement, the alarm's two witnesses and their thresholds, and the behaviour of rigs without the poll are unchanged. | A fix that also changes what the alarm means. |

All five can be shown offline with the bridge's fake rig; none needs a transmission.

## Ruling (operator, 2026-12-14)

"check codex, use your recommendation, count poll answers at the arm gate": way A. The passive
check of question 2 was not asked for; the build rests on the station log and the code.

## Built (2026-12-14; tests first; committed)

- **The change.** A second flag, `meterAnsweredSinceTx` (`internal/bridge/service.go`), set in
  `observeMeter` by any meter tag other than the pushed `METER` (an answer to a meter read, of any
  value; `meters.go`), and read by `armDriveWatch` beside `meterSeenSinceTx`: either one arms the
  watch (`drivealarm.go`). It is cleared where the pushed flag is: at each transmission's disarm
  and at a reconnect (`resetMeterObservation`). The pushed flag, the gap measurement, the silence
  timer and the alarm's two witnesses are untouched; P4
  (`TestMeterPoll_AnswersDoNotFeedPushedStreamLiveness`) still holds, its message reworded to
  name the new flag.
- **Tests** (`internal/bridge/drivewatch_pollgate_test.go`):
  - PG1 (AC1, AC2): after a watched transmission, the next reads `armed` with no went-dark line when
    the poll answered in between, and `no_meter` with one went-dark line when nothing did.
  - PG2 (AC4): answers received while the previous transmission was keyed do not arm the next.
  - PG3 (AC3): a quiet receive slot, then a transmission with no push and the poll at zero, raises
    the drive alarm while keyed (no `TX0;` written before it).
  - PG4: answers from before a reconnect do not arm the next transmission.
  - AC5 rests on the untouched code and on the existing tests, P4 among them; rigs without the poll
    receive no answers, so they keep the pushed-only rule.
- **RED first:** against the old code PG1's first row and PG3 failed for the claimed reason
  (`no_meter`; no alarm in 1 s); PG2 and PG4 passed, being guards.
- **Reversion proofs** (in a temporary copy of the tree; each restored and compared byte for byte):
  - R2, the flag not cleared at disarm: PG2 fails (`armed`, want `no_meter`).
  - R3, the flag not cleared at a reconnect: PG4 fails.
  - R4, the flag set by pushes instead of answers: PG1's first row and PG3 fail.
  - R5, the gate removed: PG1's second row fails (`armed` and no went-dark line).
- **Gates:** `go vet` and `gofmt` clean; `go test ./internal/bridge` passes with and without
  `-race`; `scripts/maintainability-metrics.sh` 0 regressions. `task ci:local` not yet run.
- **Not yet seen at the station:** a transmission after a quiet receive slot reading `armed`.
  Nothing in this change keys the rig; the next FT8 session shows it in `smd.log`.

## Questions for the operator (answered 2026-12-14)


1. Which way: A, B, C or D?
2. A passive check would confirm the inference in *Why* 2: the rig on and receiving, no
   transmission, counting the pushed `RM0` frames per slot on a quiet band. It needs the rig on and
   your agreement for that occasion. Wanted before building, or not needed?

## References

- `internal/bridge/drivealarm.go` (`armDriveWatch`, `disarmDriveWatch`, `noteMeterPush`,
  `checkDriveSilence`), `internal/bridge/meters.go` (`observeMeter`), `internal/bridge/meterpoll.go`
  (`runMeterPollLoop`, `checkMeterPollLoss`), `internal/cat/rigs/yaesu-ftdx10.json` (`RM0`, `RM4`,
  `RM5`, `METERPOLL`).
- [ADR 0064](../decisions/0064-continuous-ft8-meter-polling.md) (the meter poll, and its 2026-08-08
  amendment).
- [`internal/bridge/AGENTS.md`](../../internal/bridge/AGENTS.md); `docs/dogfood-inbox.md`, the
  2026-12-14 note this item came from.
