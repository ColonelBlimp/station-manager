# Backlog — definitive ranked worklist

This is the only authority for priority. [`current.md`](current.md) names the active slice but never
re-ranks this list. Raw observations enter [`dogfood-inbox.md`](dogfood-inbox.md); selected work uses
one dossier under [`work/`](work/). Closed dossiers move to `archive/work/` and disappear from this
index.

Each `W-NNNN` identity is permanent; priority and status are not. Open a dossier only when selecting
that work. The expanded pre-decomposition backlog is preserved in Git at
`d0391ed7:docs/backlog.md` and is a historical record, not current truth.

## Release programme

Get to the next shippable state for 7Q8AC: clear P0 and P1 before opening a new P2 workstream. The
external operator is offline-first; theming and new product work are not ship gates.

**Functional first (operator, 2026-12-14):** the software runs (CAT, logging, forwarding, safety,
logbooks, contests) before the UI returns; W-0027's movable windows (A2's remaining windows, A4, A6,
B, B2) wait until then. The order, which P2 follows:

1. W-0029's Ignore test at the station, then its close; W-0027's A3 accepted at a normal session.
2. The drive-watch gap, W-0032 (safety: the exception to the inbox rule).
3. Backup and restore, W-0033.
4. Contests: a ruling on ADR 0101, then W-0023 built.
5. Forwarding: W-0010 outcomes 11, 1 and 2.
6. Packaging for 7Q8AC: W-0027's D2 to D6.
7. The inbox, item by item; then the UI.

CAT has no P2 item; W-0011 (P3) waits for a concrete problem.

## P0 — correctness and safety

Reserved for a defect that stops all other work (TX safety, data loss). None open.

## P1 — verified correctness, in order

None open.

Conditional: alpha.2 Finding #7 (false TX alarm at bridge open, W-0011) becomes P1 once passively reproduced.
W-0007's four findings (equal-version SM Cloud conflict, partial station baseline, concurrent QSO delete,
re-enrichment generation race) are all closed (2026-08-22).

## P2 — next workstreams

Open one workstream per active focus.

1. **W-0029 · SELECTED 2026-11-18 — [Daemon-owned operating sessions (ADR 0100's build)](work/W-0029-operating-sessions.md).** The Session moves into `smd`, one per sitting, for the panel, Map, email, export and FT8 repeat hold. Parts 1 to 9 are built and at the station; left: part 9's Ignore test at the station, then the close.
2. **W-0027 · SELECTED 2026-11-09 — [Electron desktop host](work/W-0027-electron-desktop-host.md).** Builds ADR 0102 (W-0026's outcome) in slices, each reviewed by the operator and Codex; baseline tag `pre-w0027`. Now: A3's acceptance at a normal session; D2 to D6 come sixth; the movable-window slices wait (ruling 2026-12-14).
3. **W-0032 · SELECTED 2026-12-14 — [Drive watch after a quiet receive slot](work/W-0032-drive-watch-after-a-quiet-receive-slot.md).** A transmission after a receive slot with no pushed meter reading is not watched for drive. Way A ruled 2026-12-14 (a meter-poll answer counts at the arm gate); pushed 2026-12-14 with its review fixes; installed 2026-12-16; used at the station 2026-12-17 (81 transmissions, all watched); accepted 2026-12-17.
4. **W-0033 · SELECTED 2026-12-17 — [Station backup and restore](work/W-0033-station-backup-and-restore.md).** A supported backup and restore of the whole station; today only hand-made copies are full, and SM Cloud holds contacts only. Outcome and criteria drafted 2026-12-17; its eight questions ruled the same day, and its preconditions (app closed, nothing keyed, nothing queued, SM Cloud at both); and what follows when SM Cloud and a backup differ; criteria 1 to 10 accepted the same day, with smd stopped for a restore; the mechanism, ADR 0105, accepted 2026-12-18.
5. **W-0023 · DESIGN — [Contest logging](work/W-0023-contest-logging.md).** ADR 0096 is accepted and ADR 0101 Proposed. Next: the operator's ruling on ADR 0101, then the build; no implementation is authorised yet. Reference case: the UK/EI DX Contest.
6. **W-0010 · SELECTED 2026-09-20 — [Improve forwarding, data, and synchronization reliability](work/W-0010-forwarding-data-and-sync-reliability.md).** Token rotation, duplicate-QSO resolution, legal bulk backfill, idempotent outcomes, and bounded reconciliation. **Outcome 9 CLOSED 2026-09-21** (failed-versus-waiting forwarder rows, `failure_class`, boot re-arm of auth failures, retry endpoint and card; accepted on test proof plus passive station evidence — the QRZ fixture had been discarded on 2026-09-12). Next, in order: outcome 11 (selected 2026-11-06), then outcomes 1 and 2; the rest stay unselected.
7. **W-0021 · SELECTED 2026-09-21 — [First-class QSO archives (ADR 0071 programme)](work/W-0021-qso-archives.md).** Stable archive and logbook identities with in-place adoption, managed catalogue and provisioner with last-known-good startup, create/list/activate over the attended restart, the shell archive selector, SM Cloud keyed by UUIDs. The C.2 refused-save ruling was accepted 2026-10-06 and 5C (config v6 and its data-aware downgrade) was built and deployed; 5F.4 (`73a992b0`…`ea7b189e`) and 5F.5, restore by archive and logbook UUID (`6aa99773`, docs `d93accc9`), are implemented and CI-green. Whole-archive provisioning (Q7, `smd provision`: a new managed file carrying the cloud archive's UUID) is implemented, reviewed and CI-green through `bb796a11`. On 2026-10-21 the station drills A and B and the scratch restore-and-provisioning rehearsal C passed, and 5F's acceptance criterion 6 closed; the pre-schema-7/8 smcloud dumps' retention condition is satisfied, and their disposal is the operator's decision. Next: the replacement candidate's release gates under the alpha.3 Option 1 ruling (alpha.3 superseded); The ADR 0087 removal shipped 2026-10-05.
8. **W-0002 · validation gate · OPEN — [Validate the reduced FT8 type-4 ladder on air](work/W-0002-ft8-type4-on-air-validation.md).** Confirm one operator-initiated completed exchange with a real nonstandard station; RF action always requires agreement for that occasion.
9. **W-0012 · OPEN — [Complete routed operator-experience follow-ups](work/W-0012-operator-experience-followups.md).** UI, map, onboarding, and diagnostic improvements not owned by W-0004. The three slices ruled 2026-09-19 (landing preference, "CQ run" header, Excel export) are independent post-freeze commits outside the data-model chain.
10. **W-0008 · OPEN — [Harden audited contract boundaries](work/W-0008-harden-audited-contract-boundaries.md).** Ordered persistence, configuration, API-wire, and frontend-wire correctness slices.
11. **W-0018 · OPEN — [Bring the embedded manual to release readiness](work/W-0018-bring-the-embedded-manual-to-release-readiness.md).** Page-by-page standing pass during dogfooding and a release gate before a public release; not a blocker for the next internal candidate (alpha.2 Findings #9, #10, #13, #14, #15).



## P3 — deferred or trigger-bound

1. **W-0011 · DEFERRED — [FT8 and rig refinements](work/W-0011-ft8-and-rig-refinements.md).** Pick only a concrete operator-recognized problem; preserve TX safety and operator initiation.
2. **W-0013 · DEFERRED — [Infrastructure and integration seams](work/W-0013-infrastructure-and-integration-followups.md).** SSE, hardware enumeration, IoC, multi-tab ownership, UDP compatibility, and multi-instance migration work require a consumer or trigger.
3. **W-0009 · ADJACENT-WORK — [Maintainability audit residuals](work/W-0009-maintainability-audit-residuals.md).** Tighten verified package, build, test, and browser gaps without a broad sweep.
4. **W-0015 · ADJACENT-WORK — [Logging observability residuals](work/W-0015-logging-observability-residuals.md).** Three low-urgency items remain after the logging audit closed.
5. **W-0016 · TRIGGER-BOUND — [Sanitize PSK Reporter string fields](work/W-0016-sanitize-pskreporter-string-fields.md).** Await adjacent work or demonstrated harm, plus the operator's strip-versus-space decision.
6. **W-0017 · ADJACENT-WORK — [De-flake CI-observed environment-sensitive tests](work/W-0017-deflake-bridge-sse-streaming-test.md).** Sub-items of one flake class: the bridge streaming-startup barrier, the evidence concurrent-SQLite lock, and DR3's token check. Fix each deterministically (observable barrier; busy handling/retry), not with bigger timeouts. **Sub-item A closed (`544fb62a`, CI green 2026-10-13)**: a publication-order race, reproduced deterministically. Sub-item B was fixed in `e7237b3a`. **Sub-item C closed (`20b879e3`, CI green 2026-10-14)**: DR3 counted the adopter's unauthenticated version probe, reproduced deterministically.

## Designed or parked — not queued

- **W-0014 · PARKED — [Deferred product workstreams](work/W-0014-deferred-product-workstreams.md).** Discovery inventory only; each member needs go-ahead and its own design/dossier before implementation.
- **FT8 Field Day UI:** blocked until the relevant contest; not a 7Q8AC ship concern.
- **Daemon-initiated FT8 sequencing:** out of scope. Sessions remain operator-initiated; an open event subscription is the presence signal, not proof that a person remains at the desk.
- **Design our own sequencing/timing:** future thinking, not selected work.

## Maintenance rules

- No struck or resolved items remain here, including nested substeps; remove completed substeps once
  their durable outcome exists in a dossier, `archive/work/`, or the preserved Git record.
- Do not add evidence, alternatives, acceptance criteria, incident chronology, or implementation
  diaries to this index. Put them in the linked dossier, an ADR, or a cold record.
- Keep this file at or below 10 KiB. New open work gets the next immutable `W-NNNN` and one terse
  ranked row.
