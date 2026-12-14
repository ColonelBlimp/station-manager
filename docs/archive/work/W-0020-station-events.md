# W-0020 — Station Events: a full-page event section replacing the notification slide-over

**Status:** Closed 2026-12-14 (operator: "accept W-0020 now and close it"). Review package approved
2026-09-14; all six slices built 2026-09-18; deployed 2026-09-19, when the page check passed. AC2 is
accepted on its offline tests (the daemon's raised and cleared rows, the page's wording per kind) and on
the real alarm rows the station has recorded since; no transient TX or drive alarm has occurred on air
(Evidence, 2026-12-14).
**Selected:** 2026-09-14
**Outcome:** The header's "Notification history" slide-over is replaced by a **Station Events** section that
takes the whole content area like the Logbook. It shows, newest first and filterable by category and
severity, the two durable failures the rail already keeps (a failed ADIF export, a terminal forwarding
failure) plus the **alarm family**: a TX alarm raised and cleared, a drive alarm raised and recovered, a
safety disarm the operator did not ask for, and an exchange terminated abnormally. Every row keeps ADR
0076's discipline — typed, bounded metadata written from the one boundary that knows the outcome, never
provider text, never a mirror of `smd.log`. Routine activity stays where it lives.

`W-0020` is an immutable identity. Its status may change, while priority and ranked position live only in
[`docs/backlog.md`](../../backlog.md).

## Why this item exists

The rail is internally correct and product-incoherent (operator, 2026-09-13/14; second designer's review,
2026-09-14). A permanent icon in the global header labelled "Notification history" promises a notification
centre; it opens on "No notifications yet" nearly every time because by ratified decision it records only
two failure kinds, neither of which has occurred since the feature shipped. The operator's instinct was a
log viewer. The design answer is narrower: the events that matter after the fact are the ones that fired
while nobody was looking — a TX alarm that self-cleared, a disarm, an exchange the daemon ended — and those
already have producing boundaries in the daemon (ADR 0061 chose alarms as its pilot for exactly this reason,
before W-0001 shipped `notification` first). This dossier ships the alarm family into the existing store and
gives the whole store a surface worth its place in the navigation.

## Rulings (operator, 2026-09-14)

1. **Alarm-category retention** is the newest 500 rows, oldest-first eviction, matching the per-category
   precedent (`operatorEventRetentionPerCategory`).
2. **A routine linger disarm** after the last FT view closes is normal lifecycle and is **not** an abnormal
   session termination. If linger expiry actually terminates an exchange in progress, record **one**
   abnormal termination with cause `unattended`; do not duplicate it as a generic disarm event.
3. **Persistence (second designer, confirmed):** the existing `operator_event` table in
   `station-manager.db` — one table separated by category and typed kind, append-only rows with bounded
   JSON detail, severity, timestamp and build; new kinds through a migration and explicit producing
   boundaries; retention per category; writes in the store's own best-effort transaction, never inside a
   QSO/upload transaction. Not `smd.log`, not `qso_history`, not a new database — `smd.log` stays the
   independent diagnostic fallback, including when the local database itself is broken.
4. **Endpoint:** `GET /v1/station-events`; `GET /v1/notifications` retired in the same slice; the
   browser-ingestion `POST /v1/notifications` stays.
5. **`partner_call`** is included on a termination row, normalised (upper-case, trimmed) and bounded to 32
   characters — necessary context, still untrusted decoded input.
6. **Alarm dismissal in the SPA is not acknowledgement** — confirmed; acknowledgement stays ADR 0061's open
   question.
7. **Severity per kind:** raised alarms `error`; clears and recoveries `info`; automatic disarms and
   abnormal terminations `warn`.
8. **Recorder queue:** capacity 64; overflow is non-blocking, drop newest; each drop logs one warning
   carrying the allowlisted event kind and the recorder-owned cumulative drop count; no retry or
   persistence work ever occurs on the producer's thread. Preserves the beginning and cause of a burst
   while keeping every safety path independent of storage latency. Revisit only if a future
   higher-frequency category joins the recorder.
9. From the converged design (operator + second designer): full-page section named **Station Events**,
   not "Logs"; the alarm family plus the two existing kinds only; nothing routine added to make the page
   look busy; the "warn/error/fatal from the logging health writer" sketch is rejected; generic daemon
   diagnostics and the SM Cloud surface stay Proposed in ADR 0061; own dossier.

## Scope

### Store — migration `0009`

- `operator_event` gains category `alarm` and kinds `tx_alarm.raised`, `tx_alarm.cleared`,
  `drive_alarm.raised`, `drive_alarm.cleared`, `tx.disarmed`, `session.terminated`. The CHECK enforces the
  **valid (category, kind) pairs**, not two independent allowlists — `notification` + `tx_alarm.raised`
  must be illegal — and the severity set stays `info | warn | error`.
- **Down-migration** to schema 0008: preserve every `notification` row; deliberately discard `alarm` rows
  (they cannot exist under the 0008 CHECKs), stated in the down file's header.
- Retention unchanged, 500 per category. The head bump moves every test that pins head 8:
  `internal/api/handler_version_test.go`, `internal/database/sqlite/migration_origin_test.go`,
  `migration_operator_event_test.go` (whole-tree tests before the commit — the W-0001 lesson).

### Producing boundaries — narrow typed facts, never a generic record call

The bridge must not import storage and FT8 stays isolated from the services around it (AGENTS.md), and ADR
0076 forbids producers an arbitrary category/kind/detail surface. So each producer emits a **typed fact**
through a narrow injected interface, and **assembly** (`cmd/smd`) converts facts into stored rows:

- `internal/bridge` — a `TxAlarmObserver` / `DriveAlarmObserver`-shaped seam with methods like
  `TxAlarmRaised(code string, at time.Time)`, `TxAlarmCleared(code string, raisedAt, at time.Time)`,
  `DriveAlarmRaised(code, at)`, `DriveAlarmRecovered(code, at)`. Called from the single publish sites
  (`txconfirm.go` `publishTxAlarm`, `drivealarm.go` raise ~596 / recovery ~686). **The clear today
  publishes an empty code and keeps no raised-at time** (`confirmTxIdle` → `publishTxAlarm(false, "")`),
  so the bridge service retains the standing alarm's identity — code and raised-at — from raise to clear
  and hands both to the observer; `active_ms` is computed at assembly from the two stamps. The hub event
  and its payload are unchanged.
- `internal/ft8` — two seams:
  - **Abnormal termination at the sequencer's teardown boundary**, `finishAbandonLocked` in
    `sequencer.go`, which already reads the partner before `abandonLocked` clears the exchange pointers
    (ft8-logging-gaps finding 2). It emits `ExchangeTerminated(cause, partnerCall, rung string, at
    time.Time)` **only when an actual partner exchange is in progress** — `partnerCallLocked() != ""` —
    for causes `unattended`, `cat_lost`, `dial_moved`, `dial_unknown`, `tx_not_armed`, `tx_bad_message`.
    This is the one place that sees every retirement, including the rung-driven ones (`tx_not_armed`,
    `tx_bad_message`, the dial refusals through `AbandonIfCurrent(gen, endReasonForRefusal(...))`) that
    never pass through the service disarm. Operator causes (abandon, stop, band change, shutdown) emit
    nothing.
  - **Idle automatic disarm at the service boundary**, `disarmTxLocked(cause)` in `servicetx.go`:
    `TxDisarmed(cause, at)` for `cat_lost` and `dial_moved` **when no partner exchange is in progress**;
    `unattended` while idle — including an armed Call-CQ run between contacts, where `Sequencer.Active()`
    is true but there is no partner — is routine lifecycle and emits nothing (ruling 2). `operator`,
    `band_change`, `shutdown` emit nothing. When an exchange IS in progress the sequencer boundary has
    already emitted the termination; the service emits no second row.
- Both seams are nil-safe: an unwired observer records nothing.

### The recorder — assembly-owned, non-blocking, bounded

A synchronous SQLite write from TX confirmation would stall the CAT read loop, and one from FT8 teardown
would hold the sequencing gates. So assembly owns a **bounded, lifecycle-managed recorder** (an ADR 0070
node, started after the store, stopped before it): producers hand it a fact with the **occurrence time
captured before enqueue**; a worker goroutine converts facts to `OperatorEventInput` (category, kind,
severity per ruling 7, build, typed detail) and calls `RecordOperatorEvent`. The enqueue never blocks a
safety path. Capacity 64, drop-newest on overflow, one `warn` line per drop with the kind and the recorder's
cumulative drop count, a failed write logged the same way — never retried on the producer's thread
(ruling 8). The alarm probe cadence bounds any burst far below 64, and drop-newest keeps the earlier rows
that explain a burst.

### API

`GET /v1/station-events?category=&severity=&limit=` returns `{items: [OperatorEvent…]}` newest first
across categories (or one when given), using the established OperatorEvent DTO. `GET
/v1/notifications` is retired in the same slice (ruling 4); `POST /v1/notifications` stays. Detail shapes
per kind are enumerated in `docs/v2-design/api-endpoints.md`.

### SPA

A `stationEvents` view — nav item **Station Events** between Logbook and Settings, full content area, lazy
chunk like Logbook — listing rows newest first with category and severity filter chips and a count line so
an empty filtered list reads as a filter, not a fault; kind wording mapped client-side per kind (ADR 0010;
unknown detail shapes read "Details unavailable", never stringified). The header button,
`NotificationRail.svelte`, `ui.notifications` state and their tests are removed; `keyboard-shortcuts.md`
if the rail had a binding. TX-alarm dismissal is unchanged and records nothing (ruling 6).

### Manual

One page for the section; the existing notification wording folds into it.

## Non-goals

- Acknowledgement ("was this alarm seen, was it real"), unread counts, badges — ADR 0061's open question,
  still open. Toast dismissal, alarm dismissal and viewing the page are not acknowledgements (ADR 0076 §6).
- A `daemon` diagnostics category, any read of `smd.log`, any severity-driven mirror of the logger.
- Routine activity: QSOs logged (the Logbook), successful uploads (their surfaces), FT session start and
  stop, decodes, the routine linger disarm.
- The `qso` category surfacing (`qso_history` has no route) — separate item if ever wanted.
- SM Cloud tenant events and the admin surface (ADR 0061, gated on the ADR 0040 assessment).
- A generic hub subscriber, a toast-level recorder, or a generic `RecordOperatorEvent` callback handed to
  producers (ADR 0076 §4; second designer's review).

## Acceptance criteria (operator-observable)

| # | Criterion | Nearest confusable outcome it must be distinguished from |
| --- | --- | --- |
| AC1 | The header shows no notification icon; the sidebar shows **Station Events** between Logbook and Settings, and it opens a full-width page like the Logbook. | The slide-over surviving beside the new page. |
| AC2 | A transient TX alarm that raised and cleared while the operator was away appears as two rows — raised (`error`) then cleared (`info`), both carrying the alarm code, the cleared row how long it stood — with the build that produced them. A drive alarm that raised and recovered appears the same way with its code. | A raise with no clear because the clear was published but not recorded; a clear with an empty code or no duration; a drive alarm missing while a TX alarm is present. |
| AC3 | Closing the browser on an idle armed FT8 session records nothing — including an armed Call-CQ run waiting between contacts, where the sequencer is active but no station is being worked; closing it mid-exchange records exactly one `session.terminated` row (`warn`) with cause `unattended`, the partner call and the rung, and no `tx.disarmed` row. | Two rows for one event; a row for the routine linger disarm; a Call-CQ run between contacts counted as an exchange (ruling 2). |
| AC4 | The dial guard stopping a session records one row (`session.terminated` with cause `dial_moved` mid-exchange, `tx.disarmed` with cause `dial_moved` when idle); a rung that cannot key (`tx_not_armed`) or cannot encode (`tx_bad_message`) mid-exchange records one termination; an operator Stop, Abandon, band change or daemon shutdown records nothing. | An operator's own action appearing as an alarm; a rung-driven retirement missed because it never reached the service disarm. |
| AC5 | The two existing kinds (export failure, terminal forward failure) still appear, on the new page, with their existing detail. | Rows lost in the endpoint move. |
| AC6 | Filtering by category or severity narrows the list; the count line and the empty state name the filter. Each category holds at most its newest 500 rows across restarts. | An empty page that could be either a filter or a fault. |
| AC7 | No row ever carries provider or rig free text: every `detail` is a fixed set of typed fields per kind, `partner_call` normalised and at most 32 characters (pinned by a test that enumerates the kinds). | A helpful `reason` string slipping into an alarm row; an over-long or raw decoded call. |
| AC8 | With the store stalled or the recorder's queue full, TX confirmation, the alarm probe and FT8 teardown complete in their usual time and the drop is logged with the kind. | A safety path waiting on a database write. |

## Slices

1. **Store + version head** — migration 0009 (pairs, down-migration policy), the head tests; the fact and
   observer types.
2. **Recorder** — the assembly-owned bounded recorder as an ADR 0070 node, its conversion table (kind,
   severity, detail per fact), tests with a blocked store (AC8) and for overflow per the ruling.
3. **Daemon producing boundaries** — bridge alarm identity retention and observer calls; the sequencer
   termination seam and the service idle-disarm seam per ruling 2; `cmd/smd` wiring; tests with fakes at
   each boundary (fakeKeyer note: model the keyed rung), including the Call-CQ-between-contacts no-row case
   and every rung-driven retirement.
4. **API** — `GET /v1/station-events`, retire `GET /v1/notifications`; `api-endpoints.md`.
5. **SPA** — the section, the filters, the kind wording; remove the rail and header button; Codex triage.
6. **Docs and manual** — the page; ADR 0076 gains a dated note that the `alarm` category joined the table
   on these rulings (ADR 0061's dated update was made at selection).

Each slice is one atomic commit with its tests; TDD with reversion proof; the observatory before Go commits.

## Verification boundary

No RF and no rig command is needed for any slice: every producing boundary is exercised through the
existing fakes (the bridge's gated client, the FT8 fake keyer and sequencer tests). The first real rows
arrive passively — the transient TX alarm has occurred fourteen times since July without any action — and
are read on the page, which is the acceptance evidence for AC2. A keyed test remains per-occasion only.

## Open rulings for the operator

None. The recorder overflow policy was ruled 2026-09-14 (ruling 8); the alternatives weighed were
drop-oldest (keeps the latest state, loses the onset) and blocking with a short timeout (rejected: it
reintroduces the stall on a safety path).

## Evidence

- 2026-09-14 — selected; dossier written; ADR 0061 dated update; backlog P2 entry. Second designer's
  review the same day: termination recording moved from the service disarm to the sequencer's teardown
  boundary with `tx_bad_message` added; "active exchange" defined as an actual partner exchange; typed
  facts through narrow observers instead of a generic record callback; a non-blocking bounded recorder;
  migration pairs, down-migration policy and the full head-test list; drive alarm in AC2; the TX clear's
  empty code and missing raised-at named as work; severities pinned. Recorder overflow ruled the same day
  (capacity 64, drop newest, one warning per drop with kind and cumulative count); review package approved
  and committed (`7c10308a`, this ruling recorded in the follow-up). Inbox thread 2026-09-13/14 under
  "Nothing listed in the Notifications section".
- 2026-09-18 — **slice 1 built.** Migration `0009_operator_event_alarm` rebuilds `operator_event` with
  one joint CHECK over the (category, kind) pairs — `notification` × {export.adif_failed,
  forward.failed}, `alarm` × the six kinds — and carries the AUTOINCREMENT high-water mark so a
  round-trip never reissues an evicted id; the down restores 0008's CHECKs, keeps every
  `notification` row and discards `alarm` rows (stated in its header). New `internal/stationevents`
  (standard library only) holds the categories, kinds, severities, `PartnerCallMaxLen` = 32, the pair
  table `KindsByCategory` the schema test enumerates in both directions, and the six sealed fact types
  the recorder will carry. Seams: `bridge.AlarmObserver` + `SetAlarmObserver` (under `s.mu`),
  `ft8.SessionObserver` + `SetSessionObserver` (under `txMu`), both nil-safe and unwired until slice 3.
  Head-9 pins moved in `handler_version_test`, `migration_origin_test` (−2/+2 → −3/+3) and the 0008
  drop test (−1/+1 → −2/+2). Reversion proofs: two independent allowlists fail the pair test on every
  cross pair; removing the high-water carry reissues id 1. No RF.
- 2026-09-18 — **slice 2 built.** `internal/stationevents/recorder`: `Recorder` (New → Start → Stop,
  ADR 0070 supervisor) takes typed facts through the method sets of `bridge.AlarmObserver` and
  `ft8.SessionObserver` (compile-time asserted in its tests) and ENQUEUES only — capacity 64,
  drop-newest on overflow, one `warn` per drop with `kind`, `reason` and the cumulative `drops`
  (ruling 8); a worker writes each row through `Store.RecordOperatorEvent` with an uncancelled
  per-write context (bounded by the store's own timeout), a failed write is logged once with the kind
  and never retried; Stop seals admission, lets the write in flight finish, then drains the queue and
  stops at the first failure, naming every fact that never landed. Conversion table (`convert.go`):
  category `alarm`; severities per ruling 7; `active_ms` on the cleared row from the two stamps
  (omitted, never zeroed, without a raise stamp); identifiers re-checked against `[a-z0-9_.]{1,32}`
  else the constant `invalid`; `partner_call` trimmed, upper-cased, printable ASCII, ≤ 32 (ruling 5).
  `sqlite.OperatorEventInput` gained optional `OccurredAt` so a row dates the event, not the write.
  Node `station-events` in `cmd/smd`: StartAfter {logging, log-db}, DrainAfter {bridge, ft8}, and the
  log DB drains after it; constructed in-node against the open log DB with `buildinfo.Version`; its
  seams stay unwired until slice 3. Tests: conversion totality with exact detail keys per kind (AC7),
  the stalled store (AC8: producers return at once, 3 of 67 dropped with counts 1–3, the 64 earliest
  land in order), Stop drains, before-Start/after-Stop drops, failed write not retried, failing store
  at shutdown; 30× under -race. Reversion proofs: drop-oldest fails the order check; no teardown drain
  leaves 1 of 11 rows; a raised alarm at warn fails the table. No RF.
- 2026-09-18 — **slice 3 built.** Bridge: the service retains the standing TX alarm's identity
  (`txAlarmCode`, `txAlarmRaisedAt`, set on the false→true edge in `txConfirmTimeout` and
  `raiseTxAlarm`, cleared in `confirmTxIdle`) and reports `TxAlarmRaised` / `TxAlarmCleared(code,
  raisedAt, at)` outside `s.mu` after each hub publish — the hub payloads are unchanged. The
  after-lock alarm publishes are chained in transition order, so a fast RX clear or drive recovery
  cannot record before its raise; the clear stamp is captured at the RX decision, and bridge Stop
  waits for the last admitted report before the recorder drains. The drive detector reports
  `DriveAlarmRaised` at its decision and `DriveAlarmRecovered` from `publishDriveRecovery`. FT8:
  both sequencer teardown paths (`finishAbandonLocked`, reached by
  `abandonNamed` and every rung-driven `abandonNamedIfCurrent`; and `AbandonIfCurrent`, the dial
  refusals) read the partner, the rung (`statusModeLocked().State`) and the stamp under the lock and
  call `noteTerminated` after it — only with a partner and a daemon cause (unattended, cat_lost,
  dial_moved, dial_unknown, tx_not_armed, tx_bad_message); `abandonNamed` now returns whether a
  partner exchange ended, and `disarmTxLocked` reports `TxDisarmed(cat_lost|dial_moved)` only when
  it did not — one row per event (ruling 2); operator causes, band change, shutdown, the repeat cap
  and an idle re-disarm record nothing. `cmd/smd`: `initEvents` wires both seams; bridge and ft8
  StartAfter `station-events`. Tests: bridge — timeout raise + RX clear with the retained code and
  raise stamp, re-raise while alarmed is silent and the clear names the first code, overlapping
  raise/clear and drive raise/recovery stay ordered, Stop awaits both in-flight reports; FT8 —
  rung-driven retirements name partner and
  rung, operator Abandon silent vs dial
  refusal, a run without a partner is not an exchange, unattended mid-exchange = one termination
  and no disarm row, unattended idle / between contacts = nothing, cat_lost and dial_moved as
  disarm when idle and termination mid-exchange, operator causes and idle re-disarm silent; both
  packages under -race. Reversion proofs: ignoring the abandon's verdict double-records cat_lost
  and dial_moved; a clear without the retained identity fails both bridge tests; removing the
  after-lock predecessor wait reverses overlapping TX or drive alarm rows, and removing Stop's
  wait lets in-flight facts outlive bridge; dropping the report
  from `finishAbandonLocked` fails the rung-driven and unattended tests. AC3, AC4 and the daemon
  half of AC2 are now testable offline; AC2's on-air evidence stays passive. No RF.
- 2026-09-18 — **slice 4 built.** `GET /v1/station-events?category=&severity=&limit=` →
  `{items}` newest first across categories (`handler_list_station_events.go`), backed by the new
  `sqlite.FetchOperatorEventsWithContext(filter, limit)` with `OperatorEventFilter{Category,
  Severity}` and `OperatorEventFetchLimitMax` = 500 × 2 categories; an unknown category or severity
  is a 400, never an empty page (AC6); limit out of `[1,1000]` is a 400, never a clamp. `GET
  /v1/notifications` retired at the router (ruling 4); `POST /v1/notifications` unchanged. To keep
  main releasable between slices, the SPA's `fetchNotifications` now reads
  `/v1/station-events?category=notification&limit=N` (the rail itself goes in slice 5).
  `api-endpoints.md` gains the section with the detail shapes per kind. Tests: empty → `[]`, both
  categories newest first with fields, category/severity filters + unknown values → 400, POST then
  GET, limit bounds, old GET route 404/405 and POST 204 via the router; store test for the
  cross-category read. Reversion proofs: unknown category passing through fails the filter test; the
  store ignoring severity fails its test; the old route left in place fails the retirement test;
  removing the POST route fails the router test with 404.
  Frontend gates green (1,736 tests). No RF.
- 2026-09-18 — **slice 5 built.** `lib/events/StationEvents.svelte` — a full-page section (lazy chunk
  like the Logbook) at `/events`, nav item **Station Events** between Logbook and Settings, tab title
  "Station Events"; rows newest first across categories with a category chip on each, a severity
  dot, the client wording per kind (`lib/events/wording.ts`, ADR 0010: labels for all eight kinds,
  summaries built only from each kind's typed fields, `Details unavailable` for anything else — the
  raw detail is never rendered), the occurrence time and the build. Category chips (All /
  Notifications / Alarms) and severity chips (Any / Info / Warn / Error) refetch from the daemon —
  the narrowing is the daemon's answer, never a client slice — and the count line names the filter
  ("2 alarm events at severity error", "No events at severity warn.") so an empty filtered list reads
  as a filter (AC6); an error shows Retry. State in `lib/events/stationEvents.svelte.ts` (generation
  guard against out-of-order responses); client `lib/api/stationEvents.ts`. Removed: the header's
  notification button, `NotificationRail.svelte` and its tests, `ui.notificationsOpen` +
  `toggleNotifications`/`closeNotifications`, `fetchNotifications`; `recordExportFailed` (the POST)
  stays. `keyboard-shortcuts.md` had no rail binding. Tests: page (mount + wording + malformed
  detail, chips refetch with the exact query, empty filtered state, error + Retry), wording (every
  kind; unknown/malformed → placeholder), client (query building, error and malformed body), router
  (`/events`), sidebar order. Reversion proofs: stringifying an unknown detail fails two tests; a
  category chip filtering client-side fails the chip test (its assertion was strengthened when the
  first run of that proof passed); Station Events after Settings fails the order test. The page asks
  for the whole retained 1000-row ring because it has no pagination. Review found and fixed stale
  rows carrying a newly selected filter's count during a pending fetch, singular count wording,
  and malformed typed values receiving a normal summary. Reversion proofs fail on stale rows and
  malformed details and a superseded filter response; the singular wording and full-ring query
  were red before the fixes.
  The page width now matches the Logbook's content width. No RF.
- 2026-09-18 — **slice 6 built.** Manual chapter *Station Events* (`manual/content/chapters/
  station-events.md`, weight 105 between the session log and troubleshooting): what is recorded in
  operator words per kind, what deliberately is not (routine activity, the operator's own actions,
  the idle linger disarm), the chips and the count line, *Details unavailable*, retention, "a record,
  not an inbox"; the troubleshooting TX-alarm section gains an *Afterwards* pointer to the page.
  ADR 0076 gains the dated note that the `alarm` category joined the table on the 2026-09-14 rulings
  (the schema, vocabulary, recorder, endpoint and page named; its "notification only" statements
  marked as the record). `docs/architecture.md` gains the ownership row for `internal/stationevents`
  + the recorder and the state row for the durable `operator_event` table. Backlog entry and capsule
  updated. No code; no RF.
- 2026-09-19 — **deployed.** Station on `2.0.0-alpha.2-124-gd90815c6`; `GET /v1/version` reports schema
  version 9, not dirty — migration 0009 applied on the daemon's first start. AC2 evidence (the first real
  alarm rows read on the page) now gathers passively. No RF.
- 2026-09-19 — **passive page check PASSED (operator, deployed `alpha.2-124`):** the page rendered, the
  Alarms and Error filters engaged, and their empty states were correct. No real alarm rows existed, so
  AC2 remains open pending naturally occurring evidence.
- 2026-12-14 — **accepted and closed (operator: "accept W-0020 now and close it").** The station's
  `operator_event` table, read read-only: eleven `alarm` rows, all `tx.disarmed` (`warn`) — ten with
  cause `dial_moved`, one `cat_lost` — from 2026-10-31 to 2026-11-24, each with its build; and two
  `notification` rows, one `archive.activated` (2026-10-21) and one `forward.failed` (2026-10-31). No TX
  alarm or drive alarm row: none has been raised on air since the page was built. The W-0011 recheck
  (built 2026-09-16) absorbs the stale "still keyed" answer that raised the transient TX alarm AC2
  describes, and the station's 2026-12-12 occurrence was absorbed with no alarm (W-0029, *Part 9 at
  the station: the first operating session*), so AC2's passive evidence may not come. The operator
  accepted AC2 on the offline tests above and closed the dossier. No RF.

## References

- ADR 0076 (store shape, pilot order, typed-metadata rule), ADR 0061 (event store, never from `smd.log`;
  dated update 2026-09-14), ADR 0010 (client-side wording), ADR 0051/0057 (TX alarm), ADR 0060 (alert
  surfaces, parked on alarm data), ADR 0070 (lifecycle nodes), W-0001 (archived; the rail this replaces).
- `internal/database/sqlite/operator_event.go`, `migrations/log/0008_operator_event.up.sql`,
  `internal/api/handler_record_notification.go`, `internal/forwarding/worker/worker.go` (the best-effort
  write pattern), `internal/bridge/txconfirm.go` (`confirmTxIdle`, `publishTxAlarm`),
  `internal/bridge/drivealarm.go`, `internal/ft8/sequencer.go` (`finishAbandonLocked`, end reasons),
  `internal/ft8/servicetx.go` (`disarmTxLocked`, `endReasonForRefusal`),
  `frontend/app/src/lib/events/` (the page; the rail it replaced is gone), `lib/api/stationEvents.ts`,
  `lib/api/notifications.ts` (the surviving POST).

## Event kinds without schema changes (operator direction, 2026-11-11)

**Proposed, not built.** While planning W-0027 C1c, adding a Station Event kind (a busy app port or
a refused desktop identity) turned out to need a log-schema migration, because the `operator_event`
table's `CHECK` lists every (category, kind) pair
(`internal/database/sqlite/migrations/log/0013_operator_event_archive.up.sql`). The operator:
"rather than schema changes for new event types, the column type should be generic (TEXT, etc) and
map to a enum. A schema change to add a type is not good."

Direction (to be designed and ruled before building; it amends ADR 0076):
- The `kind` column stays `TEXT` without the pair `CHECK`; the closed list stays in code
  (`stationevents.KindsByCategory`), enforced by the recorder (the only writer) and by the tests.
- Removing the `CHECK` needs one table rebuild (SQLite cannot drop a constraint in place); Claude
  recommends doing it with the next log-schema change that sessions or contests need. After that,
  a new kind needs no migration.
- Reading tolerates kinds it does not know (for example after a downgrade): shown as a generic
  event, never a failed page.
- The `severity` `CHECK` (info, warn, error) can stay; that set is not expected to change.
- First user: W-0027 C1c's app-listener report, which until then is written to `smd.log` only.

## Revisiting Station Events (operator, 2026-11-11)

The operator: "I also want to revisit the whole Station Events system - I think it is way too much
for what is needed." Asked whether history is looked back at: "no. I am only interested in an issue
with TX which might damage equipment, and that it was successfully handled by SMD. Other than that,
I don't care that much - a simple log viewer panel might be more useful assuming the logs have
enough useful detail?"

Claude's proposal (not ruled; supersedes the "event kinds without schema changes" direction above
if adopted): keep the live TX and drive alarm banners (they do not depend on Station Events: the
bridge publishes them on its own event and logs them, `internal/bridge/txconfirm.go`
`publishTxAlarm`); add a read-only Log panel over `smd.log` (zerolog JSON lines, rotated by
lumberjack), filterable by level, highlighting TX entries; remove the `operator_event` store,
recorder, typed facts, browser `POST` and the Station Events page (one last migration drops the
table); audit the TX log lines so each says what was detected, what smd did and whether it was
confirmed; make the log readable only by the operating app once C2 exists. It retires W-0020's
built feature and replaces parts of ADR 0076 and ADR 0061, so it needs its own ADR.

The operator, continuing: "Honestly, the Station Events is/will not be used. I would prefer a log
viewer which a chip on the icon link when an event I am interested in has occurred: e.g. FT8 on 30m
and a TX has failed to respond to a CAT cmd. Mostly, these potential euipment damaging events were
its original driver - if I remember correctly???" Confirmed from this dossier's *Why this item
exists*: "The operator's instinct was a log viewer"; the alarm family (TX alarm, disarm, abnormal
end) was the driver. Claude's refined proposal (not ruled): the few equipment-related log lines
carry an `alert` field (TX alarm raised and cleared, drive alarm, safety disarm, the rig not
answering CAT during TX), each saying what happened, what smd did and whether it was confirmed, with
band and mode where relevant; the Log panel filters by level and "alerts only"; its icon shows a
chip counting alerts since the panel was last opened (live from the existing alarm events; across
restarts by the app's last-opened time against the log); Station Events is removed as above.

**Deferred (operator, 2026-11-11): "yes, defer it and carry on with C1c".** The Station Events
redesign (log viewer, alert chip, removal of the store) waits until the desktop UI is working.
Station Events keeps working unchanged meanwhile; nothing in the desktop shell depends on it. The
reviews' requirements (codex-056, codex-057; summarised in claude-126) and the open decisions (which
occurrences raise the chip, a dot or a count, how far back the panel reaches) are carried to that
ADR.
