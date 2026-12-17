# W-0033 — Station backup and restore

**Status:** Opened 2026-12-17 on the operator's direction ("yes, draft the backup and restore
criteria"), third in the backlog's functional order. It promotes inbox triage item 4 (the backup /
restore / rebuild path; W-0014's parked "DB backup/restore/integrity UI"). The outcome and criteria
below are Claude's draft, revised after codex-352 to codex-355 (criteria 2, 3, 6, 8, 9 and a new 10;
questions 1, 5 and 6; the inventory); the criteria are **not ruled**. The operator ruled on all
eight questions on 2026-12-17; two smaller points remain open (Operator rulings, below). The same
day the operator adopted a quiet-station precondition, the app closed and nothing keyed (criterion
3); the rest of that discussion is open. Rebuilding a station that has no backup, and an on-demand
integrity check, were ruled out of this item (Q8). No code.
**Outcome (draft):** the operator can take a backup of the whole station whenever the station is
quiet (the app closed and nothing keyed; ruled 2026-12-17), and can restore it, on this computer or
on a new install, so that Station Manager starts with every logbook, contact, setting, credential,
destination binding, archive and pending upload it held when the backup was taken. A restore says
plainly what it cannot bring back.

**Nearest confusable outcomes:**
1. **The SM Cloud copy.** `smd restore` and `smd provision` bring back QSO data only, and only
   for logbooks whose contacts were sent to SM Cloud. They are not a station backup (inbox,
   2026-11-06; `install.md`).
2. **A copy that looks complete and is not.** A live `cp` of a WAL database, or a copy that
   leaves out `config.json` or an archive outside `db/station-manager.db` (`install.md`, the
   full-station-backup paragraph).
3. **A restore that works but sends again.** A queue restored as it stood at the backup can repeat
   work it had queued that went out after the backup, and it lacks every upload first queued after
   it (codex-353 corrected the first wording, "offers again every upload that went out after it").

`W-0033` is an immutable identity. Its status may change, while priority and ranked position live
only in [`docs/backlog.md`](../backlog.md).

## Why (what exists today)

- The operator's words, 2026-11-06: "We need a way of rebuilding/backup/restore".
- The documented backup is manual: `config.json`, every QSO archive, `reference.db` and
  `evidence.db`, with the daemon stopped or each database taken with SQLite's online backup,
  never a live `cp` (`install.md`, before *There is no rollback to an older build*).
- An upgrade is one-way: a newer build migrates the databases and rewrites `config.json`, and an
  older build refuses both (same file). A backup taken before an upgrade is the only way back.
- In practice the operator keeps stopped-daemon tarballs: `~/sm-backup` holds seven, 18 to 37 MB
  compressed, from 2026-09-05 to 2026-11-05 (names and sizes read 2026-12-17). Backups kept
  elsewhere were not looked for.
- The only backup the code takes itself is the one-time `VACUUM INTO` copy before the old
  single-file database is split (`internal/database/sqlite/bootstrap.go`).

## What the station holds (read 2026-12-17; names, sizes and modes only)

The data directory is `~/.local/share/station-manager` (224 MB in all).

| What | Holds | If lost | Elsewhere |
|---|---|---|---|
| `config.json` (7.6 KB, 0600) | settings, rigs, lookups, every forwarder credential including the SM Cloud token, the archive catalogue (`qso_archives`), the active archive and, while an activation is in flight, the pending one (`active_qso_archive_id`, `pending_qso_archive_id`), `default_logbook_id` | the station's whole setup | nowhere |
| `modes.json`, `dxcc-entities.json` (optional; neither on the station) | the operator's overrides of the built-in mode and DXCC lists, loaded at each start (`internal/enums/modes`, `internal/enums/dxcc`; `cmd/smd/lifecycle_adapters.go:263-270`) | the overrides | nowhere |
| QSO archives: `db/station-manager.db` (24 MB, the pre-archive file adopted in place: `legacy` in `config.md`'s terms, inferred; the catalogue was not read), `db/qso-archives/<id>.db` (`managed`; one on the station), and any `external` file at its own path | logbooks, contacts, `qso_history`, the upload queue (`qso_upload`), destination bindings, `operator_event`, operating sessions, contest serials, `archive_metadata` | real data loss (the invariants' "authoritative" category) | SM Cloud: the contacts, with tombstones, of logbooks sent there only |
| `db/evidence.db` (73 MB; capped at 500 MiB, the default; an old external layout keeps it beside `datastore.path`, `internal/archive/paths.go`) | FT8 observations, coverage, loss intervals, antenna profiles, retention receipts | the station's own reception record | rows synced to SM Cloud when `evidence.sync` is on; no read endpoint |
| `db/reference.db` (5.7 MB) | lookup cache: `country`, `callsign_country`, `contacted_station` | lookups made again | refilled by lookups (the invariants' "cache" category) |
| `db/qso-archive-summaries.json` | what each archive holds, for Settings | a summary, rebuilt | derived (`internal/archive/summaries.go`) |
| `desktop-identity/`, `desktop-credential/` | the TLS identity and the operating credential, both secret | nothing: a start creates new ones when the directories are absent, and the app reads the identity at each launch (`internal/desktopid`, `desktop/src/discovery.mjs`; read, not exercised) | — |
| `pskreporter.id` (11 B) | PSK Reporter's sender identifier, meant to stay constant per sender | a new identifier | — |
| `exports/sent-adif/` (68 files) | a copy of each session's ADIF as emailed or exported (`internal/api/handler_session_email.go`, `handler_session_export.go`) | copies only | the contacts themselves |
| `log/` (`smd.log` 72 MB, `ft8-all.txt`) | diagnostics | history for diagnosis | — |
| `config.json.pre-evidence`, `config.v5.json`, `db/20260722/`, `db/20260723/`, `db/reference-premigrate-*.db` | copies left by earlier migrations | — | — |

Outside the data directory, the desktop app's profile (`~/.config/station-manager-desktop`) holds
its browser storage, among it the theme, navigation, comment history, the FT8 offset and CQ
modifier and the rig context (`frontend/app/src`, `localStorage` keys).

**Found while taking the inventory:** `config.json.pre-evidence` is mode 0644 in a data directory
that is 0755. It dates from 2026-08-10; whether it holds credentials was not checked (it was not
opened). Other unprivileged accounts cannot reach it by that path: the home directory is 0700, and a
path is readable only with search permission on every directory above it (path_resolution(7)); only
the home directory's mode was checked (codex-353 narrowed this). The computer has one regular
account. So the exposure is latent: it would matter only if the file were copied, for example into a
backup, or the home directory opened (codex-352 corrected the first wording, "so any local account
can read it"). `config.json` itself is 0600, and `db/` is 0700. What to do with it is the
operator's; nothing was changed.

## Acceptance criteria (drafted; not ruled; the mechanism is not chosen)

1. **Complete.** A backup holds everything the operator ruled in (Q1, ruled 2026-12-17). It holds
   every archive in the catalogue wherever it lives, and records when it was taken and by which
   build. A catalogued archive that cannot be read fails the backup, naming it; there is no silent
   partial backup.
2. **Consistent, as one station.** Taken while the daemon runs (its background work goes on with
   the app closed), each database in the backup is a consistent copy that passes SQLite's
   integrity check, never a live file copy. The backup is also consistent as a station:
   it holds a settled selection, with no archive activation or default-logbook change pending.
   A pending one would take effect at the restored station's first start: the daemon starts on a
   pending archive to activate it (`ResolveEffective`, `internal/archive/paths.go:49`) and applies
   a pending default change (`reconcileDefaultChange`, `cmd/smd/default_change.go:116`), so
   recording one is not enough (codex-353).
3. **Refuses unless the station is quiet.** A backup or a restore goes ahead only while the
   operating app is closed and the TX controller is idle (ruled 2026-12-17), and under the further
   preconditions the operator rules (the discussion below). Otherwise it refuses before changing
   anything, naming each blocker and what clears it. The daemon's remaining work is not blocked
   by a backup: with the backup's destination stalled, that work goes on. Any timing tolerance is
   the operator's. This replaces "Never in the way", which assumed a backup taken while operating
   and asked that it not delay logging or FT8 transmit timing.
4. **Checked and whole.** A backup checks itself before it is reported done. A failed or
   interrupted backup's own unfinished files are cleaned up, and it leaves nothing that looks like
   a finished backup. A completed backup is never removed by Station Manager (Q3, ruled
   2026-12-17). The operator is told where the backup is and how large it is.
5. **Private.** A backup holds credentials. It is written owner-only (file 0600, directory
   0700), says that it holds credentials, and is never sent anywhere by Station Manager.
6. **Restores to a working station.** Restored on this computer or on a new install, with the same
   build or a newer one, the station starts with the same logbooks and contact counts, settings,
   credentials, destination bindings, archives (the same one active) and pending uploads as at the
   backup. Checked by identity, not by count alone, after the first start: archive UUIDs, the active
   archive and the default logbook, logbook identities and the queue's contents. The queue is
   checked as captured, before startup's recovery, and each change that recovery makes is accounted
   for: an `in_progress` upload reset to pending, a credential-rejected one re-armed (only for an
   enabled binding whose account resolves), rows for a disabled or absent binding discarded, and
   rows for an enabled binding whose account cannot be resolved kept
   (`cmd/smd/lifecycle_adapters.go:845-921`, `cmd/smd/archive_bindings.go:140-180`; codex-354,
   codex-355). A newer build brings an older backup's files up to its own schema and config version,
   as at any upgrade. External archives and old layouts of the station-global stores are covered,
   including an external archive whose path no longer exists on the new install.
7. **Refuses what it cannot restore, before changing anything.** A backup from a newer build, or
   one that fails its check, is refused with the reason, and the station is left as it was.
8. **A restore can be undone, and is never left half done.** Before a restore replaces the
   station's files, the current ones are kept, so a restore of the wrong backup can be reversed.
   A restore interrupted between files leaves, before the daemon next starts, one complete
   station: the old one or the restored one, never a mixture.
9. **Says what it cannot bring back.** A backup cannot list what happened after it. The restore
   reports the backup's cutoff (when it was taken), and separates what it could check from what
   it could not: contacts logged since may be in SM Cloud for bound logbooks, and uploads sent
   since are unknown (Q5).
10. **Reports divergence from SM Cloud before uploads resume.** Where SM Cloud holds a newer
   version of a restored contact, or a deletion of it, it is reported before any upload is
   released (Q6). The comparison is against the backup's own versions (each restored contact's
   UUID, revision, `modified_at` and deletion state as restored), not the current rows: a local
   edit made after the restore raises the revision and stamps the time (the trigger in log
   migration 0006), so the current row can outrank the cloud's newer edit and hide it, and a
   local deletion is queued as a delete whatever the cloud's version when the cloud row exists
   and is live (`diffManifests`). The
   check is read-only, since the reconciler enqueues repairs. It is reported again across a
   restart and while new contacts are logged. A bound logbook that cannot be checked is reported
   as unchecked. How each divergence is resolved is the operator's (codex-353).

## Operator rulings (2026-12-17)

The operator, in chat: "accept your recommendations on 1, 2, 7 and 8. On 3 & 4, later we can add
auto-backup scheduling and use destination. 6 - go with recommendation". Then, on the points left
open: "~/sm-backup is a good default, SMD NEVER removes backups. smd restore should be a
deliberate use action - always". Then: "go with (b) on 5, 'never removes' means a completed
previously successful backup - it still needs to clean up its own rubbish or failed attempts. For
instance, a user could decided to remove all by the last backup file and then find that it is
corrupted and can't be used".

- **Q1, what is in a backup: as recommended.** `config.json`, every QSO archive, `evidence.db`,
  `reference.db`, the `modes.json` and `dxcc-entities.json` overrides when present, and
  `pskreporter.id`. Left out: the logs, exports, summaries, the desktop identity and credential,
  and the desktop profile.
- **Q2, how it is run: as recommended.** A command first; the app later.
- **Q3 and Q4, when and where: automatic scheduling and a destination the operator chooses come
  later.** The first version takes a backup on demand only (Claude's reading of the ruling; the
  operator's answers on the default place and on removal were given within it). The default
  place is `~/sm-backup`. Station Manager never removes a completed, successful backup: it stays
  until the operator removes it. A backup does clean up its own failed attempts and unfinished
  files (criterion 4). The operator's reason: an unfinished file left looking like a backup could
  be the one kept when the operator removes all but the latest, and then prove unusable.
- **Q6, restore and SM Cloud: as recommended.** Divergence from SM Cloud is reported before any
  upload is released (criterion 10), and how each divergence is resolved is the operator's. The
  station restore never runs `smd restore` (the SM Cloud restore): running it is always the
  operator's deliberate action, so the restore at most points to it. Still open, now that
  forwarding is held after a restore (Q5): may the operator release uploads while a bound logbook
  could not be checked (SM Cloud unreachable), and for which destinations?
- **Q7, encryption: as recommended.** Plain and owner-only (criterion 5); encryption only for a
  concrete need, such as copies kept off this computer.
- **Q8, scope: as recommended.** An on-demand integrity check and rebuilding a station that has no
  backup are both out of W-0033; rebuilding from SM Cloud stays as `install.md` documents it.
- **Q5, restore and the upload queue: (b), as recommended.** The queue is restored as it was, with
  forwarding held until the operator releases it. The hold is its own state, not a disabled
  binding, and meets the conditions under Q5 below: it survives restarts and another archive's
  activation, covers the SM Cloud reconciler, and is tested through two starts. Still open:
  whether the hold also holds evidence sync.

## Discussion: a quiet station as a precondition (2026-12-17; open)

The operator, in chat: "Backup/restore can be complicated, therefore, as much as is possible should
be mandated for a backup/restore to go ahead. For instance, SMC must be available, nothing queued
anywhere, FT8 should not be TX enabled (or any other mode such as RTTY, CW, etc). How do you see
this - discussion?"

Claude's response, a proposal and not ruled:

- **Agreed in principle; it removes more than it costs.** A refusal is cheap and a wrong restore is
  not. Several hard parts of the draft exist only because a backup was to be taken while
  operating: consistency under live logging (criterion 2), proof that FT8 timing is unaffected
  (criterion 3), and accounting for a captured queue through startup's recovery (criterion 6,
  Q5). A precondition removes each of them instead of building for it.
- **It changes the outcome.** "At any time, without stopping the daemon or interrupting operating"
  becomes "whenever the station is quiet". Backups are taken on demand (Q3), so a refusal while
  operating costs a few minutes.
- **Nothing queued, at backup.** A backup taken with an empty queue restores to an empty queue, so
  nothing it holds can be sent twice, and the Q5 hold has nothing captured to account for. What
  counts is the operator's: `pending` and `in_progress` rows clearly; `failed` rows wait for the
  operator's retry, except credential-rejected ones, which every start re-arms
  (`cmd/smd/lifecycle_adapters.go:896-906`), so those at least must count. A queue in an archive
  that is not open cannot drain without opening that archive.
- **Nothing queued, at restore.** Otherwise the current station's unsent work is lost to the
  restore, kept only in criterion 8's copy of the replaced files.
- **SM Cloud available.** At backup, with the queue empty, the backup can be checked against SM
  Cloud, making it a synchronised checkpoint: any divergence found at a restore happened after it.
  At restore, the backup's own contacts can be compared with SM Cloud before anything is changed,
  so divergence (criterion 10) is reported before the restore begins, and Q6's open point (release
  while a logbook is unchecked) no longer arises. The cost: no backup or restore while SM Cloud or
  the network is down. A logbook with no SM Cloud binding has nothing to check.
- **Not transmitting.** Station Manager keys only through its one TX controller, for FT8 and tune
  (`AGENTS.md`). It cannot know of CW or RTTY sent from a key or another program (whether the rig's
  transmit state is read over CAT was not checked). A wider signal: the operating app is closed. A
  session is always open while the app runs (ADR 0100), and FT8 transmission is gated on the app's
  open FT8 event subscription (`AGENTS.md`), so a closed app means no session, no FT8 run and no
  logging through the app. Claude's proposal: the precondition is "the app is closed and the TX
  controller idle", not a transmit state per mode.
- **Evidence.** While the rig is on and decoding, every slot adds unsynced evidence rows
  (`internal/evidence/sync.go`), so "nothing queued" for evidence means the rig is off or capture
  idle and the backlog sent. Whether evidence counts is the operator's.
- **Further preconditions Claude would add:** no archive activation or default-logbook change
  pending (criterion 2, now a refusal rather than a rule about what is recorded); room at the
  destination; and, for a restore, the daemon stopped.
- **The cost to name.** A precondition can refuse a backup when one is most wanted, before an
  upgrade. Each refusal names every blocker and what clears it. Claude proposes no override in the
  first version: the documented stopped-daemon copy (`install.md`) remains for an emergency.
- **The operator on the cost:** "On the cost, The user will always be advised to do a backup prior
  to ATTEMPTING an upgrade - this is fairly standard: do a backup, if you don't and the backup
  fails - you're on your own!" So clearing a refusal is the user's to do in good time, before an
  upgrade is attempted. The advice to back up comes first, at least in `install.md`'s upgrade
  steps once the command exists. Claude reads "the backup fails" as the upgrade failing, and the
  whole answer as agreeing with no override; both readings are open to the operator's correction.

Questions arising, the operator's: (1) adopt the quiet-station precondition, changing the outcome;
(2) what counts as queued: `failed` rows, an archive that is not open, evidence; (3) SM Cloud
required at backup, at restore, or both; (4) the app closed and the TX controller idle as the
operating signal; (5) whether the Q5 hold is still wanted once the restored queue is empty.

**Ruled 2026-12-17** (the operator: "adopt the quiet-station requirement, app closed and nothing
keyed"): (1) adopted, so the outcome and criteria 2 and 3 now say so; (4) the operating signal
is the app closed and the TX controller idle. Open: (2), (3) and (5).

## Questions for the operator (as asked; the rulings are above)

1. **What is in a backup?** Required: `config.json` and every QSO archive. To rule: `evidence.db`
   (73 MB now, up to 500 MiB), `reference.db` (a refillable cache), and whether exports, logs or the
   desktop profile are wanted; also the `modes.json` and `dxcc-entities.json` overrides when
   present, and `pskreporter.id`. Claude's recommendation: `config.json`, every archive,
   `evidence.db`, `reference.db`, any override present and `pskreporter.id` (11 bytes, and PSK
   Reporter asks a sender to keep it constant); leave out the logs, exports, summaries, the desktop
   identity and credential (a start makes new ones), and the desktop profile (preferences that come
   back with use).
2. **How is it run?** A command first, the app later (functional first, UI after), or the app
   from the start? `smd restore` already names the SM Cloud restore, so the names need care.
   Claude's recommendation: a command first.
3. **When?** On demand only, or also automatically: before an upgrade's first start (the
   one-way step), daily, or both? How many are kept? Thresholds are yours.
4. **Where?** A default place (`~/sm-backup`, where you keep them today?) and whether the
   operator can choose another. Copies off this computer stay yours to make.
5. **Restore and the upload queue.** An older backup's queue holds as pending some uploads that
   went out after it. The ways: (a) restore the queue as it was, accepting that some contacts may
   be sent twice; (b) restore it with forwarding held until the operator releases it; (c) another
   rule of yours. What QRZ, ClubLog and SM Cloud each do with a contact sent twice is not
   verified, and needs checking before this is built. Claude's recommendation: (b). A hold must
   be its own state, not a disabled binding: at startup a disabled binding's queued rows are
   discarded (`cmd/smd/lifecycle_adapters.go:854-892`), which would lose the queue being kept.
   It must survive restarts and the activation of another archive, and cover the SM Cloud
   reconciler; whether it also holds evidence sync is a separate choice (codex-352). A hold that
   only stops the workers can still lose work, because startup's recovery runs before any worker
   starts: it resets `in_progress` rows, re-arms credential-rejected ones and discards rows for a
   disabled or absent binding. Tested through two starts, with an enabled binding whose account
   cannot be resolved kept apart from a disabled or absent one: every captured job is accounted
   for, and nothing is sent before release (codex-354, codex-355).
6. **Restore and SM Cloud.** After an older backup is restored, SM Cloud may hold later contacts
   of bound logbooks; `smd restore` can bring them back by identity (`install.md`). Should the
   restore point to it, or run it? A later edit can be lost, read from the code and not
   exercised (codex-352): if the backup restores revision 7 of a contact and SM Cloud holds
   revision 8, `smd restore` skips the existing contact (`internal/qsoservice/restore.go:68-78`),
   and the reconciler counts the newer cloud row but never takes it
   (`internal/forwarding/smcloud/reconcile.go`, `diffManifests`). An edit made locally then is
   revision 8 with a later `modified_at`, and the cloud applies it over its own revision 8
   (`internal/cloud/store/store.go`, `upsertTx`); only a strictly later `modified_at` does, while
   an exact tie with different content is refused as a version conflict that rolls the batch
   back. A newer deletion in the cloud is the same case. The tests keep these cases apart
   (codex-354).
   Both need tests before this is built, and so does a local edit or deletion made offline after
   the restore (criterion 10). Codex's recommendation, which Claude shares: report the divergence
   before uploads are released, and leave the resolution to you. Also yours (codex-353): when a
   bound logbook cannot be checked (SM Cloud unreachable), which destinations, if any, may resume
   in that state, including under Q5 (a)?
7. **Encryption?** Owner-only and plain, or encrypted with a passphrase you keep? Claude's
   recommendation: plain and owner-only first; encryption only for a concrete need, such as
   keeping copies off this computer.
8. **In or out of scope:** an integrity check on demand (W-0014's "integrity"), and rebuilding a
   station with no backup (the "rebuilding" of 2026-11-06). Claude's recommendation: both out;
   the SM Cloud path stays as documented.

## References

- `docs/install.md` (the full-station-backup paragraph; *There is no rollback to an older
  build*; `smd restore`), `docs/v2-design/config.md` (`qso_archives`, `datastore`).
- `docs/v1-analysis/invariants.md` (*Authoritative data vs cache of remote*).
- `cmd/smd/main.go` (subcommands), `cmd/smd/archive_paths.go`, `internal/archive/`,
  `internal/database/sqlite/bootstrap.go`, `internal/evidence/schema.go`, `internal/desktopid/`,
  `desktop/src/discovery.mjs`, `desktop/src/pin.mjs`, `internal/pskreporter/service.go`,
  `internal/qsoservice/restore.go`, `internal/forwarding/smcloud/reconcile.go`,
  `internal/cloud/store/store.go`, `cmd/smd/lifecycle_adapters.go`, `internal/enums/modes`,
  `internal/enums/dxcc`.
- [`dogfood-inbox.md`](../dogfood-inbox.md) (2026-11-06 note; triage item 4),
  [`W-0014`](W-0014-deferred-product-workstreams.md), [`W-0021`](W-0021-qso-archives.md).
