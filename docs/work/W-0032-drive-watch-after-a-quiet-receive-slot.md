# W-0032 — Drive watch: a transmission after a quiet receive slot goes unwatched

**Status:** Opened 2026-12-14 on the operator's direction ("yes, open W-0032 and start the
diagnosis"), second in the backlog's functional order. Diagnosed from the code and the station's
`smd.log`, read only. **Way A ruled the same day** ("use your recommendation, count poll answers at
the arm gate"); **built tests first and committed the same day as `dfef8211`** ("commit both,
then wait for Codex's review"). **Its commit review's P2, codex-346's corrections and codex-347's
P2 are made and committed, with the missing-PO rule ruled the same day** ("keep one rule, commit
the review fixes, then wait for Codex"), as `64a5bef5`. **Its commit review's P2 and codex-348's
P2 are fixed and committed the same day ("commit both fixes, then wait for Codex") as `26aa3281`;
its commit review's P2 is accepted as reasoned by the operator, the reason committed beside the
code. Pushed 2026-12-14 to `8f1c93d5` after `task ci:local` passed on it (hosted CI green); installed at the station 2026-12-16 as
alpha.5.393; used there 2026-12-17, all 81 transmissions watched. Accepted by the operator
the same day ("accept W-0032, commit all the records and push"); its close is the operator's.** The criteria were built to as drafted and remain open to the
operator's and Codex's review; AC7 is the ruling.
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
one, with output present while keyed. In each, the watch was not running; the record shows output,
not that every part of the transmission was sound.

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
3. **The meter was probably answering all the same.** The ADR 0064 poll (`RM4;RM5;` on the FTdx10) runs every
   250 ms by default throughout a live FT8 capture session, receive and transmit alike
   (`meterpoll.go:12-23, 67-69`). The bridge warns "ft8 meter poll answers missing" after eight
   unanswered polls in a row (`meterpoll.go:49, 150-157`); no such line appears on 2026-12-12 (the
   last is 2026-11-17), and the capture was live (a decode at 13:37:00.094). **That is consistent
   with the poll answering through the quiet slot, but does not establish it:** the notice needs
   eight unanswered polls in a row and fires once per loss episode, so its absence cannot show that
   an answer arrived in that particular slot (codex-346 corrected the first wording, "So the meter
   was answering reads through the quiet slot"). Poll answers are deliberately not counted as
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
| AC1 | On the FTdx10 in an FT8 session, a transmission that follows a receive slot with no pushed meter frame but answered polls is watched from key-down: the watch arms (`armed`) and no went-dark warning is logged. A healthy transmission whose flat PO pushes nothing may then end as `poll_output`, the second witness withholding the alarm. | A transmission reported as watched when nothing about the meter was known. |
| AC2 | With neither a push nor a poll answer since the previous transmission ended, the transmission is not watched (`no_meter`); the went-dark warning is logged on the change into `no_meter`, as today. | A dead meter link reported as a dead transmitter. |
| AC3 | A drive that collapses (no push, polls answering at zero) in a transmission that followed a quiet receive slot raises the drive alarm within the existing 3 s. | A collapse after a quiet slot passing silently, as it would today. |
| AC4 | A poll answer received while the previous transmission was still keyed does not count for the next one; only evidence after its end does. | Evidence from one transmission arming the next. |
| AC5 | The widest-gap measurement, the alarm's two witnesses and their thresholds, and the behaviour of rigs without the poll are unchanged. | A fix that also changes what the alarm means. |
| AC6 | Once the poll's own loss notice has fired ("ft8 meter poll answers missing"), an answer received before it no longer arms the next transmission; a later answer does again. Added after the commit review of `dfef8211` (codex P2). | A meter that stopped answering reported as a dead transmitter. |
| AC7 | After a quiet slot, a watched transmission with nothing pushed and no PO answer while keyed raises the drive alarm, even while ALC answers arrive: one rule for every watched transmission (operator ruling 2026-12-14). | A missing reading of output taken as output. |

All seven can be shown offline with the bridge's fake rig; none needs a transmission.

**What counts as an answer** (Claude's wording after codex-346 and codex-348; open to review): a
decoded reading of a named meter (ALC, PO or SWR) received while an FT8 capture is live, since the
previous transmission ended and since the current capture began. It cannot be matched to the
capture whose poll asked (see the review of `26aa3281` below), and it is not matched
to a poll request: ADR 0064 matches answers by tag, never by arrival order. In the shipped
definitions only the FTdx10 decodes such readings, and its poll asks for ALC and PO (`RM4;RM5;`);
nothing asks for SWR (`RM6`). An SWR reading would set the flag but not end a loss episode, so
during a loss it arms nothing.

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
- **What the station can show** (corrected after codex-349; the first wording expected a
  transmission after a quiet slot reading `armed` in `smd.log`): the transmission's record gives
  only the watch's outcome, `armed` or `poll_output` when it ran, not what armed it, and the log
  holds no receive-time frames (*Why* 2). So the log cannot single out a transmission armed by a
  poll answer after a quiet slot. The path is proven offline (PG1, PG6). A session can show that
  the watch keeps running, with no drive alarm the output contradicts. The case was 3 in 7,296
  transmissions before. Nothing in this change keys the rig.
  A log field saying what armed the watch was considered and ruled out (operator, 2026-12-14:
  "commit the wording fixes, no log field, then wait for Codex").

## Review fix (codex P2 on `dfef8211`, 2026-12-14; tests first; committed)

- **The finding, verified.** With no pushes, one answer in receive followed by 8 written polls
  left unanswered (the poll's own loss notice, `meterAnswerStale`, `meterpoll.go`) still armed the
  next transmission. A healthy transmission whose flat PO pushed nothing, with the polls still
  silent, would then raise the no-output alarm after 3 s; the code before `dfef8211` gave
  `no_meter` there.
- **The change.** `armDriveWatch` counts the answer only while `meterAnswerStale` is false
  (`drivealarm.go`). The window is the loss notice's own (ADR 0064, 8 written polls); no
  threshold is added. The answer that ends the loss clears the notice and counts again (where it
  is cleared moved after codex-347; see below).
- **Test** PG5 (AC6), three rows: answers missing since the answer gives `no_meter`; 7 unanswered
  polls, one short of the window, still give `armed`; answers missing and then an answer gives
  `armed`. Each row first checks the number of loss notices, so the fixture is known to have
  reached the state it names.
- **RED first:** against `dfef8211` the first row failed (`armed`, want `no_meter`); the other two
  passed.
- **Reversion proofs** (temporary copy, each restored and compared byte for byte):
  - R6, the loss check removed: the first row fails.
  - R7, any unanswered poll closes the gate: the second row fails (`no_meter`, want `armed`).
  - R8, the flag cleared by the notice and set only outside a loss: the third row fails, because
    the answer that ends a loss is observed before it is published.
- **Gates:** `go vet` and `gofmt` clean; `go test ./internal/bridge -race` passes;
  `scripts/maintainability-metrics.sh` 0 regressions. `task ci:local` not yet run.
- **Left as is (Claude's reading, not tested at the station):** an answer that stopped fewer
  than 8 written polls (about 2 s at the default interval) before the key still arms; that is the notice's window. A key landing
  between the observing and the publishing of the answer that ends a loss was first left here
  as the safe side; codex-347 showed it leaves that transmission unwatched, and it is fixed
  below.

## codex-346 (2026-12-14; committed)

- **Wording.** The diagnosis (*Why* 3), the `armDriveWatch` comment and the test file's header no
  longer state as observed that the poll answered in the quiet slots, or that a steady reading
  caused the silence; *What happened* no longer says nothing was wrong with the transmitter. AC1
  is now arming at key-down, and AC2's warning is on the change into `no_meter`.
- **What counts as an answer** is stated under the criteria.
- **Test** PG6 (`TestDriveWatch_QuietSlotThenFlatHealthyOutputDoesNotAlarm`): after a quiet slot,
  a transmission whose poll reads PO 105 with nothing pushed raises no alarm; the watch armed at
  key-down hands over to `poll_output`. It passed on first run, being a guard. Reversions in a
  temporary copy: R9, the second witness removed, fails it (one alarm); R10, the push-only gate of
  before W-0032, fails it (no poll-witness record, the watch never armed).
- **Gates:** as for the review fix above; `task ci:local` not yet run.

## codex-347 (2026-12-14; tests first; committed)

- **The finding, verified.** The read loop observes a frame, then publishes it, each under its own
  acquisition of the lock (`pipeline.go`). The answer that ended a loss set the evidence when
  observed but cleared the loss only when published, so a key landing between the two read the
  answer as still lost and left the transmission unwatched.
- **The change.** An ALC or PO reading ends a loss episode where it is observed (`observeMeter`,
  `meters.go`), under the lock that records it; `publishMeterAnswers` (`meterpoll.go`) now only
  publishes, outside that lock. SWR, which no poll asks for, still ends no loss.
- **Tests.** PG7 (`TestDriveWatch_RecoveringAnswerCountsFromItsObservation`), three rows: the
  recovering answer observed but not published, then the key, gives `armed`; recovered, then a
  second loss, gives `no_meter`; an SWR reading during the loss gives `no_meter`. RED: the first row
  failed on the tree before (`no_meter`). The poll tests P6 to P9 (`meterpoll_test.go`) now deliver
  an answer as the read loop does, observed and then published (`answerPoll`); P8 and P9 relied on
  publication to end a loss.
- **Reversion proofs** (temporary copy, each restored and compared byte for byte):
  - R11, the reset back in publication only: PG7's first row fails.
  - R12, SWR also ending a loss: PG7's third row fails.
  - R13, the gate ignoring the loss: PG5's first row and PG7's second and third fail.
  - R14, P9's own reversion (the poll counted after its write): P9 still fails, as before the
    change to it.
  - R15, no reset at all: P8 (one notice for two episodes) and P9 fail, with PG5 and PG7.
- **Gates:** `go vet` and `gofmt` clean; `go test ./internal/bridge -race` passes;
  `scripts/maintainability-metrics.sh` 0 regressions. `task ci:local` not yet run.

## Commit review of `64a5bef5`, P2 (2026-12-14; tests first; committed)

- **The finding, verified.** `SetFt8CaptureLive(false)` (`meterpoll.go`) cleared the loss window
  but kept `meterAnsweredSinceTx`. After a capture restart, an answer already written off by the
  loss notice counted again at the arm gate until 8 new polls went unanswered. Capture stops when
  the app's FT8 view loses its last subscriber or the capture loop ends
  (`internal/ft8/service.go`); a CAT drop also resets everything through
  `resetMeterObservation`, which is why the 10 logged losses never left this state behind.
- **The change.** The answer evidence is scoped to the live capture, like the loss
  window: `SetFt8CaptureLive(false)` clears it too. The narrower alternative, clearing it only
  when a loss had been established, was not taken: the scope rule is simpler. The watch arms again
  on receipt of a fresh answer in the new session. (This first said "within one interval (250
  ms)"; codex-348 corrected it: the interval is configurable, a busy tick is skipped and a
  written poll can go unanswered.)
- **Test** PG9 (`TestDriveWatch_CaptureRestartDiscardsPollEvidence`), three rows: answers
  missing, then a capture restart, gives `no_meter`; a restart with no answer since gives
  `no_meter`; a restart, then an answer, gives `armed`. RED: the first two rows failed on
  `64a5bef5` (`armed`). Reversions in a temporary copy: R18, the answer kept across a restart,
  fails rows 1 and 2; R19, cleared only after a loss, fails row 2.
- **Gates:** `go vet` and `gofmt` clean; `go test ./internal/bridge -race` passes;
  `scripts/maintainability-metrics.sh` 0 regressions. `task ci:local` not yet run.

## codex-348 (2026-12-14; tests first; committed)

- **The finding, verified.** The CAT read loop runs on when FT8 capture stops, and `observeMeter`
  did not look at capture. The answer to a poll written just before capture stopped could be
  decoded after `SetFt8CaptureLive(false)` had cleared the evidence, setting it again for the next
  session: PG9 called stop and start back to back, so it missed this ordering.
- **The change.** An answer sets the evidence only while an FT8 capture is live (`observeMeter`,
  `meters.go`), the boundary the bridge can see: a decoded frame names its meter but carries no
  capture session. The loss reset at observation is not gated, since capture's end already
  clears the loss window.
- **Tests.** PG9's row 4: capture stopped, a valid PO answer decoded in the gap, capture started,
  nothing more, gives `no_meter`; RED on the tree before (`armed`). Every pollgate test that
  models the poll answering now marks the capture live first (the test services run no pipeline,
  so no poll is written).
- **Reversions** (temporary copy, each restored and compared byte for byte): R20, the capture
  gate removed, fails row 4. With the fixtures now live, R2 (not cleared at disarm), R3 (not
  cleared at a reconnect) and R18 (kept across a restart) were run again: they fail PG2, PG4
  and PG9's rows 1, 2 and 4, so those guards do not pass by the gate alone.
- **Gates:** `go vet` and `gofmt` clean; `go test ./internal/bridge -race` passes;
  `scripts/maintainability-metrics.sh` 0 regressions. `task ci:local` not yet run.

## Commit review of `26aa3281`, P2 (2026-12-14; accepted as reasoned by the operator; committed)

- **The finding, verified.** The live-capture test cannot say which capture's poll an answer
  replies to: a decoded frame names its meter, not a capture session (as codex-348 noted). An
  answer to capture A's poll, decoded after capture A stopped and capture B started, sets the
  evidence in B.
- **Why it is accepted, not guarded** (Claude's reasoning, open to Codex and the operator): the
  answer is observed during B, at the same moment as an answer to B's own poll decoded then. The
  frame carries neither when the reading was taken nor which poll it answers, so the reading may
  be older than one taken during B; what counts is the observation (codex-349 corrected the first
  wording, "as recent as an answer to B's own poll"). If the meter then falls
  silent, the loss notice withdraws it after the same 8 written polls as any answer in B, the
  window already accepted above. The clears exist to stop evidence outliving a boundary (an answer
  written off, or one decoded while no capture is live); they cannot attribute an answer, and no
  failure follows from this ordering that does not follow from an answer to B's own poll.
- **A guard considered and not taken:** counting answers only once this capture has written its
  first poll. It adds state, and a late answer from A decoded after B's first write would still
  count, so it narrows the ordering without removing it.
- **Recorded** in the code beside the gate (`observeMeter`, `meters.go`). No test changes: the
  behaviour is unchanged.
- **Ruled 2026-12-14** (operator): "accept it as reasoned, commit the note, then wait for Codex".

## Question for the operator (from codex-346; ruled 2026-12-14)

A watched transmission raises the drive alarm ("no output") after 3 s with nothing pushed and no
poll reading PO above zero, and that includes PO answers that are **missing**, not only answers
of zero. That is the rule today for every watched transmission. W-0032 brings the transmissions
after a quiet slot under it, so a poll that stops answering PO while keyed, with the output
healthy, would alarm there too. Codex asks whether missing PO answers, for a watch armed by poll
answers alone, should instead report that monitoring was lost.

From `smd.log` (read 2026-12-14): the last drive alarm is 2026-08-08 12:47 CAT, the day the
second witness was added. The poll's loss notice appears 10 times (2026-08-07 to 2026-11-17), none
inside a transmission's keyed span. The first came 31 s before the daemon shut down; each of the
other nine was followed about 3 s later by "rig went quiet", which reads as the rig being
switched off (Claude's reading).

codex-347 narrowed the case: ALC answers continuing, nothing pushed, and no PO answer while keyed.
Each ALC answer ends a loss episode, so neither the loss notice nor the liveness check would
report it; Claude's first reason ("which the liveness check reports on its own") did not cover
it. The log's meter records count keyed ALC and PO answers apart (`alc_n`, `po_n`): of 5,017
transmissions with keyed poll answers, none had ALC answers without PO, and PO never fell more
than 2 answers short of ALC.

Claude's recommendation: keep one rule for every watched transmission, as built. The case has
not been seen in 5,017 polled transmissions, and a second rule for poll-armed transmissions adds
an outcome to the alarm for a failure not observed.

**Ruled 2026-12-14** (operator: "keep one rule, commit the review fixes, then wait for Codex"): a
watch armed by poll answers alone alarms on missing PO as every watched transmission does (AC7).
PG8 (`TestDriveAlarm_MissingKeyedPoAfterQuietSlotAlarms`) holds it: ALC answers keep arriving
until the alarm does, so the alarm must come while they flow. It passed on first run, being a
guard of existing behaviour. Its first version waited after a fixed 400 ms of ALC answers and
passed R16, ALC taken as output, because the alarm still came once they stopped; corrected
before the commit. Reversions in a temporary copy: R16 and R17 (the push-only gate) each fail it.

**Under load** (48 busy loops on 24 cores; 4 copies of the race-built test binary, 40 runs each):
PG3 to PG8, P8, P9 and the poll-witness tests passed in all 160 runs.

## At the station (installed 2026-12-16)

The operator deployed and reported "deployed". Checked locally and read-only, with no request to
the station's daemon.
- Before: `2.0.0~alpha.5.371.gd365ef2f` (W-0029 part 9's install). Its daemon stopped cleanly
  at 16:37:16 CAT.
- Now: both packages at `2.0.0~alpha.5.393.g8f1c93d5`, one install transaction, at 16:37:17
  and 16:37:18 CAT. `rpm -V` of both exits 0. The `smd` user service has been active since
  16:37:19 CAT with no restart by the service manager. No desktop app process was running at
  the check; whether it was closed for the install was not checked.
- What it brings: W-0032 (`dfef8211`, `64a5bef5`, `26aa3281`, `84ca5459`, `8f1c93d5`), all in
  `internal/bridge`; the other commits since part 9's install are records. No migration file
  changed.
- The new daemon's log, to 16:37:31 CAT: it started, both databases' migrations completed and
  their schemas verified, and it began listening. Its five warnings: three are logged on every
  start of 366 and 371 too (the RTS/DTR notice, smcloud's plain HTTP, smcloud's identity
  check), and two are the rig switched off between sessions ("went quiet", then
  "unreachable").
- Next, at the station: an FT8 session, read afterwards from `smd.log` as *What the station can
  show* (under *Built*) says. Acceptance and close are the operator's.

## At the station: the first FT8 session (2026-12-17; accepted)

The operator ran a Call CQ session on 17 m FT8 (answer mode Strongest, seen on the operator's
screenshot), and Claude watched `smd.log` during it, read only. The rig answered at 07:56:41 CAT
("rig pushes meter frames (RM); meter observation is live"); TX was armed at 08:01:00 and
disarmed by the operator at 08:42:25.
- **81 transmissions carry a drive-watch outcome, and all 81 are `armed`.** 80 logged
  "transmitted"; the 81st is the first CQ, keyed for 1.7 s and cut short when the operator
  abandoned it at 08:02:02. No `no_meter`, `poll_output` or other outcome; no "drive detection
  went dark" or "restored" line; no drive alarm.
- The longest gap between meter readings while keyed was 1,459 ms (`gap_max_ms`).
- No warning or error was logged from 07:56 to 08:43. 31 contacts were logged.
- **What this does and does not show** (*What the station can show*, under *Built*): the watch
  ran on every transmission, and nothing it reported contradicts the output. Whether any of the
  81 followed a receive slot with no pushed reading, the case W-0032 fixes, is not in the log.
  The path itself is proven offline (PG1, PG6).
- **Accepted by the operator, 2026-12-17:** "accept W-0032, commit all the records and push".
  Its close is the operator's.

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
