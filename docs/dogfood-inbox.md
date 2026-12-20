# Dogfood inbox

Raw dogfooding notes for later triage.

## Notes
- [2026-09-15] Operator, during the FT8 soak run (20 m, build alpha.2-97): plans to shift to 30 m later and reports that 30 m "did cause some USB/serial issues (interference)" on an earlier occasion — RF into the USB/serial path on the DX Commander vertical (30 m is on that profile). Not yet seen in a log I watched; the watch now passes every serial/CAT/liveness line regardless of level so the band change is covered. If it recurs: capture the exact log sequence (rig quiet / reconnect / write errors) with times and the rung that was keying, before any triage.
- [2026-09-20] evidence database: how is it accessed and how to make use of its data? — **Answered 2026-10-06 (triage):** `evidence.db` is a local, station-global SQLite file, normally `<data_dir>/db/evidence.db`; an old external layout keeps a file already found beside `datastore.path` there, and a file in the old working-directory location is moved there at startup, or left in place if its WAL cannot be folded first (`internal/evidence/relocate.go`, `internal/archive/paths.go` `Paths.Evidence`, `cmd/smd/lifecycle_adapters.go` `initEvidence`). New slot observations come from FT8 while `evidence.capture` is on (default off) — each useful decode with its context, plus coverage and loss intervals — but the evidence service also writes at its own startup (schema migration, antenna-profile activation) and from its workers (retention purges and receipts, sync bookkeeping when `evidence.sync` is on) (`internal/evidence/service.go`, `schema.go`). Ways in today: (1) `GET /v1/evidence/status` — capture state, disk usage, row counts, sync and retention totals; counts only, never rows, and no SPA view calls it (api-endpoints.md, Evidence capture); (2) with `evidence.sync` on, rows travel to SM Cloud (`PUT /v1/evidence`), which stores them but serves no read endpoint yet — the spot-network design (Draft 3) plans the public "on air / heard / queued" page from them; (3) the file itself, read-only with `sqlite3` (it is a WAL database; SQLite allows readers beside a writer, https://sqlite.org/wal.html — not tried on this station). There is no query endpoint, export or in-app view of the observations. Whether capture is on at this station was not checked (config.json not read). Any UI for them (e.g. "who heard me", band-opening history) is a design question for the operator; nothing proposed.
- [2026-10-21] Settings → Forwarding is confusing: two "SM Cloud" sections on one page. The destination row "▶ SM Cloud [DISABLED]" (under "Where each logbook in archive Drill uploads", collapsed by default, holds the per-logbook enable checkbox) and the station account "▼ SM Cloud service and token" (under Station accounts, expanded). During drill A Part 2 (2026-10-21) the operator took the expanded account section for the destination and could not find the logbook checkbox; the collapsed destination rows also hide the only control the page exists for. Screenshot: ~/Pictures/Screenshots/Screenshot_20261021_090500.png — **Triage 2026-10-21 (agent): usability defect.** In the code, both disclosures start collapsed and open by themselves to show an unsaved edit, or, for a destination, a field a refused save marked (`frontend/app/src/lib/config/DestinationsSection.svelte:228-231`, `ForwardingSection.svelte:145-148`). The account card also opens from its summary or the destination card's account links (`ForwardingSection.svelte:76-80`). The trigger for its expanded state in the screenshot is not recorded. The cards share the leading words "SM Cloud", and the destination card hides the per-logbook enable control when collapsed.
  - **Design direction (Codex review, 2026-10-21; not implemented):** on arrival, an operator can find Drill's upload switch and distinguish upload selection from shared connection settings. Open every destination card by default. Use **"Upload to SM Cloud"** for the destination and **"Connection settings — SM Cloud"** for its station account. Keep account cards collapsed initially; retain explicit opening links and visibility of unsaved edits and validation errors. Carry this into Settings → Logbooks (W-0021, after the 5F checkpoint), which reshapes the same page; priority remains with the backlog. Implementation is not authorised.
- [2026-10-21] `smd` with an unknown first argument starts the daemon. `smd version` (the agent's error during C's preparation, recorded in W-0021) is not a subcommand: `dispatchSubcommand` returns `handled=false` (`cmd/smd/main.go:142-145`), and `run()` calls `flag.Parse()` without checking `flag.NArg()` (`cmd/smd/main.go:190-191`). The stray positional argument is ignored, and a full start follows on the default configuration: the live databases opened, forwarder workers and the reconciler started, and the rig's serial port tried. Only the occupied port 8080 stopped it. — **Triage 2026-10-21 (agent; the operator classified it as a CLI defect): defect, follow-up work, not authorised for implementation.** The likely fix, an inference: refuse any positional argument (`flag.NArg() > 0`) with "unknown command" and the subcommand list, before the config load or any open, and exit `ExitError`. This needs a RED test through `dispatchSubcommand` and `runDaemon`'s seam, showing that `smd version` exits non-zero without starting. Whether `smd version` or `--version` should exist is a separate operator decision. Priority goes to the backlog by ruling.
- [2026-10-22] the ui is saying 4 qsos but only 3 new qso were logged with this install - maybe browser cache? — **Triage (Codex review, 2026-10-22):** confirmed carry-over from the first test lane in the reused tab’s `sessionStorage`, not a fourth daemon QSO. The operator identified A2-06’s test QSO among the four Session rows; the second lane’s daemon and Logbook retain the same three QSO UUIDs across the upgrade. Both promised throwaway profiles were unused. A2-08’s migration/retention outcome passes; fresh-profile isolation is not claimed. The related archive-switch concern remains inferred from code and unexercised: carry it into B2 / W-0021 with Session rows/count and edit/export checks, distinguishing same-archive reload from an archive change. See [alpha.4 Finding #5](reports/dogfood-acceptance-v2.0.0-alpha.4.md#findings). No implementation authorised. **Follow-up ruling, 2026-10-23:** B2-09 passes; B2-10 and B2-11 confirm the archive-switch defect in a fresh profile. The mixed Session list and false-success incomplete export (Findings #5 and #6) hold alpha.4 before A3; fix both for a replacement candidate and rerun the affected gates. Country presentation and the stale-file explanation are lower-severity follow-ups (#7 and #8). No waiver or implementation authority is granted; see the acceptance record’s B2 review and release disposition.
- [2026-10-23] at the main shell there is nothing that indicates what callsign is being used as the logging station's callsign. With the advent of Archives and multiple logs, this might be an important feature to add so that the Operator can quickly determine they are using the right callsign
- [2026-10-28] cabrillo format session and logbook export
- [2026-10-31] the phone/cw panel should not be the std phone/cw panel so that we can modify the contest panel for each contest - indeed, I think each contest might need its own layout or the possibility of such
- [2026-10-31] Contest dates are hard-coded in the header dropdown's catalogue (frontend/app/src/lib/operate/contest.svelte.ts CONTESTS); they should not be — operator, to look at later.
- [2026-10-31] No Logbook → Export ADIF: the Logbook view has no export; only Session → Export… (the tab's session list) produces ADIF. The contest's Cabrillo needs every member of the occurrence, whatever tab or session logged it.
- [2026-10-31] contesting should support: http://scoredistributor.net/index.php — **Findings (agent, 2026-10-31, from http://scoredistributor.net/devinfo.php and instructions.php):** WA7BNM's relay that forwards real-time scores to the online scoreboards (COSB, Live Contest Score Server). A plain-HTTP POST of `<dynamicresults>` XML to http://scoredistributor.net, no authentication (N1MM leaves user/password blank); required: contest (Cabrillo name), call, class (Cabrillo category attributes), score, timestamp; optional per-band qso/point/mult breakdown; text replies (`OK-Forwarded`, `Invalid data-score`, …); posting interval not stated (Win-Test instructions suggest 1–2 min). The poster and an opt-in setting are small; the **live score is the work** — Station Manager computes none, and `score` is required — so it needs per-contest scoring in the contest catalogue, with the W-0023 UK/EI scoring facts re-verified first. Not for the 2026 SSB event.
- [2026-10-31] Contest config system (operator): contest definitions as JSON — an embedded `contests.json` plus an operator override in the working directory (the `modes.json` pattern), served by the daemon (`GET /v1/contests`) and loaded by the form instead of the hard-coded catalogue: occurrences (dates), mode, bands and frequency segments, exchange fields, Rcvd # default, district list, Cabrillo name. The UI warns when operating outside the contest's rules. Ruled 2026-10-31: the band/segment/mode warning is built for the UK/EI SSB event now from the existing catalogue; the JSON system follows the contest.
- [2026-10-31] Contest mode needs a more intuitive way in and out (operator): the shell-header Contest checkbox and dropdown are a stopgap for the UK/EI DX SSB 2026 event. Entering contest mode, choosing the event, and finishing it (including stopping early) should be one designed flow — with the per-contest panel and the `contests.json` catalogue. For this event: Contest switches itself off when the contest ends, and the Phone card warns when logging outside the contest's hours.
- [2026-10-31] FT8 view, Rig panel: the "not the FT8 data mode (DATA-U) — pick the band to set it" warning sits inside the Mode readout box, stretching it and misaligning the Band/Mode/VFO row (seen with the rig on USB after SSB contest use). Move it onto its own full-width line under the row. (Operator, 2026-10-31: after the contest.)
- [2026-10-31] FT8 view, Rig panel: the Mode readout has no way to set the FT8 data mode itself — the only route is picking the band. Add a "Set FT8 mode" action beside the warning that does what picking the band does. The read-only Mode (no USB/LSB dropdown on FT8) is by design: the FT8 profile owns the mode. (Operator, 2026-10-31: after the contest.)
- [2026-10-31] FT8 view: the card is titled "Rig Control" but there it only changes band (which sets the FT8 frequency and data mode), swaps VFOs and tunes — the mode is the FT8 profile's. The title promises more than the FT8 card does; rename it there, or show the controls it implies. (Operator, 2026-10-31: with the FT8 Rig panel items, after the contest.)
- [2026-10-31] Purge the non-real 7Q7EB contact (2026-08-06 06:32Z, 20m SSB, uuid 019fd5c5-efcc-7193-be4f-1fee532ee315) from Station Manager (operator: not a real contact). It was never uploaded to QRZ or ClubLog — the one-contact gap behind QRZ showing 8,130 against Station Manager's 8,131 — but SM Cloud holds it (reconcile, 2026-09-21), so the purge must reach SM Cloud too. After the contest. 2026-11-02: operator confirms it was logged by mistake but says leave it for now (harmless); it was correctly left out of the 2026-11-02 email to the QSL manager. When done: no SPA delete yet (alpha.5 Finding #3), so `DELETE /v1/qso/<uuid>` — soft-delete + audit row; queues deletes to clublog, qrz, smcloud; QRZ settles as a no-op (no LOGID, qrz.go), ClubLog sends delete.php and the code treats its 2xx "Not Deleted" as success (clublog.go comment, unverified against ClubLog docs); SM Cloud removes its copy.
- [2026-10-31] TN8GD (Republic of the Congo, 10m FT8) shows no flag in the Logbook: it was saved without a DXCC entity number. Cause: internal/enums/dxcc/dxcc-entities.json, the prefix → DXCC-number table, was generated from the operator's own log (scripts/gen-dxcc-entities.py) and covers only the 166 entities already worked; TN (DXCC 412) is missing, so every first-ever entity is saved without its number and the flag (keyed on DXCC) is blank. Country name, continent and zones are right; uploads unaffected (QRZ/ClubLog derive DXCC). Fix after the contest: fill the table with every current DXCC entity from an authoritative list, then Re-enrich TN8GD.
   - [2026-11-24] The cause was the DXCC catalogue, built from a log and holding only the entities worked by then: `TN` had no number. The catalogue is now generated from the Amateur Radio Country Files' list and carries all 346 entities (`TN` is 412); see work item W-0031. A contact already stored without its number is not changed by that.
- [2026-11-01] "Contest is off — contacts you log now won't count in UK/EI DX SSB" sticky warning showed on the FT8 page after the operator unticked Contest to work FT8 on 80m during the contest's hours (operator had not seen it before; screenshot 04:22 local). By design (Header.svelte offWarning, 48af7b77), but misleading off the Phone/CW card: an FT8 contact can never count in an SSB contest, Contest on or off. Show it only where it can be acted on (Phone/CW view, or a contest whose mode matches the view), or reword. For after the contest.
- [2026-11-01] Rig Control doesn't remember previous settings, particularly mode — (operator, contest day 2, moving between FT8 on 80/40 and Phone on 20/15/10). Evidence (smd.log 02:50–03:16Z): FT8 band picks send set_freq to the FT8 dial + set_mode DATA-U (rig.svelte.ts ft8SelectBand); Phone/CW band picks send set_band and rely on the RIG's band-stack recall for mode (selectBand) — SM keeps no per-band mode of its own. So after FT8 on a band the rig's stack for that band holds DATA-U at the FT8 dial, and a Phone pick of that band brings it back (operator then set USB/LSB by hand: 02:57:56Z LSB, 03:15:13Z USB). Bursts of 6–7 set_band 20m in a few seconds (02:58:03Z, 03:00:25Z, 03:15:06Z) look like repeated presses trying to reach SSB — whether a repeated band select steps through the FTdx10's band-stack registers is UNVERIFIED (needs the FTdx10 manual/CAT reference). Scenario to confirm with the operator. Likely want: Phone/CW remembers its own last freq+mode per band (independent of the rig stack FT8 overwrites). For after the contest.
- [2026-11-02] ukeicc-cabrillo.py: when a contact errors (e.g. UK/EI with no district), its serial is also listed under "unused serials (gaps, expected)" — the gap list is computed from the written rows only, so 011/012/070/154 showed as gaps beside the real 004/020/058/161. Compute gaps from every member's STX, not just the rows that passed. Found generating the 7Q5MLV UK/EI DX SSB entry. For after the contest.
- [2026-11-02] changing from DIGI mode to PHONE/CW should remember the last settings (freq, mode, etc) or have defaults if now 'last settings' are available. It is a lot of friction to change from FT8 to Phone and find the mode is FT* and the freq is the FT8 freq.
- [2026-11-04] Lookup-cache names that are not valid UTF-8: the station's `reference.db` (W-0024 R4 backup copy, 2026-11-04) holds 15 `contacted_station.name` values stored as TEXT that are not valid UTF-8. Found when a row-snapshot helper failed to decode them. Their encoding and origin (which lookup source, and when) are unknown. Not yet triaged. Evidence: W-0024 acceptance record, entry 27.
- [2026-11-04] Support the NCCC FT4 Sprint (operator question; rules https://www.ncccsprint.com/ft4ns.html, read 2026-11-04): weekly, Thursdays 0100–0130 UTC, FT4 only on the standard FT4 dials (80 m 3.575, 40 m 7.0475, 20 m 14.080, 15 m 21.140, 10 m 28.180, 6 m 50.318, 160 m any), 100 W maximum. The exchange is the **grid square only**, NA VHF style; the runner sends "CQ TEST <call> <grid>". Scoring: QSOs × grid multipliers per band. Reporting: post the score to 3830 and upload to LoTW; the FT4 page names no Cabrillo file. A contact counts without the closing RR73/73 (WSJT-X Improved 2.7.0-rc2 has an "NCCC Sprint" short-protocol option; plain WSJT-X uses NA VHF). **Today (agent code reading, not tested):**
  - Supported: FT4, the dials, and a CQ modifier ("CQ TEST", `internal/ft8/caller_sequencer.go`).
  - Missing: an NA VHF grid-exchange sequence. Our ladders exchange signal reports, and Field Day is the only special exchange. Answering a "CQ TEST" parses it as a plain CQ (`internal/ft8/sequence.go`) and uses the report ladder, which is the wrong exchange; what happens when the runner then sends "R <grid>" is unverified.
  - Missing: the two-phase short protocol, a contest tag on the logged QSOs, and sprint scoring.
  - Needs a new sequencer mode for both calling CQ and answering (`internal/ft8/AGENTS.md` checklist), designed with W-0023's contest work. Until then, use WSJT-X.
- [2026-11-06] FT8 repeat hold, 12m Japan pile-up 2026-11-06: JE1TRF held as "already worked on 12m FT8. Held, not answered." (earlier QSO 2026-07-04 13:49Z, 12m FT8, -13/-17); operator pressed Ignore (log: "repeat declined (operator pressed Next)") at 06:50:59 local, re-held after a new Call CQ at 06:51:23 (declines last one run), Ignored again 06:52:09, then 6 calls skipped (declined_repeat). Also JA0OZZ x3 and JF1RYU x1 skipped as repeat_while_another_held (one hold at a time). Operator: "If a QSO was declined because of too many repeats attempts at a rung (it was a big pileup), then a later attempt should not be refused - the warning message was not clear about the situation." Facts: the hold is worked-before (band+mode), not rung stalls (stalled_this_round / stall_cooloff did not fire). Open with operator: (1) wording should say WHEN the earlier QSO was / that it is not this run; (2) should an Ignored repeat be allowed back later in the same run? Evidence: smd.log 2026-11-06 06:39-06:58 local; internal/ft8/caller_sequencer.go:683-711; frontend/app/src/lib/operate/Ft8Operate.svelte:395-431.
  - Operator ruling 2026-11-06: (1) "The hold does not need to give the time, the operator should know if a QSO was logged or not with the station." (2) "An ignored repeat should be allowed back, IF there is no QSO in that session." Open: what "allowed back" means (held again for Answer anyway / Ignore, or answered without a hold), and which "session" (the FT8 run, the operating session shown in the Session panel, or the day).
  - Operator 2026-11-06: "session" = the operating session shown in the Session panel. On "allowed back": "The problem is the wording. If a contact is started but repeats x3 (and the setting is x5), the Op abandons. The next contact is made. The previous Abandoned contact ties again at this point is should be allowed?" Code facts (agent): that case is already allowed: an abandoned/parked answerer is excluded only for the current CQ round (`stalledCalls`, internal/ft8/caller_sequencer.go:922) and the exclusion clears when the next contact completes (:366) or nobody else is calling (:946); operator_pick never excludes (:907-918). JE1TRF was not that case: no contact was started with it today; it was a worked-before hold from the whole logbook (QSO 2026-07-04), so "already worked on 12m FT8" read as "worked in this session". Direction so far: no date in the hold; the hold's wording must not suggest this session; an Ignored repeat with no QSO in the Session panel's session should be allowed back.
  - Operator ruling 2026-11-06: an Ignored repeat that is allowed back (no QSO with it in the Session panel's session) is **answered directly**, without a hold. Not yet designed or built; triage owns priority.
- [2026-11-06] Operator 2026-11-06: "We need a way of rebuilding/backup/restore". Today's gap (agent, code reading, not exercised): SM Cloud rebuilds QSO data only — `smd provision` recreates a cloud archive as a NEW managed file (archive + logbook UUIDs, metadata, QSO rows incl. tombstones, default; internal/archive/provision.go) and `smd restore` fills an existing logbook by identity (cmd/smd/restore.go). NOT rebuilt from the cloud: config.json (settings, rigs, lookups, all credentials incl. the SM Cloud token restore needs), destination bindings (logbook_destination), the upload queue (qso_upload), qso_history, operator_event, contest_serial_allocation, evidence.db; reference.db is a refillable cache. Only logbooks with an enabled SM Cloud binding are in the cloud. Unverified: recreating a lost LEGACY Home (provision builds managed files and never writes over an existing one). Full recovery today relies on the stopped-daemon tarball backups taken by hand (~/sm-backup). Wanted: a supported, operator-facing backup / restore / rebuild path covering everything above.
- [2026-11-06] Session email 2026-11-06 09:00 local: "session email: some rows changed or were removed between compose and stamp; not marked" (stamped 137, sent 138). Cause (agent, from smd.log + code): the email composed at 09:00:13 with TJ1GD's QSO (id 8566, 06:58:46Z) at its then revision; the once-a-minute ClubLog/QRZ uploads at 09:00:19 wrote their upload stamps on that row, bumping its revision ("stamp sync: re-enqueued revision-bumped rows"); the stamp at 09:00:21 matches by revision (internal/api/handler_session_email.go:270-306), so TJ1GD was sent but left unmarked (no sm_fwrd_by_email_status) and would be re-sent by a later session email. Operator wants it looked at: upload-status stamps should not make a row count as "changed" for the session-email mark. Likely to recur whenever a session email is sent within ~1 min of the last QSO.
- [2026-11-06] Map vs Session panel (2026-11-06, 4-window check): a newly opened Map window still showed this morning's contacts while the Session panel in the new windows was empty. By design today (agent, code reading): the Map plots QSOs logged in the last N hours (operator-picked window, default 6 h, persisted as `sm-map-window`; frontend/app/src/lib/map/mapData.svelte.ts:1-16 — "no session entity … 'this sitting' is just 'QSOs in the last N minutes'", ADR 0049 rejection), while the Session list is per tab and per archive (ADR 0094), so a new window starts empty. Operator: "We either change the design or log it in the manual. That I didn't expect it suggest we need to change this." Leaning: change the design (revisit the ADR 0049 decision) rather than only documenting it.
- [2026-11-07] FT8 compound-call answer has only 3 rungs (operator: "There is only 3 rungs?", screenshot 07:29 local). Answering `CQ 6W/IK2HKT` ran ADR 0048's reduced type-4 ladder: `6W/IK2HKT 7Q5MLV` (sent 07:29:15, 07:29:45, 07:30:15) → their RR73 → our 73, no grid or report; no reply, abandoned 07:30:45 ("type-4 no answer after max repeats"). Agent findings: (1) ADR 0048's premise "no room for a grid or a signal report… a protocol consequence" holds only for type 4. QEX Jul/Aug 2020 (Franke/Somerville/Taylor, the ADR's own citation, https://wsjt.sourceforge.io/FT4_FT8_QEX.pdf): "message type 1 conveys any call enclosed in angle brackets as a 22-bit hash code"; its c28 field is "Standard callsign, CQ, DE, QRZ, or 22-bit hash". So a standard message such as `<6W/IK2HKT> 7Q5MLV -12` is valid, and reports could be exchanged. (2) The real limit is our encoder: go-ft8 v0.9.0 `pack28` (`ft8/pack.go`) has no 22-bit-hash path for a bracketed call in a standard message. ADR 0048's revisit trigger ("go-ft8 adds type-4 grid/report forms") names the wrong capability. (3) Possible cause of non-completion: in our type-4 opening OUR call goes out as a 12-bit hash, which the far station resolves only if it has recently decoded 7Q5MLV in full (ADR 0048 caveat); a type-1 message would spell our call and send theirs hashed, which their software shows as their own call (QEX: "or perhaps 'mycall', if it maps to that code"). UNVERIFIED: which message sequence WSJT-X actually uses for a nonstandard-call QSO (believed to exchange reports with hashed calls, from memory only); the WSJT-X User Guide §7.5 could not be read. Verify against §7.5 or the WSJT-X source before any design. Also seen: the run line reads "Run live — working 6W/IK2HKT (first come)" for a contact the operator chose (RunSurface.svelte shows `orderWord` whenever an auto run is armed and a contact is active).
- [2026-11-07] UI framework question (operator: "I am still thinking if there is an alternative UI framework - what about using Electron? Keeping the daemon, but using Electron to be the frontend?"). Agent notes, not a decision: the only sensible form keeps `smd` and the existing Svelte 5 SPA, with an Electron shell loading `http://127.0.0.1:8080`; no rewrite, no new API. Would address browser-shell issues: Firefox-specific findings (F4 disabled-button reason invisible, F6 refused reload), stale tabs after upgrade, browser shortcut clashes; adds window lifecycle control (confirm on close, single instance, restore windows, reload after upgrade), native menus, notifications, tray, autostart, file dialogs. Would NOT address shared state across windows (ADR 0100 fixes that in the daemon) or anything in FT8, rig, contest or logging. Costs (general knowledge, unverified for this project): bundles Chromium + Node (very roughly 100–200 MB), fast release cadence with Chromium security fixes to ship, second package, hardening (contextIsolation, no Node integration, local URLs only); the browser stays for remote access. Alternatives: Tauri or Wails (system web engine; on Linux WebKitGTK, with its own quirks), or stay in the browser and fix quirks. Suggested path: name the problems first, decide by ADR; a one-day spike (Electron shell loading the existing SPA, no app changes) if still attractive. Operator also: "I am getting a sense that session management is becoming rather complicated..."

## Triage proposal — 2026-11-06 notes (agent; reviewer-corrected 2026-11-06; PROPOSAL, backlog unchanged)

Scope was checked against the code; nothing is implemented. The order is by operator impact, not
by size. The reviewer supports the order and the homes. These are review recommendations, not
implementation authorisation; the operator's decisions are marked under each item.

- **Cross-cutting: one operating session, owned by the daemon (operator direction 2026-11-06).**
  - **The connection (agent):** items 2 (FT8 repeat hold after Ignore) and 5 (Map versus Session)
    share a root cause. Station Manager has no single "operating session":
    - the **Session panel** uses this tab's sitting (`sessionStorage`, ADR 0094);
    - the **Map** uses the last N hours of the logbook (ADR 0049 rejected a session entity);
    - the **FT8 repeat hold** uses the whole logbook, same band and mode;
    - the **daemon** knows no session at all.

    The Map surprise and most of the FT8 draft's machinery (deciding-tab verdicts, hold ids,
    stale-intent refusal, single-use bypasses) follow from that.
  - **Operator direction:** "The daemon session is the cleanest and gives us one authority on the
    matter." One daemon-owned operating session that the Session panel, the Map and FT8
    eligibility all follow.
  - **Consequences:**
    - this needs a **new ADR** that revisits ADR 0049's rejection of a session entity, and ADR
      0094's per-tab Session list;
    - it must define when a session starts and ends (manual, an activity gap, the UTC day, or
      another rule), and how it relates to archives and logbooks;
    - item 2's deciding-tab draft is **on hold**: it is expected to be replaced by a daemon-side
      check against the daemon session;
    - item 5 is expected to resolve as "the Map follows the daemon session".
  - **Status:** direction only. No ADR is written and nothing is authorised. It is to be designed
    before items 2 and 5 are approved.
  - **Operator inputs on starting and stopping (2026-11-06, for the ADR):**
    - **"Mixed plus extended":** sessions start and end automatically by activity, plus a manual
      "New session". **Extended:** the operator can **restart** a session.
    - **On browser close:** the operator could be prompted "Close session?".
    - **Changing archive or logbook mid-session closes the session.** The operator considers this
      probably the easiest rule. Agent: it aligns with today's per-archive Session lists. A
      logbook change is a default change, which already restarts the daemon. A plain restart
      (power cut, deploy) would **not** close the session.
  - **To settle (agent questions):**
    - **(a) "Restart" a session:** does it mean resuming a session already closed (continue adding
      to it), or starting a fresh one?
    - **(b) The browser-close prompt.**
      - **The limit:** a page cannot show its own question on close. Firefox shows only its
        generic leave-page dialog. Observed in this record's station run (acceptance entry 21):
        "This page is asking you to confirm that you want to leave…". That dialog cannot tell a
        close from a reload, and the page cannot act on the answer after leaving.
      - **More:** with several windows open, closing one should probably not close the session.
      - **Possible alternative:** ask on the **next open** instead: "Continue the previous
        session or start a new one?"
    - **(c) The activity gap:** how long without a QSO ends a session automatically. The operator
      sets the threshold.
  - **Operator answers (2026-11-06):**
    - **(a) "Restart" = pick up:** a closed session can be resumed, and new QSOs are added to it.
    - **(b) Ask on opening, not on close:** "Continue the previous session or start a new one?"
    - **(c) The gap is configurable.** Reasoning: contests often require minimum off-times
      (around 1 h), and the session should not close during a contest.
  - **Agent notes for the ADR:**
    - **Pick-up makes an early automatic close cheap to recover from.** That lowers the cost of
      choosing the gap wrongly.
    - **During a contest, two options:**
      - the gap's default exceeds typical contest off-times;
      - or automatic closing is suspended while a contest is selected (the Phone form's contest
        toggle or the header's contest selection, W-0023).

      Which to use, and the default gap, are the operator's numbers.
    - **Still to define:** what "activity" is (a QSO logged, or any operator action), and whether
      FT8 decoding alone keeps a session open.
  - **Today's baseline (agent, 2026-11-06):**
    - The **Session panel** list spans the life of the browser tab (`sessionStorage`). It
      survives reloads (including the automatic reloads after a default change or archive
      switch), daemon restarts and every new FT8 run, and ends when the tab closes.
    - It also feeds the session email, which receives the UUIDs from the tab
      (`internal/api/handler_session_email.go:44`).
    - **Its flaws:** it belongs to one tab (new windows start empty; the Map's time window
      disagrees), and nothing outside the tab can see it (not the daemon, FT8 eligibility, the Map
      or other windows).
    - FT8 **runs** are shorter: from Call CQ, or answering a CQ or starting auto-work, until Stop
      or abandon. Each has a `RunID` (`internal/ft8/sequencer.go:2356-2370`), and its QSOs carry
      `APP_SM_RUN_ID`. A daemon session would sit above runs.
    - **`smd` keeps no session list:** no session table, no session id on QSOs.
      `session.terminated` is a Station Events kind for an FT8 contact ending
      (`internal/stationevents/stationevents.go:42`).
  - **Operator direction (2026-11-06):** "this is what we need to design — something that looks
    and feels the same" as today's Session panel, but daemon-owned, without its flaws. Session
    controls (buttons; "I suspect they will be needed") go on the Session panel.
  - **ADR drafted (2026-11-06):** [ADR 0100](decisions/0100-daemon-owned-operating-sessions-with-explicit-membership.md),
    Proposed, design only. Activity, the default gap and contest policy are left for operator
    ruling; item 1 stays independent. Nothing is authorised.

1. **Session-email mark skipped after an upload stamp** → home: W-0010 (forwarding data and sync
   reliability; session email is forwarding by email). **Not selected:** W-0010's earlier selection
   was outcome 9, now closed.
   - **Observed:** a QSO sent in the email but not marked, because the ClubLog/QRZ upload stamps
     moved its `revision` between compose and mark. It would be re-sent by a later session email.
   - **Intended:** a row whose contact content, as represented in the attachment, is unchanged is
     marked. A real content change or a deletion leaves it unmarked.
   - **Evidence:** `smd.log` 09:00:13–21 local; the mark matches `(id, revision)`
     (`internal/database/sqlite/api_context.go:2433-2480`); every `qso` update bumps `revision`
     through the trigger (`log/0005_qso_revision.up.sql`, ADR 0050).
   - **Scope, not small:** `revision` is the SM Cloud sync marker, so stamps must keep bumping it.
     The mark needs its own content comparison.
   - **Reviewer recommendation:**
     - compare the contact content represented in the attachment, excluding delivery bookkeeping
       and storage metadata such as `revision` and `modified_at`;
     - **enumerate the excluded fields before implementation**;
     - enrichment changes that alter the exported contact content **count** as changes;
     - keep comparison and marking **atomic**, keep rejecting deleted rows, and keep the
       `revision` bumps and their cloud propagation.
   - **Impact:** a repeat email to the recipient. **Reproduced when an upload stamp overlaps
     compose-to-mark.** The evidence establishes the race, not its frequency.
   - **Acceptance:** separate cases for:
     - a stamp-only change (marked);
     - an actual content change (unmarked);
     - a deletion (unmarked);
     - a mixed batch (each row judged on its own);
     - SM Cloud still receiving every revision.

     This fixes one cause of repeat email, not general email idempotency.
   - **Operator decision (2026-11-06, "agreed", following the reviewer's recommendation):**
     compare exported contact content, excluding explicitly listed delivery bookkeeping and
     storage metadata; enrichment changes that alter that content count. The exact exclusion
     list is reviewed before implementation. **Not authorised for implementation.**
   - **Draft exclusion list (agent, 2026-11-06; revised after review; PROPOSAL, not authorised):**
     - **The comparison:** the fields **actually emitted** for each record by the attachment path
       (`adif.QsoToRecord`, `internal/adif/adif.go:114`, written by `adif.ComposeToAdifString`,
       `internal/api/handler_session_email.go:176`). It is not every member of `adif.Record`:
       embedded structs also carry non-exported metadata.
       - The composed record's emitted fields are compared with the current row's, field by
         field, with the excluded fields removed from both.
       - It runs in one transaction with the mark, so comparison and marking stay atomic.
       - Deleted rows stay unmarked.
     - **Excluded: delivery bookkeeping emitted by this path:**
       1. `clublog_qso_upload_date`, `clublog_qso_upload_status`: the ClubLog forwarder's stamp
          (`internal/forwarding/clublog/clublog.go:315`). These caused the observed race.
       2. `qrzcom_qso_upload_date`, `qrzcom_qso_upload_status`: the QRZ forwarder's stamp
          (`internal/forwarding/qrz/qrz.go:203`). These caused the observed race.
       3. `app_qrzlog_logid`: QRZ's per-QSO log id, provenance that is not client-editable
          (`internal/qsoservice/update.go:102-103`).
       4. `sm_qso_upload_date`, `sm_qso_upload_status`: the SM upload stamp.
       5. `sm_fwrd_by_email_date`, `sm_fwrd_by_email_status`: the email mark itself. A re-send of
          an already-emailed row emits it.
     - **Excluded as prospective policy:** `qrzcom_qso_download_date` and
       `qrzcom_qso_download_status` exist in `adif.Record`, but the current `QsoToRecord` does not
       populate them, so this attachment path does not carry them today. They are excluded in case
       a later path does.
     - **Not compared, because this path does not emit them** (storage metadata): `id`,
       `logbook_id`, `dedupe_key`, `revision`, `modified_at`, `created_at`, `deleted_at`
       (deletion is rejected separately), `country_details`, `contact_history`.
     - **Counted as contact content:** every other emitted field, including:
       - `APP_SM_QSO_ID`. The QSO's UUID **is** exported under this name and stays in the
         comparison;
       - `APP_SM_RUN_ID`, `APP_SM_CONTEST_START`, and `APP_SM_REQUEST_QSL` (the request-QSL
         flag);
       - **the exported QSL fields** (`qsl_sent`, `qsl_sent_via`, `qslsdate`, `qsl_rcvd`,
         `qsl_rcvd_via`, `qslrdate`, `qsl_rcvd_notes`, `qslmsg`, `qslmsg_rcvd`, `qsl_via`). Per
         the reviewer's recommendation, they affect what the recipient needs to know;
       - the exported enriched values, held in the contacted-station fields (`COUNTRY`, `DXCC`,
         `CQZ`, `ITUZ`, `CONT`, `NAME`, `QTH`, `ADDRESS`, `EMAIL`, `GRIDSQUARE`, `LAT`, `LON`,
         `IOTA`, `DISTANCE`, `ANT_AZ`, `ANT_PATH`). Per the decision, an enrichment change that
         alters them counts;
       - the logging-station `MY_*` fields, `OPERATOR`, `STATION_CALLSIGN`, `OWNER_CALLSIGN`.
     - **Not in the model:** no LoTW or eQSL fields exist.
     - **Selected 2026-11-06:** the operator authorised the fix, design first. The transaction design
       is W-0010 outcome 11 ([dossier](work/W-0010-forwarding-data-and-sync-reliability.md)).
     - **Coverage of today's attachment:** it carried 49 distinct fields
       (`sent-adif/session-20261106-070013.adi`). Excluded among them: only the four `CLUBLOG_*`
       and `QRZCOM_*` upload fields.
2. **FT8 repeat hold after Ignore** → home: W-0011 (Deferred until a recognised operator problem
   is chosen; this is one), not W-0019 (closed).
   - **Observed:** a station Ignored on a worked-before hold stays excluded for the rest of the
     run.
   - **Intended (operator ruling 2026-11-06, already recorded):** after an Ignore, a station with
     no QSO in the relevant Session-panel session is answered directly, with no hold. The hold
     shows no date.
     - This is recorded as a **scoped exception** to the 2026-09-13 ruling "never auto-skip and
       never auto-answer it" (`internal/ft8/repeathold.go:1-20`).
     - It does **not** extend to the first worked-before hold, which stays as it is; that broader
       change is not authorised.
   - **Scope, not small:** the daemon, where the sequencer runs, has no notion of the Session
     panel's session. It lives per tab in `sessionStorage`
     (`frontend/app/src/lib/operate/session.svelte.ts`, ADR 0094), and several tabs mean several
     sessions. The hold's check reads the run's whole logbook (`repeathold.go:70-87`).
   - **Unresolved: session ownership.** Reviewer recommendation for the design proposal: the
     session belonging to the tab that starts the run, with an explicit definition of what
     happens on reload, session clearing, tab closure, or another tab taking control. Neither the
     FT8 run nor the calendar day is substituted silently.
   - **Impact:** callers excluded or delayed in a pile-up, as in today's 12m trace. Completed
     contacts lost are not established by that trace.
   - **Operator decision (2026-11-06, "agreed", following the reviewer's recommendation):** the
     initiating tab's session is the basis for the design. Ownership stays **provisional** until
     the design resolves reload, session clearing, tab closure and control from another tab,
     particularly how each affects eligibility to answer an Ignored caller.
   - **Acceptance:** to be written with that design. **Not authorised for implementation.**
   - **Draft session design (agent, 2026-11-06; revised after review; PROPOSAL, NOT APPROVED, not
     authorised):**
     - **Facts it rests on:**
       - The Session list is per tab in `sessionStorage`: it survives a reload and ends when the
         tab closes (`frontend/app/src/lib/operate/session.svelte.ts:1-12`).
       - There is no operator action to clear a session; the only reset is a test seam (`:145`).
       - FT8 teardown starts **only when the last** `/v1/ft8/events` subscriber leaves
         (`onSubscriberRemoved`, `internal/ft8/service.go:463-474`). The capture then lingers 5 s
         (`:21`), and TX is disarmed `unattended` (`internal/ft8/servicetx.go:319`).
       - A run's `declinedRepeats` is cleared when the run ends (`internal/ft8/repeathold.go:140`).
       - Each run has a `RunID`, a UUIDv7 (`internal/ft8/sequencer.go:288-294`).
       - Holds have no identity of their own today.
       - Runs have no tab owner: `POST /v1/ft8/claim` selects the profile only, and any FT8 tab
         may send Answer anyway or Ignore.
     - **Policy change, stated plainly:** eligibility is decided from **the session of the tab
       that presses Ignore** (the deciding tab), not the initiating tab. This avoids a new
       run-owner concept, but two FT8 tabs with different sessions may reach **different
       answers** for the same caller. The operator rules on this.
     - **Scope of "no QSO in the session" (operator choice):**
       - **Recommended:** the existing same-call, same-band, same-mode/profile scope, consistent
         with the worked-before hold.
       - **Alternative:** "any QSO with this call", which is broader and needs an explicit
         operator choice.
     - **Mechanism, attributed and staleness-safe:**
       1. **Hold identity.** Each hold gets an id (a per-run counter), published with the hold.
          The Ignore intent names `run_id`, `hold_id` and the held station's call, band and
          mode, and carries the deciding tab's verdict "no qualifying QSO in my session".
       2. **Stale intents.** The daemon applies an Ignore only if `run_id` is the live run and
          `hold_id` is the hold still open for that station. Otherwise it refuses with a distinct
          stale-intent code and changes nothing. A delayed Ignore can never grant eligibility to a
          different held caller or to a replacement run. The tab shows the refusal and the current
          hold.
       3. **What is granted.** An eligible Ignore records a **single-use bypass** for that call,
          band and mode **in that run**. It is not a stored "eligible" flag that is trusted later.
       4. **Invalidation.** The bypass is void as soon as any QSO with that call, band and mode is
          stored after the Ignore, by any tab or path. The daemon sees every stored QSO, so it
          rechecks the worked-since-Ignore condition when the bypass would be used, and a
          completed contact always voids it. It is also void when the run ends.
       5. **Consumption.** The bypass is consumed when the station is next picked and answered
          directly. After that, the station is under the normal rules again.
       6. **An unsuccessful direct answer.** If that answer reaches no completed contact (no
          answer after the repeat cap, abandoned, stalled), the bypass is already spent. The
          ordinary stall rules apply (CQ-round exclusion, cooloff), and a later call meets the
          normal worked-before hold. Nothing is re-granted automatically.
       7. **A not-eligible Ignore:** declined for the run, as today.
       8. **Unchanged:** the first worked-before hold.
     - **Lifecycle (corrected):**
       - **Reload:** the session survives. A pending bypass belongs to the run, not to the tab,
         and is unaffected. On reconnect the tab sees the hold state and any bypass state.
       - **Tab closure:** the run continues while **any** FT8 tab stays subscribed. Bypasses and
         declines already granted survive with the run, including those granted by the closed
         tab. Only when the last FT8 subscriber leaves does teardown start (5 s linger, TX
         disarmed). The run ends, and every bypass and decline with it.
       - **Session clearing:** no such action exists. If one is added, bypasses already granted
         stay void-on-QSO as above, and later Ignores use the cleared session.
       - **Another tab acting:** any FT8 tab may Ignore the current hold. Its decision applies
         only through the attributed intent (item 2), so a stale or delayed intent from another
         tab is refused.
     - **Feedback (recommended):** Ignore says which it did: "skipped for now — eligible to answer
       a later call", or "ignored for this run". The two lead to different later transmissions.
     - **Acceptance, draft:**
       - An eligible Ignore, then the station calls: answered directly, once.
       - A QSO with that station logged before its next call voids the bypass: the normal hold
         returns.
       - An unsuccessful direct answer: no new bypass; normal rules apply.
       - A not-eligible Ignore: declined for the run.
       - A stale Ignore (wrong run, or a superseded hold): refused, nothing changed.
       - Two tabs with different sessions: each decision applies as attributed.
       - Each lifecycle event behaves as above.
       - The first hold is unchanged.
       - Each decision and its basis are logged.
     - **Open for the operator:** the deciding-tab policy, the scope, and the feedback wording.
3. **O-a: "The request timed out…" shown for every unknown outcome** → home: W-0012 (Open;
   diagnostics).
   - **Observed:** the shared lead sentence (`frontend/app/src/lib/api/_helpers.ts:69-70`; 32
     call sites in 14 files) says "timed out" after an immediate network error or an uncoded 502
     (entry 30).
   - **Intended:** neutral wording. Reviewer recommendation: "Station Manager could not confirm
     the result, so the outcome is unknown."
   - **Impact:** misdiagnosis at exactly the moments the operator must judge an uncertain outcome.
     It ranks above polish, per the false-alarm ruling.
   - **Acceptance:** every unknown-outcome path uses the neutral sentence, and each operation keeps
     its existing recovery guidance. Distinguishing every transport failure is not needed for this
     correction.
4. **Backup / restore / rebuild path (design question)** → home: W-0014's parked "DB
   backup/restore/integrity UI". Proposed: promote it to its own work item once its outcome is
   set.
   - **Observed:** SM Cloud rebuilds QSO data only; full recovery relies on hand-made tarballs.
   - **Impact:** high consequence, low frequency; no incident today.
   - **Decisions:** what must be recoverable (config, credentials, bindings, queue, evidence),
     from where (local, cloud), the operator flow, and how often.
   - **Acceptance:** defined after those decisions.
   - **Dossier:** [W-0033](work/W-0033-station-backup-and-restore.md), opened 2026-12-17 with
     draft criteria and the decisions above as questions for the operator.
5. **Map versus Session panel (design question)** → home: W-0012 (map).
   - **Observed:** the Map shows the last N hours of the logbook; the Session panel shows this
     tab's sitting (ADR 0094). These are separate concepts, by design (ADR 0049).
   - **Operator leaning:** change the design.
   - **Decisions:** the intended outcome (the Map follows the tab's session; or a time window,
     clearly labelled; or both), and whether ADR 0049's rejection of a session entity is
     revisited (a new ADR).
6. **O-b: internal path in the write-failed toast** → home: W-0012.
   - **Observed:** `default_change_write_failed` carries the raw write error, including the
     temporary-file path, to the browser.
   - **Intended:** the operator sees "config.json could not be written"; the path and the error
     chain stay in `smd.log`, as the archive routes already promise.
   - **Impact:** low; it is not a secret.
   - **Acceptance:** no file path in the default-change error bodies; the path still logged.
- [2026-11-12] FT4/FT8 "Tx 1 disabled" contest callers (RSGB FT4 series). Operator: "I want to support this for the RSGB FT4 contesting." The 2026 RSGB FT4 rules say to use standard FT4 (not the contest formats) and allow disabling Tx 1, since grids are not needed. Code reading (agent, 2026-11-12):
   - **Calling CQ (the gap):** a caller with Tx 1 disabled answers our CQ with a bare report (`US THEM -12`). We list and pick only grid answers (`internal/ft8/caller_sequencer.go:588` `collectAnswerersLocked`; `:665` the auto pick, both `pm.kind != msgGrid`), so such callers are silently ignored.
   - **Answering a CQ:** we always open with Tx 1 (`THEM US GRID`; `internal/ft8/sequence.go` `NewExchange`, `txCalling`). There is no option to open with a report. This is allowed by the rules ("may disable"), but costs a cycle.
   - **Wanted:** (1) accept a report-first answer to our CQ, listing it and replying `R-report`; (2) optionally, a "skip Tx 1" setting when answering. A sequencer change under `internal/ft8/AGENTS.md` (rungs, final-rung policy, logging with RST_RCVD from their first report and no grid).
   - **Acceptance:** in a run, a report-first caller is listed and worked to a logged QSO, with no grid and both reports; with the setting on, answering a CQ opens with our report.
- [2026-11-12] FT8/FT4 logging must never wait on enrichment. Operator ruling: "FT8/4 should go through the ladder and not be dependant on enrichment. If enrichment occurs with the boundaries of the ladder - great, otherwise log and move on. The QSO can always be edited later and enriched."
   - **Today (source reading, not tested):** the completion job looks the call up *after* the last rung and then writes under the same 30 s context (`launchFt8QsoLog`, `cmd/smd/main.go:356`; `Enrich` then `Submit`, `cmd/smd/lifecycle_adapters.go:756`, `:778`). A cache hit is instant (Band Activity pre-looks-up CQ callers), but a cold miss waits on the sequential provider chain (`internal/lookup/orchestrator.go` `runChain`; 10 s per request by default). If the lookup uses the whole 30 s, the write starts on an expired context and the contact is expected **not** to be stored. That breaks the "enrichment never blocks logging" invariant. Reported to Codex as claude-178.
   - **Wanted:** start the lookup when the partner's call is known at the start of the ladder. At completion, use whatever has arrived and write at once, under its own context; never wait for a lookup at completion. Missing details are added later by editing or re-enriching the QSO.
   - **Acceptance:** with a lookup that hangs, a completed FT8/FT4 exchange is stored immediately without lookup details. With a lookup that finishes during the ladder, the stored QSO carries its details. A test whose enricher blocks until its context expires still finds the contact stored, and fails against today's shared context.
   - **Knock-on:** ADR 0100's archive-switch drain then waits only for the write, not a lookup.
- [2026-11-13] FT8 answer mode indicates that it can be selected - the pointer changes - (when in a ladder), but nothing can actually be selected
- [2026-11-13] Station Events are going to be retired for something more useful. If you look at the current list of events, they are not useful in any way
   - **What the station's list held when this was logged (read-only look, 2026-11-13):** seven events between 2026-10-21 and 2026-11-07 and none since. Five are `tx.disarmed` (four with the cause `dial_moved`, which a band change produces; one `cat_lost`), one `forward.failed` with no outcome, one `archive.activated`. Of the eleven kinds in the catalogue, three have ever appeared. Nothing records a daemon start or stop, a failed deploy or a lookup outage.
   - **Standing:** `docs/backlog.md` still lists W-0020 (Station Events) as selected work. W-0027 C2 adds no Station Event (its dossier, C2a section).
- [2026-11-17] FT8: no Fox/Hound or SuperFox handling — (agent, while answering the operator's question on calling a DXpedition). None was found in `internal/ft8` or the app's message parser (searched for hound, fox, superfox and "RR73;"). How SM behaves against a DXpedition running one of those modes is not verified. Separate from calling the addressee of a heard line, which is built (`docs/ft8.md`, 2026-11-17).
- [2026-11-18] FT8: a Fox's (DXpedition-mode) lines, to fix later — (operator, three screenshots of Band Activity while VK9XY was on the band: "These lines are new", "I've never seen lines like that before ... What causes this", "d-clicked one and tags both", and then "log it all to the inbox for fixing later". The findings are the agent's, from the source and, read-only, from the station's logs; nothing is built.)
   - **What the lines are:** one transmission that ends one contact and gives the next caller a report, e.g. `M8JFY RR73; YO4ATW <VK9XY> +02`. The Fox sends several lines in one slot: measured in `ft8-all.txt`, three VK9XY signals at 12:12:00 UTC, 60 Hz apart (367, 427, 487 Hz). The decoder writes the two-part form at `go-ft8` v0.9.0 `ft8/unpack.go:130`. The log holds 434 two-part lines from other stations since 2026-09-05 (25 with the sender unresolved, `<...>`); VK9XY's first here was at 12:10 UTC on 2026-11-18.
   - **To fix, in the app** (`frontend/app/src/lib/operate/Ft8BandActivity.svelte`, `frontend/app/src/lib/utils/ft8Message.ts`):
      1. The two-part line is cut off with an ellipsis, which hides the report at its end (the message cell is `text-nowrap text-ellipsis`).
      2. No bearing on any of the Fox's lines. `classify` takes a grid only from a CQ or from a call to us, so every other line has none; the Fox's lines carry no grid at all.
      3. The two-part line is inert: neither `parseSender` nor `parseAddressee` accepts `RR73;` as a second token, so nothing on it can be double-clicked and the Fox cannot be called from it.
      4. The green "Working now" mark is drawn on every line whose sender is the station being worked (`row.dx?.call === ft8State.qso.theirCall`). After a double-click on one of the Fox's single-form lines, both of its single-form lines in the slot carried the mark, and its two-part line carried none, because that line's sender is not parsed.
   - **To fix, in the daemon** (`internal/ft8/sequence.go:169`, `parseMessage`): the second token must be a callsign, so a two-part line parses to nothing and the sequencer ignores it. An answer to us, or the roger that ends our contact, that arrives only inside a two-part line does not advance the exchange and the contact is not logged. The exchange completes only when the Fox uses the single form at each step.
   - **Seen on the day:** the operator's call went out as the standard grid call at 2800 Hz from 12:16:15 UTC; no decode naming the station had arrived by 12:18:04, when the agent last read the log. The outcome after that is not recorded here.
   - **Not established:** what a two-part line should show and do (one row or two, which callsign is the target); where a bearing for a line with no grid would come from; and SuperFox, which was not seen.
   - **The Hound's R-report frequency, sourced by Codex (codex-163; the agent has not re-read the document):** the [WSJT-X FT8 DXpedition Mode User Guide](https://wsjt.sourceforge.io/FT8_DXpedition_Mode.pdf), pages 1 to 2 and item 12 on page 5, has the Hound send its first R-report on the frequency where the Fox called it, with retries shifted by 300 Hz. SM does not move: it stays where the operator called. That is the classic mode's convention, not a design for SM; any work here keeps SM's own rules for who starts a transmission.
   - **Related:** the 2026-11-17 capture directly above, "no Fox/Hound or SuperFox handling", which said SM's behaviour against such a station was not verified. This note is what was then observed.
- [2026-11-17] Dashboard idea — (operator, with a screenshot of a DXpedition-style live dashboard from another system: "This looks like quite an interesting dashboard that we might be able to use"). What the screenshot shows, described only, nothing built or designed:
   - **A row of totals:** total QSOs, unique callsigns, DXCC entities worked, QSOs per hour over the last rolling 60 minutes, and the average rate with the elapsed operating time.
   - **A rate panel ("QSO momentum"):** a half-circle gauge of the current QSO rate, selectors for operator and for the gauge's style, a "live, updated now" marker, and four small tiles for the last 5, 15 and 60 minutes (each with its change in percent) and the best 60 minutes with its date and time.
   - **An "on air" panel:** one card per operator on the air, each with a photo, callsign, whether local or remote, frequency, band and mode, and that operator's total and session QSO counts.
   - **Not established:** which of this SM could show from what it already records, and where it would live (the app, a window of its own, or elsewhere). A multi-operator station is what the screenshot shows; SM today is one operator's station.
- [2026-11-24] when selecting FT4 from the side rail, the page goes to FT4, but the menu stays open - it should close
- [2026-11-24] The callsign lookup reads a VK9X station as Australia (Claude, found while adding two contacts by hand at the operator's request; not a capture of the operator's). `GET /v1/enrich/callsign` for VK9XY answered Australia, DXCC 150, CQ zone 30, ITU zone 59, from the country table's `VK` prefix and from the station record. The station is on Christmas Island (its own CQ gives OH29), which the ARRL DXCC list has as entity 035, CQ 29, ITU 54. The row entered by hand carries the Christmas Island values. The daemon's own FT logging stores what the lookup answers, so the next VK9X contact it logs would be filed as Australia. Not investigated further: whether the same holds for other prefixes that are a separate entity inside a larger one (VK9C, VK9L, VK9N, VK0) is not known.
   - **Traced the same day at the operator's request (read-only: the code, the station's `reference.db` and the log).** The cause is the order of the country lookup, not the provider. `readCountry` (`internal/lookup/orchestrator.go`) asks the local country table first, and `FetchCountryByCallsignWithContext` (`internal/database/sqlite/api_context.go`) answers with the longest prefix among the rows ALREADY cached. Rows are added only when HamNut is asked, and HamNut is asked only when no cached prefix matches or the match is older than `country_ttl_days` (365). The station's table holds one row beginning `VK`: `VK`, Australia, cached 2026-07-17. So every VK call matches it, VK9X, VK9C, VK9L, VK9N and VK0 included, and HamNut is never asked about them. `MergeStationFromCountry` then writes that country over the station record's own fields, and the DXCC number comes from the row's `dxcc_prefix`. It is the fault the code already records for one-letter blocks (`IsCacheableCountryPrefix`: a cached `U` row once filed every Ukrainian call as European Russia), one level down: a cached parent block claims the separate entities inside it until their own prefix happens to be cached. Which entity is right therefore depends on the order in which calls were first looked up.
   - **How far it reaches at this station:** the table holds only the parent row for `VK`, `ZL`, `CE`, `PY` (with `PY7`), `HK`, `VU`, `ZS`, `CT`, `SV`, `OH`, `HC`, `XE`, `TI`, `YV`, `9M`, `HB` and `EA` (with `EA8`), among others. A check of the log against a short, incomplete list of such prefixes found 16 contacts filed under the parent country: VK9 (1), VK0 (1), CT3 (3), SV5 (2), SV9 (4), HB0 (2), EA6 (1), EA9 (2). Other contacts with the same prefixes are filed correctly, which is the order-dependence showing. **Not established:** that HamNut answers the specific entity for each of these when asked (the table's `EA8`, `UA2`, `IS0`, `IT9` and `KH0` rows show it does for those); what the upload services made of the entity sent to them; and the full list of affected prefixes. Nothing was changed: no row corrected, no lookup refreshed, HamNut not asked.
   - **The operator, the same day, on the VK9 contact among those 16:** "vk9 is Norfolk island; while vk9x is Christmas island". Claude took that to be about the `VK9/` portable contact of 2025-09-21 among the 16; it may have been about the prefixes in general. HamNut, asked the same day, holds an entry for that exact call and answers Christmas Island. That contact is left as it was until the operator says which it is.
   - **Later the same day, on the operator's direction ("Let's check with hamnut and correct. let's also correct the lookup code"):** HamNut gave the specific entity for every call tried, so the provider is not at fault; 15 of the 16 contacts were corrected; and the defect, its evidence, the draft criteria and the ways to fix it moved to work item W-0031 (`docs/work/W-0031-country-lookup-parent-prefix.md`).
- [2026-11-24] the edit QSO from Logbook does not allow the notes field to be edited: [Image #6]
- [2026-11-24] `smctl start` needs to give a better error message when the daemon will not start (operator: "this need to give better error msg, or codes which can be looked up in the manual for a fix..."). What happened, 15:25 to 15:28 local, after a hand edit of `config.json` left a trailing comma: (1) `smctl start` said "SM failed to start (crashed within 8s — locked DB, port in use, or bad config). See: journalctl --user -u smd -n 50 --no-pager", although the daemon's own message in the journal named the file, the line, the column and the cause ("JSON does not allow a trailing comma before } or ]"); (2) after the file was corrected, `smctl start` said only "Job for smd.service failed because the control process exited with error code", which was systemd refusing to start it again ("Start request repeated too quickly") until `systemctl --user reset-failed smd` was run.
- [2026-11-24] another thing I have noticed with FT8/4 in fox&hound - when calling a station (d-click on callsign), if the attempts expire, there is no way to 'continue' (with another 6 attemps) other than d-click on the callsign again  -but this assumes the callsign is seen again?
- [2026-12-04] The daemon's request log names every page `GET /`, whichever page was asked for: `spaHandler` (`internal/api/spa.go`) rewrites `r.URL.Path` to `/` to serve `index.html`, and the access log (`internal/api/middleware.go`) reads the path after the handler, so the Map window's `/map` is logged as `GET /`. The comment there ("nothing downstream observes the rewrite") is not so for the log. It costs only the log's reading, not anything the app or the station does; the fix is to log the address as asked, before the rewrite. Found by Claude reading `smd.log` after part 7's install (W-0029); the operator: "Yes. Inbox it." Low priority (Claude's recommendation).
- [2026-12-12] The FT8/FT4 default answer mode can only be set in `config.json` (`ft8.tx.caller_answer_mode`: `auto_first`, `auto_strongest` or `operator_pick`; `operator_pick` when absent), followed by a daemon restart. The operator asked whether the default could be set. The app reads the default at start to seed the TX bar's Answer selector, and a choice made there lasts until the app reloads. Settings → FT8 has the repeat cap but no control for this default. The daemon already accepts it on `PUT /v1/config` (`ft8_caller_answer_mode`, all three values), but the app never sends it.
- [2026-12-12] PSK Reporter can be sent the same station twice within five minutes. Its developer page (https://pskreporter.info/pskdev, read 2026-12-12) says "each callsign should be reported no more than once per five minute period", and ideally once an hour while the report is unchanged. `internal/pskreporter/service.go` keeps one spot per callsign only within a flush window: the buffer is sent every five minutes plus jitter, or early once it holds 80 callsigns (`maxBufferedRows`), and each send starts it empty. After an early send, a station already reported can be reported again inside the same five minutes. That needs more than 80 different stations decoded within five minutes, as on a busy 20 m or 40 m opening (inference; not seen in the log). The fix is to remember when each callsign was last sent; how long to wait before sending one again (five minutes, or an hour) and whether a change of band counts as a change are the operator's to decide. The page's other client rules, checked against the code, hold: host and port, one source port, templates in the first three datagrams and then hourly, the receiver record in every datagram, informationSource 1, the slot's start as the time, FT4 named FT4, and no more than one datagram every five minutes unless full, timed from start with jitter. Found by Claude reading the page the operator gave; the operator: "yes, log it in the inbox".
- [2026-12-12] Feature idea, to be discussed: WSPR. The operator: WSPR is the second most used mode, after FT8 (the ranking's source not checked here). WSPR is a beacon mode, not a contact mode: a callsign, a 4-character locator and the power, in 2-minute slots, with decodes reported to WSPRnet (Claude, from general knowledge; not checked against a source). Station Manager has none of it beyond the mode name (`internal/qsoservice/mode.go`, `frontend/app/src/lib/utils/mode.ts`); go-ft8 v0.10.0 has no WSPR code; `docs/v2-design/milestones.md` set it aside ("Different protocol, different tooling. Separate decision if ever needed."). It would need a WSPR decoder and encoder, the 2-minute timing, and an upload to WSPRnet, a different service from PSK Reporter with its own rules. Transmitting is the question to decide: a WSPR beacon keys the rig in random slots for hours with no one pressing anything, and the project's rule is that the daemon never begins a transmission on its own. Receive-only (decode and report, never key the rig) avoids that question and would be the smaller first step (Claude's suggestion). Nothing is decided.
- [2026-12-12] PSK Reporter's software list (https://pskreporter.info/stats#software_in_use) names us "StationManager"; the operator wants it to read "Station Manager". The daemon sends the receiver's software as `"StationManager " + buildinfo.Version` (`cmd/smd/lifecycle_adapters.go:613`), so the change is that string, plus the examples in `internal/pskreporter/ipfix.go` and its tests and the probe's default (`cmd/ft8-psk-probe/main.go`, `StationManager-probe`). A space inside the name looks safe: the same page groups "APRS Station 2.0.0-rc47" and "-rc48" under one "APRS Station" entry, and lists other names with spaces ("Fathom Radio Lab 0.99.132", "Hesperos DX 1.8.116"); how the page splits name from version is not documented there (read 2026-12-12; inference from those rows). The list covers the last seven days, so the old name will show beside the new one for a week after the change.
- [2026-12-12] The FT8 Occupancy panel misleads during a Call-CQ run. The operator, with a screenshot at 13:32 local three hours into a run: "This seems misleading or irrelevant"; the header read "Occupancy even · TX · last reading 3 h ago" over "TX Offset — click anywhere". SM cannot listen in a slot it transmits in, so the transmit parity's newest reading is the one taken before the run; the 2026-09-16 ruling (`docs/ft8.md`, Occupancy; `Ft8Occupancy.svelte`) keeps it on show with its age because the offset is fixed for the run. No request moves a running session's offset (`offset_hz` goes only on `cq/start`, `qso/start` and `qso/work`; this run stayed at 2850 Hz in the log), so a click during the run changes only the saved pick for the next session, and "click anywhere" offers what it cannot do (against the 2026-09-15 ruling on unactionable instructions). Ruled by the operator 2026-12-12, of three options Claude offered: during a run, replace the stale reading with the plain statement "Transmitting in even slots at 2850 Hz" (the run's own parity and offset), and drop the picker hint, as that option stated. This supersedes the 2026-09-16 age label for a run. Not decided: whether it applies to a single answered contact as well (its transmit parity is also locked, but its reading is seconds old, not hours); whether the strip or spectrum stays visible beneath the statement. The two other options set aside: an age limit on the reading; showing the listening (odd) slots during a run.
- [2026-12-14] One FT8 transmission went out with no drive monitoring (station session 2026-12-12, 13:37:00 CAT; W-0029, *Part 9 at the station: the first operating session*). `smd.log`: "bridge: drive detection went dark — a transmitter failure would not be reported", `armed` to `no_meter`, meter on PO. It was the 73 to KG6DX, the fourth transmission of a contact whose first three armed. `armDriveWatch` (`internal/bridge/drivealarm.go`) arms only after a meter push since the previous transmission ended (`meterSeenSinceTx`, cleared at disarm), and none came in the 16 s between them. 456 of the session's 457 transmissions armed; no earlier `no_meter` is recorded in `docs/`. Why no push came is not established; that the rig pushes the meter only when its value changes is Claude's inference, not checked. The contact completed and was logged. Whether this needs anything (for example, letting another sign that the meter link is alive count before the key) is the operator's to decide. The operator: "log the monitoring gap and dropped connection in the inbox". Opened as W-0032 on 2026-12-14; the diagnosis is there.
- [2026-12-14] Sending the session email dropped the app's event stream in a session of 200 contacts (station session 2026-12-12, 13:38:17 CAT; 200 contacts). `smd.log`: "events: subscriber evicted — too slow to keep up", event `qso.updated`, queue 64 of 64, on `/v1/events/ws`, as `POST /v1/operating-session/email` finished. The send stamps each contact as emailed and announces each stamp as its own `qso.updated` (`announceStamp`, `internal/api/handler_session_email.go`; W-0029 part 6, operator ruling 2026-11-25), so 200 events arrived together and the subscriber's queue overflowed (`internal/events/hub.go`). The app reconnected 1 s later and read the session, its members and the logbook count again; nothing was seen to be lost. The queue holds 64 events, but whether it overflows depends on how full it is when the events are published, so no number of contacts can be named as the boundary from this one occurrence (codex-345 corrected Claude's first wording, "more than 64 contacts"). A fix could announce one event for the batch (Claude's suggestion); not decided.
- [2026-12-14] Station Events gives the operator nothing to act on. The operator, closing W-0020: "I still don't get the point of Station Events - I never look at it and it doesn't provide me with useful actionable data. Or have I misunderstood?" Its design is a record of what happened while the operator was not looking (manual, *Station Events*: "It is a record, not an inbox."), and nothing prompts a visit. On the station it holds 13 rows (read 2026-12-14): ten `tx.disarmed` with cause `dial_moved`, the dial guard disarming an idle armed TX when the frequency changed (that the operator's own band changes caused them is Claude's inference); one `cat_lost`; one `archive.activated`; one `forward.failed`. No TX or drive alarm has been raised since it was built (W-0020's close). The ways forward Claude listed, none decided: keep it as a record for looking into something after the fact, unchanged; stop recording an idle disarm the operator caused by moving the dial (W-0020's AC4 records it); show the kinds that need action where they are acted on (an upload that gave up, on its contact; an alarm raised while away, marked on the sidebar until seen); or retire the page and keep the store for diagnosis. Compared with `smd.log` (the operator asked; Claude, from the code, 2026-12-14): every kind but one is also logged where it is recorded: TX alarm raised and cleared, drive alarm raised and recovered, the automatic disarm (`ft8 tx: disarmed` with its cause, a line written for every disarm), an exchange the daemon ended (`ft8 seq: session abandoned` with the reason; the rung is only in the row), an upload that gave up (`forwarding: attempt`, with the error text the row leaves out), and an archive's activation and its failure. The exception is a failed ADIF export: the app records it directly and the daemon logs nothing when it does; whether the daemon logs its own export errors was not checked. The row adds an alarm's duration, which the log gives as two timestamps.
- [2026-12-14] A deleted logbook's name cannot be used again. Creating or renaming a logbook to the name of a deleted one is refused with "a logbook with that name already exists", though no such logbook is shown; nothing restores a deleted logbook. The operator approved making the name reusable (2026-11-20), deferred it behind W-0029 (2026-11-21), and moved it here when W-0024 closed (2026-12-14). The name is unique on the column (`name TEXT NOT NULL UNIQUE`, log migration 0001), so the fix is an up-only migration that rebuilds the `logbook` table with names unique among live rows only, and provisioning (`internal/database/sqlite/provisioned_logbook.go`) checks deleted rows itself. It needs its own acceptance criteria and review before it is built; the shape and Codex's draft points for those criteria (not ruled) are in W-0024, *Follow-up: a deleted logbook's name becomes reusable*.
- [2026-12-14] Hide Station Events until its future is decided. The operator: "let's add an item to remove the Events link from the app (not the code behind it - just make is inaccessable for now until we decide what to do)" (the page's value is the note above). Keep the code, the `operator_event` store and its recording, and `GET /v1/station-events`; take away the way in. Ways in today: the sidebar entry (`frontend/app/src/lib/ui/Sidebar.svelte:13`) and the `/events` route (`frontend/app/src/lib/router.svelte.ts:44`), which a browser can still open by address; the desktop app has no address bar. Not decided: whether the route goes too, or only the link. Follows from the change: the manual's *Station Events* chapter and the troubleshooting chapter's pointer to the page would describe a page the operator cannot reach, and the sidebar-order test covers the entry.
- [2026-12-17] A repeat hold that stood for about 30 s was not seen in the app (station session 2026-12-17, 17 m FT8, answer mode Strongest; W-0029, *Part 9 at the station: the second operating session*). `smd.log`: hold 9 on RC6AX opened at 08:26:00 CAT, that slot's pick started no contact, and the hold ended at 08:26:30 when the next pick started one. The operator, watching: "No, nothing showed in the app", with no scrollbar and the window enlarged. Read from the code, every frame in those 30 s carried the hold and the page shows any such frame's hold, so the block should have been on screen; whether the page received or showed it is not established. The next check needs a screenshot while a hold stands. Ignore remains untested at the station.
- [2026-12-17] Hosted CI went red once on a commit that changed only Markdown: run 50019615714 (`520bf2e4`, W-0033) failed the desktop shell C1d acceptance in `desktop/test/scenario-controls.mjs` at step 7, "timed out waiting for Continue to be offered again and pressed" (a 15 s wait, the step after the two daemon restarts for the default-logbook change); every earlier check in the scenario passed, and its "smd log (tail)" printed nothing. Nothing outside `docs/` had changed since `8f1c93d5`; the five runs before it on that code (from `8f1c93d5`; first written as six, corrected by codex-358) and the next run on it (50026209982, `a4c3b51a`) were green. Inferred, not established: a timing flake on the hosted runner. Logged at the operator's word ("yes, log the flake").
- [2026-12-19] The hosted CI gate now takes 32–42 minutes, and its time limit is 45 (`.github/workflows/ci.yml:47`); the comment above that limit puts healthy full runs at 14–15 minutes. Run 50480052002 (`702b80f9`, Markdown only) took 41.8 minutes, about 3 minutes inside the limit, so a slow runner could turn a good commit red on the time limit alone. Everything runs in one job, "Releasability gate", one step after another. Its slowest steps on that run: `go test` with the race detector 1,060 s, the desktop shell Electron scenarios 279 s, the desktop app RPM 199 s, the maintainability observatory 162 s, the SPA tests 154 s, `go test` without race 153 s, SPA lint 150 s. Every push to main runs the whole gate, Markdown-only pushes included, and `cancel-in-progress` means a second push cancels the run in progress, so documentation days wait 30–40 minutes per push. Options raised by Claude (2026-12-19), not decided: split the gate into parallel jobs, with the race tests on their own (recommended; about 20 minutes overall, which also clears the limit); run only the context-budget and documentation-catalogue checks on Markdown-only pushes (this changes the workflow header's rule that the gate runs on every push to main); or raise the limit (the operator's threshold; it adds headroom and fixes nothing). The operator: log it "for after the feature work".
- [2026-12-20] The Occupancy panel's TX slot does not follow the CQ slot until the run starts. The operator asked: "if a CQ slot is chosen of Odd, should the occupancy slot display Odd and vice versa?" Today the two are separate settings: the CQ slot select (Next/Even/Odd, `ft8State.txParity`, `frontend/app/src/lib/operate/Ft8Operate.svelte:540`) and the panel's Even/Odd toggle (`occupancyParity`, `frontend/app/src/lib/operate/ft8.svelte.ts:308`). The panel's tooltip asks the operator to set the toggle by hand "to match the slot you'll Call CQ in". Once a run starts they agree: the daemon sets the answerers' parity to the opposite of the CQ slot (`internal/ft8/caller_sequencer.go:103-110`), the run's status is active with that parity from the first CQ (`internal/ft8/sequencer.go:2418-2421`), and the panel locks to the CQ parity as "· TX" (`ft8.svelte.ts:379-390`). Before the start they can disagree, and that matters: with no offset clicked, Call CQ transmits at the panel's top clear offset for the parity on show (`effectiveOffset` → `suggested[0]`, `ft8.svelte.ts:372,409-411`; `Ft8Operate.svelte:142,230`), and the offset stays fixed for the run. CQ slot Odd with the panel on Even picks an offset that was clear in the even slots, which may be busy in the odd slots. With CQ slot Next the parity is fixed only when the run starts (`caller_sequencer.go:103`). Decided by the operator (2026-12-20), of Claude's recommendation (the panel follows an Even or Odd CQ slot) and a single control: a single control, "as the user can change the CQ slot to Odd and be looking at and picking a TX slot in Even from the occupancy". It offers Even and Odd only; Next is dropped (operator: "drop Next"), so the first CQ can wait one extra slot, at most 15 s, which the daemon already notes as the cost of choosing a parity (`caller_sequencer.go:97-102`). While a QSO is active the control locks to the slot opposite the worked station, as the panel does now. A clicked offset stays when the slot changes and is shown against the new slot's occupancy. To settle when it is built: Band Activity's slot headers name the parity the heard stations transmit in ("14:52:30 · even", `frontend/app/src/lib/operate/Ft8BandActivity.svelte:170-187,652`), the opposite of the slot used to answer them, while the control names the slot the operator transmits in; label the control plainly as the TX slot so an "even" header is not read as matching "Even".
