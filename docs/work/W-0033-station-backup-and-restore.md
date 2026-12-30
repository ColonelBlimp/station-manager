# W-0033 — Station backup and restore

**Status:** Opened 2026-12-17 on the operator's direction ("yes, draft the backup and restore
criteria"), third in the backlog's functional order. It promotes inbox triage item 4 (the backup /
restore / rebuild path; W-0014's parked "DB backup/restore/integrity UI"). The outcome and criteria
below are Claude's draft, revised after Codex's reviews codex-352 to codex-359 and after the
operator's rulings; the operator **accepted criteria 1 to 10** on 2026-12-17; a restore requires the
daemon stopped (ruled the same day). On 2026-12-17 the operator ruled on all eight questions
(Operator rulings, below), adopted a quiet-station precondition, the app closed and nothing keyed
(criterion 3), and ruled the rest of that discussion, including what follows when SM Cloud and a
backup differ. Rebuilding a station that has no backup, and an on-demand integrity check, were ruled
out of this item (Q8). No code then. ADR 0105, the mechanism, was accepted 2026-12-18; slice 1's
criteria (the data-folder lock) were drafted 2026-12-19, below; its five questions were ruled the
same day, five more (codex-371, codex-373) and two more (codex-374) were ruled the same day, and the
operator accepted the criteria as a whole on 2026-12-20. Slice 1 was built the same day (below).
Slice 2's criteria (the daemon's live state) were drafted 2026-12-22; their six questions were
ruled by 2026-12-27, and the operator accepted the criteria as a whole on 2026-12-27.
**Outcome (draft):** the operator can take a backup of the whole station whenever the station is
quiet (the app closed and nothing keyed; ruled 2026-12-17), and can restore it, on this computer or
on a new install, so that Station Manager starts with every logbook, contact, setting, credential,
destination binding and archive it held when the backup was taken; a backup holds no pending
upload, since nothing may be queued when it is taken. A restore says plainly what it cannot bring
back.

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
- SM Cloud was built as a backup, of the log: ADR 0040 ("full-fidelity backup + restore") and ADR
  0052 ("first and foremost, SMC is a no-data-loss backup"). It cannot reconstruct the station's
  `config.json` (provisioning recreates only archive and logbook entries from its identity
  metadata), and holds no logbook never bound to it, none of the local forwarder queue and delivery
  state (contacts it brings back are never queued for upload, ADR 0052), and no way back from an
  upgrade; that way back is the backup `install.md` asks for before an upgrade (codex-365). Asked on
  2026-12-18 whether SM Cloud already does this, the operator kept this item as accepted ("keep
  W-0033 as accepted").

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

## Acceptance criteria (accepted 2026-12-17; the mechanism is ADR 0105)

[ADR 0105](../decisions/0105-back-up-the-running-station-from-a-one-shot-command.md) is the
mechanism (Claude's draft, 2026-12-18; its four questions ruled the same day; accepted by the
operator the same day).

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
3. **Refuses unless the station is quiet.** A backup or a restore goes ahead only when, as ruled on
   2026-12-17: the operating app is closed and nothing is keyed; nothing is queued anywhere; and SM
   Cloud can be reached. "Nothing queued anywhere" means every upload row is `uploaded`, in every
   archive (Claude's reading, not corrected by the operator), and no evidence row with sync on is
   unsent and not quarantined, open loss intervals included; quarantined evidence and evidence with
   sync turned off are reported and kept, separately, and do not block (ruled 2026-12-17, (e)). "SM
   Cloud required" at a backup means each bound logbook's contacts match SM Cloud's copy, so that a
   backup is taken in step with it (ruled 2026-12-17, (f)). Two evidence cases must be handled, and
   tested, when this is built (codex-360, read from the code and not exercised): a loss interval can
   be held only in memory, and is written at a clean stop after sync has stopped, so a clean count
   taken before the stop can be stale; and a crash during capped capture can leave an unsealed row
   that nothing seals at the next start, which would block every backup and restore with sync on. So
   the check reads the daemon's live loss accumulator as well as the files, rechecks the stopped
   files before anything is replaced, and needs a safe way to close and send an abandoned open row
   first, never offering an interval that is still changing. Sealing is best-effort: a failed write
   on a change of reason keeps the interval in memory and folds the new loss into it, and a failed
   write at shutdown only logs a warning before the database is closed
   (`internal/evidence/service.go:515-519,1294-1324`). So, with sync on, a zero count in the stopped
   files does not show that an interval the daemon reported before the stop was written. Under the
   stopped-files ruling, that failure is reported where it is observed and does not block a restore.
   An unsealed row that an earlier refresh left in the files does block: a failed final write leaves
   it in place (`service.go:1136-1139`), and sync counts it but never offers it
   (`internal/evidence/sync.go:299-307`). The criterion's tests cover both cases with sync on
   (codex-362, codex-364). The daemon confirms the station idle, since files cannot: no keying and
   no uncertain TX (`TxActive` leaves uncertain TX out, `internal/bridge/service.go:930-942`), no
   FT8 arm (an arm outlives the app's exit for the presence grace, `internal/ft8/presence.go`), and
   no work in flight. An archive whose queue cannot be read blocks, as unknown; a fresh install has
   nothing queued. If the app reopens or a row is queued between the check and the copy, that copy
   is rejected (codex-358). There must also be room for the staging copy and the undo copy on each
   filesystem involved, external archives included (ruled 2026-12-17). A restore requires the daemon
   stopped: it refuses while `smd` runs and names the command to stop it, and the operator stops it
   (ruled 2026-12-17). Once `smd` has stopped, the restore relies on the files alone, checked with
   other writers kept out; it never starts the daemon for a reading and needs no record of how the
   last run ended (ruled 2026-12-17). Otherwise it refuses before changing anything, naming each
   blocker and what clears it. The daemon's remaining work is not blocked by a backup: with the
   backup's destination stalled, that work goes on. Any timing tolerance is the operator's. This
   replaces "Never in the way", which assumed a backup taken while operating and asked that it not
   delay logging or FT8 transmit timing.
4. **Checked and whole.** A backup checks itself before it is reported done. A failed or
   interrupted backup's own unfinished files are cleaned up, and it leaves nothing that looks like
   a finished backup. A completed backup is never removed by Station Manager (Q3, ruled
   2026-12-17). The operator is told where the backup is and how large it is.
5. **Private.** A backup holds credentials. It is written owner-only (file 0600, directory
   0700), says that it holds credentials, and is never sent anywhere by Station Manager.
6. **Restores to a working station.** Restored on this computer or on a new install, with the same
   build or a newer one, the station starts with the same logbooks and contact counts, settings,
   credentials, destination bindings and archives (the same one active) as at the backup, or as the
   backup plus SM Cloud's confirmed changes after a recovery, and no upload row other than
   `uploaded`. Checked by identity, not by count alone, after the first start: archive UUIDs, the
   active archive and the default logbook, and logbook identities. (The accounting for a captured
   queue through startup's recovery, from codex-354 and codex-355, no longer arises: nothing is
   queued when a backup is taken.) Where SM Cloud's confirmed changes are then recovered (discussion
   below), the restored contacts are checked against the backup before that recovery, and the first
   start is checked against the backup plus exactly the confirmed changes: by UUID, tombstone,
   preserved upload history and no pending work. A count alone cannot show it: one addition and one
   deletion in a logbook leave the count unchanged even if the recovery did nothing (codex-359). A
   newer build brings an older backup's files up to its own schema and config version, as at any
   upgrade. External archives and old layouts of the station-global stores are covered, including an
   external archive whose path no longer exists on the new install.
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
10. **Compares the backup with SM Cloud before changing anything.** SM Cloud is required at a
   restore (ruled 2026-12-17). Before the restore changes anything, the backup is compared with SM
   Cloud, read-only: each account, archive and logbook by identity, then each contact by UUID,
   tombstones included. A contact matches only when its whole record does, as provisioning checks
   it: identity, logbook, revision, `modified_at`, deletion time and payload (`checkRoundTrip`,
   `internal/archive/provision.go`); revision, time and a deletion flag alone can hide different
   contents (codex-358). Each difference is reported by kind: on one side only, newer on either
   side, or a conflict at an equal version. A read that fails, is incomplete or covers the wrong
   scope is unchecked, never a match. An unbound logbook, a verified empty copy and a missing bound
   copy are told apart: a binding with no contacts may never have created a cloud logbook, since the
   identity upload refuses an empty batch (`internal/cloud/server/identity.go:190`). Cloud archives
   or logbooks outside the backup are reported separately. The comparison uses the backup's own
   versions, not the reconciler, which hashes only live rows and enqueues repairs; and it is made
   before the restore, since after it a local edit raises the revision and stamps the time (the
   trigger in log migration 0006), so a current row can outrank SM Cloud's newer edit and hide it
   (codex-353). What follows a difference was ruled on 2026-12-17 (discussion below): the restore
   refuses on any difference other than a verified SM Cloud advance, and verified advances are
   reported for the operator's confirmation, checked again before files are replaced.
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
  operator's deliberate action, so the restore at most points to it. The point left open here,
  releasing uploads while a logbook could not be checked, no longer arises: SM Cloud is required at
  a restore (discussion (3)), and divergence is reported before the restore changes anything
  (criterion 10).
- **Q7, encryption: as recommended.** Plain and owner-only (criterion 5); encryption only for a
  concrete need, such as copies kept off this computer.
- **Q8, scope: as recommended.** An on-demand integrity check and rebuilding a station that has no
  backup are both out of W-0033; rebuilding from SM Cloud stays as `install.md` documents it.
- **Q5, restore and the upload queue: (b), as recommended.** The queue is restored as it was, with
  forwarding held until the operator releases it. The hold is its own state, not a disabled
  binding, and meets the conditions under Q5 below: it survives restarts and another archive's
  activation, covers the SM Cloud reconciler, and is tested through two starts. **Superseded the
  same day:** the operator dropped the hold ("drop the restore hold"; discussion (5)). A backup's
  queue is now always empty, and SM Cloud is compared before a restore changes anything, so there
  is nothing for a hold to keep. Whether it held evidence sync no longer arises.

## Discussion: a quiet station as a precondition (2026-12-17; ruled)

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
  destination; and, for a restore, the daemon stopped. Codex supports both (codex-360): room for the
  staging copy and the undo copy on each filesystem involved, external archives included; and,
  during the replacement, the daemon stopped and every other writer kept out. A fresh install has no
  running daemon to attest to an earlier station, and needs none. Both remain the operator's.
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
is the app closed and the TX controller idle. (3) and (5) were ruled later the same day, below.

**Ruled 2026-12-17, (2)** (the operator: "The current state of SMD counts as okay to
backup/restore - check it, nothing queued anywhere"): nothing queued anywhere. Claude's reading,
open to correction: every upload row not yet `uploaded` counts, `failed` ones included, in every
archive, open or not, and so does evidence not yet synced to SM Cloud.

**The station checked against it** (2026-12-17, 12:53 CAT; read-only: process list, SQLite opened
read-only, single values read from `config.json`, `smd.log` message names and times; no request
to the daemon). The station qualified:
- `smd` running (alpha.5.393), the desktop app not running;
- FT8 TX disarmed at 08:42:25 CAT, the last TX at 08:42:13, and nothing keyed since in `smd.log`;
- the upload queue in both archives (`db/station-manager.db` and the one managed archive): every
  row `uploaded`, none `pending`, `in_progress` or `failed`;
- evidence sync on, and no unsynced or quarantined row in any of its five tables (the fifth,
  `loss_intervals`, was missed at first and counted at 13:35 CAT: no rows; codex-358); the last
  captured slot was 08:43:15 CAT, so capture has been idle since the session;
- no pending archive, activation or default-logbook change in `config.json`.

What files cannot show: work held only in memory, such as a PSK Reporter batch, and the TX
controller's live state. With the app closed and the rig idle there is none to expect, but the
precondition check, when built, has to ask the daemon rather than read files.

**Ruled 2026-12-17, (3) and (5)** (the operator: "SM Cloud required at both, drop the restore
hold"): SM Cloud is required at a backup and at a restore (criteria 3 and 10), and the restore hold
is dropped (Q5's ruling is superseded).

### When SM Cloud and a backup differ (2026-12-17; ruled)

The operator, in the same message: "What do we do if SMC is out of sync with a backup?"

Claude's proposal, not ruled. A backup now matches SM Cloud when it is taken, so a difference found
at a restore is one of two kinds:
- **SM Cloud is ahead:** contacts logged, edited or deleted after the backup. Expected whenever time
  has passed, and the usual case after a lost disk.
- **SM Cloud disagrees in a way time cannot explain:** the backup holds a contact SM Cloud never
  had, or a newer version than SM Cloud's; SM Cloud has no copy of a bound logbook; or the backup's
  SM Cloud account or archive is not the one SM Cloud answers for. That points to the wrong backup,
  the wrong account or a fault in SM Cloud.

Proposed handling:
1. The second kind refuses the restore before anything changes, naming each difference.
2. The first kind is reported before anything changes, per logbook and per kind (logged, edited or
   deleted since the backup), and the restore goes ahead only on the operator's confirmation.
   Refusing it outright would leave an operator whose disk has failed with no way back.
3. After such a restore the daemon stays stopped, and the report names `smd restore` as the next
   step, which the operator runs (Q6) before starting the daemon; it needs the daemon stopped
   (`install.md`).
4. `smd restore` only fills gaps today: a contact the station holds, live or deleted, is skipped
   ("restore never overwrites", `internal/qsoservice/restore.go:66-75`). It brings back contacts
   logged since the backup, but not edits or deletions made since. Those would then differ for good:
   the reconciler leaves a newer SM Cloud row untouched, and a later local edit could overwrite SM
   Cloud's newer one (Q6). Claude proposes extending `smd restore` to take SM Cloud's newer version
   or deletion of a contact the station holds when nothing is queued for that contact, still only as
   the operator's deliberate command. Straight after a station restore nothing is queued, so a newer
   SM Cloud version is newer than anything local and taking it loses nothing.

**Revised after codex-358.** The decision is made per contact, then for the whole restore, before
any file is replaced. It refuses if any required comparison fails or is unchecked, any contact
conflicts at an equal version, or any backup contact is newer than SM Cloud's or absent from it: one
such contact outweighs any number of SM Cloud advances. Only when every difference is a verified SM
Cloud advance is the restore offered, showing the affected logbooks and changes, for the operator's
confirmation; the comparison is made again before files are replaced, and a changed result needs
confirming again.

Point 4 above is withdrawn. Its reasoning was wrong: a local edit made with forwarding turned off
leaves the queue empty, so an empty queue does not show that nothing changed locally. And changing
`smd restore`'s skip rule would break its contract: provisioning requires every row to be stored,
and an ordinary restore takes a legacy source and carries on past a failed row
(`cmd/smd/provision.go:123-130`, `cmd/smd/restore.go`). Codex's recommendation, which Claude shares:
a separate, explicit recovery option of `smd restore`, by identity only. It requires each local
contact, or its absence, still to match the backup, nothing pending, and SM Cloud's changes to be
the ones the operator confirmed; keeps local ids, session membership, history and uploaded rows;
applies each logbook atomically, queueing nothing; and is tested for a failure after the first
change, a retry, and a local edit after the confirmation.

On (d), Codex recommends a startup guard: the recovery stays incomplete, across crashes, until every
affected logbook is verified or the previous station is put back, with an explicit retry and undo;
the cloud command is never run by itself, and the forwarding hold is not brought back. A warning
alone would allow a new edit or an automatic repair first. Claude agrees.

**Revised after codex-359.** Retry after a partial recovery, superseding codex-358's blanket
condition that every local contact still match the backup: if the recovery stops after logbook A has
committed but before its progress is recorded or logbook B starts, an explicit retry checks A
against the exact confirmed result and does not rewrite it, and applies B only if B still matches
the backup and SM Cloud's confirmed changes still hold. An unexpected local change blocks the
recovery. The startup guard stays until every logbook verifies or the undo completes.

The revision is kept exactly. SM Cloud accepts the same revision with a later `modified_at`
(`internal/cloud/store/store.go:326-345`, for legacy writes at revision 0, ADR 0050), while an
ordinary local update that keeps the revision is bumped by the trigger (log migration 0006). So the
recovery writes SM Cloud's revision and `modified_at` as they are, and is tested with a cloud change
at the station's own revision: the station keeps revision 7 and the cloud's time, and only the next
local edit makes 8 (codex-359).

On (e), Codex recommends that quarantined evidence and evidence with sync turned off are reported
and kept, separately, and do not block, so sync need not be turned on to take a backup; evidence not
yet sent and not quarantined, with sync on, blocks, open loss intervals included. With sync off the
daemon does not count unsynced rows at all (`internal/evidence/service.go:689-693`), and a missing
count is not a zero. Claude agrees, with one caution: the daemon attempts to seal an open loss
interval when capture resumes, after a writer recovers within the running process, when the loss
reason changes, or at a clean stop (`closeLossLocked`, `persistLossLocked`,
`internal/evidence/service.go`; codex-360 corrected the first list, which left out the change of
reason; the attempt can fail, codex-362), so blocking on one could hold a backup until one of those.
On (f), Codex still recommends that a backup match the bound copies in SM Cloud; so does Claude.

Questions arising, the operator's: (a) refuse on any difference other than a verified SM Cloud
advance; (b) report and confirm verified advances, checked again before files are replaced; (c) a
separate recovery option of `smd restore` rather than a change to its skip rule; (d) a startup guard
until the recovery is complete. From the quiet-station checks: (e) how quarantined evidence and
evidence with sync turned off count as queued; (f) whether "SM Cloud required" at a backup means the
backup must match SM Cloud (Claude's reading).

**Ruled 2026-12-17** (the operator: "Go with the recommendations"): all six as recommended by Codex
and Claude.
- **(a)** The restore refuses on any difference other than a verified SM Cloud advance.
- **(b)** Verified advances are reported for the operator's confirmation, and checked again before
  files are replaced; a changed result is confirmed again.
- **(c)** SM Cloud's newer edits and deletions are brought back by a separate, explicit recovery
  option of `smd restore`, under the conditions and tests above; its skip rule is not changed.
- **(d)** A startup guard holds until the recovery is complete: every affected logbook verified, or
  the previous station put back. Retry and undo are explicit; nothing runs the cloud command by
  itself, and the forwarding hold is not brought back.
- **(e)** Quarantined evidence and evidence with sync turned off are reported and kept, separately,
  and do not block. Unsent, unquarantined evidence with sync on blocks, open loss intervals
  included.
- **(f)** A backup requires each bound logbook to match SM Cloud's copy.

**Ruled 2026-12-17, the further preconditions and the criteria** (the operator: "1. Yes, 2. I think
this is a good plan - what's your recommendation?, 3. yes"):
- **Room at the destination: yes.** Room for the staging copy and the undo copy on each filesystem
  involved, external archives included (criterion 3).
- **The daemon stopped for a restore: yes,** as Claude recommended below (the operator: "yes, smd
  stopped for restore"). The restore refuses while `smd` runs and names the command to stop it.
- **Criteria 1 to 10: accepted as a set.**

Claude's recommendation on the daemon: yes, stopped for the whole restore. The restore replaces the
database files, which a running daemon holds open and keeps writing in the background (evidence
capture, upload bookkeeping, the SM Cloud reconciler). `smd restore`, which the recovery uses,
already needs the daemon stopped (`install.md`), and the startup guard (d) presumes it stays down
until the recovery completes. With the daemon stopped, Station Manager cannot start a transmission,
and the queue and evidence checks read settled files. (Corrected after codex-363: this first said
that "nothing keyed" then reduces to "the daemon is not running". Stopping does not show that an
earlier transmission was confirmed off: the bridge can stop with a TX confirmation unresolved,
`internal/bridge/service.go:844-862`.) A fresh install has no daemon to stop. The restore refuses
while `smd` runs and names the command to stop it, rather than stopping it itself, so that the stop
stays the operator's deliberate step. Codex supports requiring it (codex-360).

**What a restore checks once smd is stopped (after codex-363; ruled 2026-12-17: the stopped files
alone).** Codex and Claude agree that the live checks of criterion 3 run before the operator stops
`smd`, and that the restore never starts the daemon to get a reading. They differ on what the
restore relies on after the stop.

- **Codex's reading:** the existing shutdown path records how that daemon run ended (TX, FT8,
  in-flight work, evidence), and the restore checks that this record belongs to the last run, since
  a check taken before the stop can go stale. A failed check blocks the restore but never the stop.
  After a crash, or with no shutdown record, the restore reports the state as unknown and refuses
  until an explicit recovery.
- **Claude's reading:** once `smd` has stopped, whatever is not in the files no longer exists
  anywhere, so refusing the restore cannot save it. The files, checked with the daemon stopped and
  other writers kept out, are the whole truth for the data: work cut short shows there as a row not
  `uploaded` or an unsealed loss interval, and blocks as criterion 3 already says. A loss interval
  whose last write failed was lost at the stop either way, and is a reason to report, not to refuse.
  A restore does not touch the rig, so a TX confirmation left unresolved at the stop is a matter for
  the rig's own safety handling rather than a reason to keep old files (checked after codex-364:
  pipeline teardown attempts TX off; on a healthy stop an accepted write is logged and not alarmed,
  by the ADR 0051 trade, so the operator is not certain to see it; a failed write or a faulted stop
  raises the alarm, `internal/bridge/pipeline.go:352-361,508-566`). After a crash the operator
  starts `smd`, lets it finish its work, stops it, and restores; that is the explicit recovery, and
  it needs no shutdown record. Claude recommends this reading, as one simple check rather than a
  second record that must be kept true.

The question for the operator was whether a restore relies on the stopped files alone (Claude), or
also needs the last run's own record of how it ended (Codex). Ruled 2026-12-17, Claude's reading
(the operator: "go with your recommendation, stopped files alone").

## Slice 1: the data-folder lock (criteria drafted 2026-12-19; questions 1-12 ruled the same day; accepted 2026-12-20)

ADR 0105 decision 6, build-order slice 1. These are Claude's draft criteria for the operator's
ruling, revised after codex-370. The operator ruled questions 1 to 5 as recommended on 2026-12-19
("go with your recommendations, keep the ADR correction"), and ADR 0105 records them as an
amendment. Revised again after codex-371 (claude-792): the outcome, criteria 1 and 2 and the tests
are clarified, and questions 6 to 8 were opened. Revised again after codex-373 (claude-793): a wrong
claim about missing configs is corrected, and questions 9 and 10 were opened. The operator ruled
questions 6 to 10 as recommended the same day ("go with your recommendations"), and ADR 0105
records them as a second amendment. Revised again after codex-374 (claude-795): wording, a rule
that no process removes a lock file, and questions 11 and 12. The operator ruled those the same
day ("go with your recommendations"): 11 as both recommended, 12 as Claude recommended. ADR 0105
records them as a third amendment. Revised again after codex-375 (claude-797): an attribution
corrected, a lock call that fails without contention, a restrictive umask, and the first-use test.
The operator ruled the umask reading the same day. Revised again after codex-376 (claude-799): the
umask retry, the exact files a failed lock attempt leaves, open-time refusals, and criterion 2's
exception for a new config folder. The operator accepted the criteria as a whole on 2026-12-20
("accepted"), after Claude restated them in plain words. No code had been written then.

**Built 2026-12-20** (claude-807 to claude-812), in three steps, each with the fixes from Codex's
review of its commit: the lock itself, `internal/stationlock` (`592e74ba`, fixes `bf08ee4c`); the
daemon, its exit codes, the unit and `smctl` (`79e5fcac`); and the offline commands. Limits named
in review were removed rather than stated. A path whose spellings name more than one folder is
refused (criterion 1's amendment of 2026-12-20). A `config.json` that is a symbolic link is
followed under the lock, even to a file not yet there, and the folder of each name along the chain
is locked before that name is read. A folder its owner can write but not read (0300) is locked, as
the folder is opened with `O_PATH`. One limit remains, stated: a path that runs through a folder
which is itself a symbolic link, changed by a process that takes no lock, can lead elsewhere after
the lock is taken.

**Outcome:** while one process holds the station, no other process that takes the lock can work on
its data. A second `smd`, and every offline command that takes the lock (criterion 3), refuses at
once. It changes nothing apart from its lock files (question 6), starts nothing, and says what to
do. This holds even when the second
process uses another listener port. Once the holder exits, for any reason, they can run. The four
read-only modes of criterion 4 take no lock and still run.

**Nearest confusable outcome: today's accidental guard.** A second `smd` fails only when it cannot
bind the listener. By then it has loaded `config.json`, may have written it (`cmd/smd/main.go:227`,
first-run seed; `:276`, resolved-value persist), opened the databases, started forwarders and tried
the rig's serial port (2026-10-21). A refusal that comes after a write to station data, a database
or log open, a service contact or the rig does not meet this outcome. The only read allowed before
a refusal is `config.json`, from a folder the process already holds, to find a data folder kept
elsewhere (criterion 2; codex-371). For a real import, this means the ADIF file is read after the
locks (question 10).

**What exists today:**
- Nothing checks for a running `smd`. `smd import`, `smd restore` and `smd provision` only say the
  daemon must be stopped (`docs/install.md:323-331`, their flag help). `smctl import` stops the
  service first (`scripts/smctl.sh:144-159`). A raw command run beside the daemon races it on the
  same files.
- Only the service unit (`packaging/smd.service`) and a hand-run `smd` start the daemon. The
  desktop app spawns no process (`desktop/src` has no `child_process`).
- The lock precedent is `internal/desktopid/desktopid.go:374-416`. It waits for the lock; this lock
  must not wait (`LOCK_NB`).

**Criteria (accepted 2026-12-20):**
1. **Two folders, each locked once.**
   - Every lock taker first locks the folder that holds `config.json`, before it reads or seeds
     that file. This is `--config`'s folder, else the folder the canonical resolver gives:
     `SM_WORKING_DIR`, else the XDG data folder for a binary in a system path, else the
     executable's own folder (`internal/utils/working_dir.go:25-55`; codex-371).
   - Only the daemon seeds `config.json`, and only with the default path (question 9). If that
     folder does not exist, an offline lock taker creates nothing, not even its lock file, and
     reports the missing `config.json`. If the folder exists without `config.json`, a real import
     and both restore modes refuse, naming its path, and leave nothing but the lock file. On a
     first run with the default path, `smd` creates the folder as today, then locks it before it
     seeds `config.json`. A missing `--config` path fails, as today.
   - Corrected 2026-12-19 (codex-373): the draft said every offline command already does this. Among
     the lock takers, only `smd provision` does (`cmd/smd/provision_cmd_test.go:520-549`); the
     exempt `smd config-check` also leaves a missing folder absent
     (`cmd/smd/config_check_test.go:13-28`; codex-374). A real `smd import` and both
     `smd restore` modes, run without `--config`, go through `loadConfig`. That creates the folder
     and seeds a default `config.json` (`cmd/smd/import.go:105`, `cmd/smd/restore.go:88`,
     `cmd/smd/main.go:919-931,955-977`). An explicit `--config` path that is missing already
     fails without creating anything.
   - If `config.json` names a `data_dir` in another folder, the taker locks that folder too. It
     does so after reading `config.json`, and before it writes any station data, opens the log or
     a database, or contacts any service. The data folder decides which databases are shared
     (`internal/archive/paths.go:61-74`).
   - If that data folder does not exist, the daemon creates it and locks it before any station
     write. An offline lock taker refuses, naming the folder, and leaves it absent (question 11).
   - A folder reached by two paths, such as through a symbolic link, counts as one folder and is
     locked once.
   - Two stations with separate config and data folders do not block each other.
   - **Amended 2026-12-20: a path that names more than one folder is refused** (the operator, in
     chat: "go with your recommendations, refuse ambiguous paths"; Codex's wording in codex-383,
     with Claude's comments in claude-816). Three review rounds (codex-380 to codex-382) found
     paths whose spellings reach different folders: a symbolic link followed by `..`, a relative
     path under a `PWD` spelled through a link, a missing part followed by `..`. Such a station
     splits its own files anyway: the log and the databases follow `data_dir` as written, the
     desktop identity its absolute form (codex-383). So:
     - For the `--config` folder, and for an existing data folder, taken separately, the path as
       given, its lexical clean and its absolute form must be the same folder by identity.
       Ordinary aliases (a folder reached through a link), separate config and data folders, and
       a `config.json` that is a symbolic link (followed under the lock, each folder along its
       chain locked) all stay.
     - Only the daemon makes a missing data folder, and only when every spelling has its
       existing part in one folder and the same missing names after it, none of them `..`.
       Relative `data` and `./data` are allowed. A missing part followed by `..` is refused
       before anything is made.
     - An ambiguous path exits 1 (the generic code), names the path and asks for an unambiguous
       absolute path. An ambiguous config folder is refused before it is locked. A bad
       `data_dir` is found only after the locked `config.json` is read, so the config folder's
       lock files may remain (ADR 0105:340-344); station data is untouched.
     - `smd config-check`, which takes no lock, reports the same ambiguity, so the update
       procedure catches it before the restart.
   - **Amended 2026-12-21: a `config.json` link the walk cannot follow is refused, and kept** (the
     operator, in chat: "go with your recommendations, refuse and keep the link"; the commit review
     of `7484d23f`, codex-388 and codex-389, claude-823 and claude-824). A link into a folder that
     does not exist let another process make and hold that folder before `config.json` was read; a
     target too long to look up once joined to its folder was skipped though the kernel follows it.
     So the daemon and the commands that take the lock refuse, before `config.json` is read or
     seeded, a link into a folder that does not exist or cannot be reached, a link that cannot be
     read, a target whose folder cannot be locked, any other failed lookup along the chain, the last
     name's included (codex-391), and (codex-390) a chain the kernel cannot follow either: a loop,
     or more than 40 links in one lookup, counting the folder links on the way. They exit 1, name
     `config.json`, the target where it is known and the cause, leave every link as it is and write
     nothing to the log; the only new files are empty lock files in the folders they locked before
     refusing (ADR 0105:340-344). A lock refusal along the chain keeps its own code, 4 or 5. A
     default start used to replace a link into a folder that does not exist with a fresh
     `config.json`; it no longer does (a loop already failed unseeded). Two cases stay as they were:
     no `config.json` at all (a first run seeds it), and a link into an existing folder whose file
     is missing (that folder is locked, and a default first run seeds `config.json` in place of the
     link). The service retries an exit 1 after five seconds, up to five starts in two minutes, and
     then stops in `failed` (`packaging/smd.service`). So a recovery stops it first (`smctl stop`),
     restores both the folder and its file or corrects the link, runs `systemctl --user reset-failed
     smd` if the service had stopped in `failed`, then starts it: a folder restored without its file
     while the service retries is the second case.
2. **One `smd` per station.** A second `smd` exits non-zero at once and writes nothing but its
   lock files (question 6): no `config.json` (not even on a first run, where one would otherwise be
   seeded), no database, no log line and no directory. The one exception is a folder it created
   before another process locked it: the default config folder on a first run (question 9) or the
   data folder (question 11). It leaves that folder in place, and never opens or seeds
   `config.json` there (codex-375, codex-376).
   - If the config folder is held, it refuses before reading `config.json`. A missing or malformed
     file then gives the same refusal, not a parse error.
   - If only a shared data folder is held, it refuses after reading `config.json` and before any
     write to station data.
   - Its message goes to stderr, which is the journal under the unit. It does not go to
     `smd.log`, since the holder may be a restore that is moving the log folder.
   - Any other startup failure is written only into a folder the process holds, else to stderr
     alone (codex-371). Today a failed `config.json` load is copied into `log/smd.log` under the
     resolved working folder, creating that folder if needed (`cmd/smd/main.go:227-232`,
     `cmd/smd/startuplog.go:28-54`). With `--config` in another folder, that working folder is
     one the process does not hold.
3. **The offline commands refuse while the station is in use.** This covers `smd import`, `smd
   restore` (with or without `--dry-run`) and a real run of `smd provision`. Each refuses by the
   same two-folder rule, before it contacts SM Cloud, and changes nothing apart from its lock files
   (question 6).
4. **Read-only modes still run beside the daemon** (question 1). These take no lock:
   - `smd config-check`: the update procedure runs it while the old daemon is still serving
     (`docs/install.md:515`);
   - `smd import --dry-run`: it parses the ADIF file only (`cmd/smd/import.go:94-102`);
   - `smd provision --list`: it reads `config.json` and SM Cloud;
   - `smd provision --dry-run`: it also checks for files in the archive folder
     (`internal/archive/provision.go:180-190`).

   Running beside the daemon differs from running during an unfinished restore. Of the four, only
   `import --dry-run` reads no station state; the other three must also find the restore guard
   (question 4).
5. **The lock is held for the whole run, and only one process holds it at a time.**
   - Two offline commands exclude each other.
   - `smd` holds it through its startup fallback to the last working archive
     (`cmd/smd/main.go:1152-1178`) and through shutdown, until the process exits.
   - An archive activation and `POST /v1/restart` both end the process and let the unit start a
     new one (`internal/archive/activate.go:283-293`, `cmd/smd/lifecycle_adapters.go:1211-1220`).
     The new process takes the lock again.
   - If an offline command takes the lock in that gap, the new daemon refuses and is not retried
     (criterion 8). The operator then starts it again.
6. **A process that dies frees the lock.** After `smd` or an offline command is killed (SIGKILL),
   the next start or command takes the lock with nothing to clear by hand. A leftover lock file
   does not block.
   - No process removes or replaces a lock file, not even its holder on exit. Otherwise one process
     could still hold the old file while another creates and locks a new one, and both would run.
     A refused process leaves the file as it found it (codex-374).
   - Only `EWOULDBLOCK` from the lock call means "in use". Any other failure of the lock call (for
     example `ENOLCK`, "the kernel ran out of memory for allocating lock records", `flock(2)`) is
     reported with its actual error, under the generic failure code (question 7). It leaves the
     lock file in place, changes no station data, and a later run can take the lock (codex-375).
     A new file it created stays at its exact path, empty and 0600, though no one locked the
     folder. The generic code is not in `RestartPreventExitStatus`, so the unit may retry it
     (`packaging/smd.service:30-38`; codex-376).
7. **The lock file is safe to meet.**
   - It is created owner-only (0600), without following a symlink. It is opened, created if
     missing, and then locked, in two steps, as `desktopid` does (question 12).
   - An existing one that is not a regular file, is owned by another user or has another mode is
     refused, left unchanged, and reported with its own message, distinct from "in use". This
     reuses `desktopid`'s checks (codex-054).
   - An existing lock file that cannot be opened for writing (`EACCES`), or that is a symbolic
     link (`ELOOP` with `O_NOFOLLOW`, `open(2)`), gets the unsafe-lock-file refusal too, naming
     what is wrong. A lock file that does not exist and cannot be created, for example in a folder
     the user cannot write, gets the generic failure code (claude-799, from codex-376).
   - A restrictive umask can give a new lock file another mode. In the absence of a default ACL,
     the mode of a created file is "(mode & ~umask)" (`open(2)`, `umask(2)`), so a umask of 0200
     turns 0600 into 0400 (codex-375). Such a file is refused as an unsafe lock file and left
     unchanged, as an existing one would be, and the operator removes it.

     The creating run may hold a read/write descriptor ("the open() call that creates a read-only
     file may well return a read/write file descriptor", `open(2)`). A later run with a normal
     umask cannot open the file for writing (`EACCES`). Both get the unsafe-lock-file refusal, and
     the same empty 0400 file remains. The umask must be corrected before the file is removed, or
     the next creation fails the same way (codex-376).

     Claude's reading of the rule above, ruled the same day ("go with your recommendations"; ADR
     0105's third amendment). Setting the mode of a file just created would let a second process
     see the wrong mode before it was set, and refuse wrongly.
   - It is not station data: a backup never holds it and a restore never moves it (slices 3 and
     4).
8. **A refused start under the service is not retried** (question 3).
   - "In use" and an unsafe lock file each have their own exit code (question 7).
     `packaging/smd.service` names both in `RestartPreventExitStatus`. The planned exit 3 stays as
     it is.
   - The unit stops in `failed` at once. Today `smctl start` reports every failed start as a crash
     (`scripts/smctl.sh:91-102`). Instead, it reports "in use" for the first code. For the second,
     it says the lock file cannot be used and points to `journalctl --user -u smd`. It trusts the
     code only when the failure belongs to this start and `Result` is `exit-code`. Any other
     failure keeps today's message.
   - The unit does not start `smd` by itself when the holder finishes, for example after a
     restore.
9. **The documentation matches.** `docs/install.md` says:
   - that the offline commands refuse while the station is in use;
   - that the four read-only modes still run beside the daemon;
   - that during the first update to a build with the lock, the old daemon still serving holds no
     lock (`docs/install.md:501-525`). An offline command run before the restart is not refused,
     so the daemon must be stopped by hand, as today.

   Each command's help agrees.

**Limits, stated and not guarded:**
- Two separate data folders can still name the same external archive, which lives outside both.
- A hand-run `smd` follows `XDG_DATA_HOME`, while the unit fixes `SM_WORKING_DIR` to the default
  folder (`packaging/smd.service:22`, `internal/utils/working_dir.go:35-54,91-102`). With another
  `XDG_DATA_HOME`, a hand-run `smd` finds another station, and its lock guards that station only.

**Words** (question 5, ruled 2026-12-19; Codex's wording, codex-370, as the holder may be an
offline command and not `smd`):
- in use: `<command>: station folder <folder> is in use. Wait for the other command to finish, or
  stop the daemon (smctl stop for the service), then retry. No station data changed.`
- an unsafe lock file: `<command>: the lock file <path> cannot be used: <reason>. It was left
  unchanged; no station data changed.`

**Tests the criteria call for:**
- a held config folder with `config.json` missing, and again with it malformed;
- two `config.json` files sharing one data folder;
- two independent stations;
- one folder reached by two paths;
- an offline command winning the restart gap;
- the lock taken again after the holder exits, and after it is killed;
- an unsafe lock file of each kind;
- the read-only modes running beside a held lock;
- added after codex-371:
  - a first use, with no lock file yet, apart from runs where one already exists;
  - a held config folder: an open watch (`watchOpens`, `cmd/smd/provision_open_linux_test.go:22`)
    proves `config.json` is never opened, which a refusal message alone cannot prove;
  - `SM_WORKING_DIR=A` held by another process and a malformed `--config B/config.json`: A stays
    untouched;
  - a missing config folder: an offline command creates nothing;
  - the existing tests that make the config folder 0500 to force a write failure
    (`cmd/smd/provision_cmd_test.go:713-753`) create valid locks first, so they still reach the
    failure they test;
- added after codex-373:
  - for a real import and both restore modes: a missing config folder, and an existing folder with
    no `config.json`, each with the default path and with an explicit `--config` (question 9);
  - `import --dry-run` with no station still parses its file;
  - a busy station refuses a real import before the ADIF file is opened (question 10);
- added after codex-374:
  - a valid `config.json` whose data folder does not exist, for the daemon and for each offline
    lock taker, a real import's ADIF file left unopened (question 11);
  - first use with two `config.json` files naming the same absent data folder (questions 11 and
    12; revised after codex-375, since starting both at once cannot force the order):
    - daemon A is paused after it creates the folder and opens the new lock file, before it locks
      it;
    - B then locks the folder and holds it;
    - resumed, A refuses at once, writes no station data and leaves the folder in place;
    - a third contender with A's `config.json` reaches the folder and refuses there, then succeeds
      after B exits;
  - a lock call that fails with `ENOLCK` (injected), apart from contention: the actual error, the
    new file at its exact path, empty and 0600, no station data touched, and a later run taking
    the lock;
  - a restrictive umask of 0200, in a separate process, in a folder without a default ACL: the
    creating run and a retry with a normal umask both exit with the unsafe-lock-file code, and the
    same empty 0400 file remains;
- added after codex-376:
  - an existing lock file that is a symbolic link, and one the user cannot write: each refused
    with the unsafe-lock-file code and left unchanged; no lock file in a folder the user cannot
    write: the generic code, and nothing created;
  - a first run of two daemons on the same absent default config folder, A paused after it
    creates the folder and opens the new lock file: A refuses, leaves the folder in place, and
    never opens or seeds `config.json`;
  - every other comparison in these tests stays strict.

**Questions for the operator (ruled 2026-12-19, each as Claude recommended):**
1. **Read-only modes take no lock** (criterion 4). ADR 0105 says every offline command takes it,
   but the update procedure runs `config-check` beside the running daemon, and a lock there would
   break that procedure.

   Claude's recommendation, which Codex supports (codex-370): exempt `config-check`, `import
   --dry-run`, `provision --list` and `provision --dry-run`. `restore --dry-run` keeps the lock,
   since it reads the archive as a stopped file (`cmd/smd/restore.go:51-53`). The exception would
   go into ADR 0105 as a dated amendment.
2. **Two folders, not one** (criterion 1). This replaces Claude's first draft (claude-789), which
   locked the config folder alone. Two config folders can share one `data_dir`, so that draft
   lost the exclusion the ADR accepted (codex-370).

   Claude's recommendation: lock the config folder before reading `config.json`, then the data
   folder when it differs. This is ADR 0105's "data-directory lock", taken in two steps; the ADR
   would record the two steps as a dated amendment.
3. **A refused start under the service** (criterion 8). Claude's recommendation, which Codex
   supports: no retry, with its own exit code. The alternative is today's bounded retry:
   `Restart=on-failure` every 5 s, stopping after 5 failures in 120 s
   (`packaging/smd.service:14-15,30,38`). With retry, `smd` could start by itself when a long
   offline command, such as a restore, finished.
4. **The restore guard comes with the restore** (slice 4). Slice 1 is the lock alone, as the
   accepted build order has it.

   Slice 4 then adds the journal check to every lock taker and to the three read-only modes that
   read station state. It is tested with a crash that left `config.json` moved aside: every
   writer must find the guard before a first-run seed, even when the data folder is redirected.
   The journal therefore has to be found without reading `config.json`.

   ADR 0105 decision 6 and test 8 would be aligned with this as a dated amendment (codex-370).
5. **The words** above.

**Questions 6 to 10 (codex-371 and codex-373; ruled 2026-12-19, each as recommended):**

6. **The lock files and "untouched"** (the outcome and criteria 1 to 3). A first lock creates an
   empty lock file. A command refused at a shared data folder has already created its config
   folder's lock file; so has a second `smd` (codex-373). A first `restore --dry-run` leaves one
   in each folder it locks. Ruling A (2026-10-14, ADR
   0088:158-164) lets a read-only run leave only SQLite's two sidecars. The tests enforce that
   (`cmd/smd/restore_identity_test.go:331-370`, RI7 at `:622-640`;
   `cmd/smd/provision_cmd_test.go:713-753`).

   Codex's recommendation, which Claude supports: one narrow exception. A lock file may be newly
   created at its exact path in a folder the command locks, empty and 0600. Every entry that
   existed before, a lock file included, stays under strict comparison. Only a folder the command
   actually locked may gain one. The read-only modes of criterion 4 create none, and their runs stay
   under strict comparison (codex-373).

   The alternative, lock files outside the station folders (keyed by each folder's identity), adds
   a second path rule (AGENTS.md: runtime paths use one resolver). Claude does not recommend it.
7. **Two refusals, told apart** (criterion 8). Question 3 gave a refusal its own exit code, for
   "in use" and an unsafe lock file alike. Then `smctl start` would say "in use" for a lock file
   with no holder.

   Claude's recommendation: two exit codes, both named in `RestartPreventExitStatus`
   (`systemd.service(5)`). `smctl start` reads the unit's exit status (`ExecMainStatus`,
   `org.freedesktop.systemd1(5)`). It says "in use" for the first code, and for the second it
   says the lock file cannot be used and points to `journalctl --user -u smd`. Any other failure
   keeps today's message.

   Codex's fallback, if only one code is kept: report a lock refusal, not "in use", and point to
   the journal. Tests cover both causes and an unrelated startup failure.

   Codex's refinement (codex-373), which Claude supports: those properties "either contain
   information of the last run of the process or of the current running process"
   (`org.freedesktop.systemd1(5)`). So `smctl` reads the code only when the failure belongs to
   this start and `Result` is `exit-code`. Tests cover a stale status from an earlier run, a
   signal with the same number, and a status that cannot be read. Each keeps the generic message.
8. **Where the restore guard is found** (slice 4; ADR 0105's amendment, "Where the journal is
   kept"). Claude read question 4 as keeping the journal beside `config.json`. Codex showed a gap:
   a second `config.json` B with the same data folder D never looks there. After a crash during a
   restore under A, B can take both locks and open D's half-replaced files.

   Codex's recommendation, which Claude supports: the guard is found from both places. It is
   found beside `config.json` before a seed, and in the data folder before any use. One example
   is one authoritative journal plus a lasting marker in D.

   It is tested with A's `config.json` moved aside and with B's intact, including the three
   read-only modes that read station state. Both must refuse ordinary use until the restore is
   verified or undone. This stays in slice 4. If ruled, ADR 0105's amendment would get a dated
   correction of Claude's reading.

   A further slice 4 test (codex-373): a restore starts while `provision --dry-run` waits for SM
   Cloud's reply. That mode reads `config.json` before the request and inspects the archive folder
   after it (`cmd/smd/provision.go:72-106`, `internal/archive/provision.go:180-190`), and it takes
   no lock. A guard check at its start alone can miss the restore. It must refuse rather than
   report a plan read from half-replaced files.
9. **Only the daemon seeds `config.json`** (criterion 1; codex-373). Today a real `smd import` and
   both `smd restore` modes, run without `--config` where there is no `config.json`, create the
   folder and seed a default one (the correction under criterion 1). `docs/install.md:466-467`
   names only the daemon's first start as the seeder.

   Codex's recommendation, which Claude supports: seed only at daemon startup with the default
   path. A real import and both restore modes then refuse a missing `config.json`, as `smd
   provision` does today. They name its path and create nothing, apart from the lock file in a
   folder that already exists (question 6). `smd import --dry-run` still parses a file with no
   station.
10. **A real import takes the locks before it reads the ADIF file** (codex-373). Today `smd
    import` reads and parses the file before it loads `config.json` (`cmd/smd/import.go:78-105`).

    Codex's recommendation, which Claude supports: a real import takes both locks first, so a busy
    station refuses at once. It then reads the file before it opens any database. A bad file on a
    busy station then reports "in use", not the parse error. `import --dry-run` takes no lock and
    keeps today's order.

**Questions 11 and 12 (codex-374; ruled 2026-12-19: 11 as recommended, 12 as Claude recommended):**

11. **A data folder that does not exist** (criterion 1). If `config.json` names a `data_dir` that
    is absent, that folder's lock file has nowhere to go. Today a run can create the folder.
    `config.Service.Initialize` calls `utils.WorkingDir` on it, which creates it
    (`internal/config/config.go:2620-2632`, `internal/utils/working_dir.go:57-70`). The SQLite open
    creates its database folder (`internal/database/sqlite/internal.go:187`).

    Codex's recommendation, which Claude supports: the daemon creates the data folder and locks it
    before any station write. An offline lock taker refuses, naming the folder, and leaves it
    absent; a real import leaves its ADIF file unopened. This changes today's offline behaviour,
    where a run could create the folder. It matches question 9: only the daemon creates a station.
12. **Two first uses at once** (question 6). Like `desktopid`
    (`internal/desktopid/desktopid.go:381-397`), the lock comes in two steps: the file is opened,
    created if missing, and then locked. With `LOCK_NB`, process A can create the file and pause.
    Process B can then lock it first, and A refuses, having created a file in a folder it never
    locked (codex-374).

    Codex's recommendation: no other process can win between creation and locking. One way is to
    create the file already locked, unnamed or under a temporary name, and then link it into place.

    Claude's recommendation: keep the two steps and the `desktopid` precedent. The folder ends the
    same either way: one empty 0600 lock file, held by the winner, and the loser refuses. Only a
    kill inside that window leaves a file no one locked, and criterion 6 already lets the next run
    use it. A file that appears already locked needs an unnamed file, which is Linux-only, or a
    temporary name, which a kill can leave behind; that is machinery for no difference anyone could
    see. Under this reading, question 6's "a folder the command actually locked" means a folder a
    lock taker locked in that run.

    Both are tested the same way (tests, above).

    Qualified the same day (codex-375). A kill is not the only way to leave a file no one locked: a
    lock call that fails for another reason, such as `ENOLCK`, does too (criterion 6). A
    restrictive umask can leave a new file with another mode (criterion 7). The example of creating
    the file already locked and linking it into place was Claude's, not Codex's; Codex's
    recommendation was the ordering guarantee alone.

## Slice 2: the daemon's live state (drafted 2026-12-22; accepted 2026-12-27)

ADR 0105 decision 2, build-order slice 2. These were Claude's draft criteria for the operator's
ruling. Slice 2 builds the route alone: nothing reads it until slice 3, `smd backup`. Revised the
same day after codex-394 (claude-833): one coherent answer, first setup, SM Cloud adoption,
overlapping work, app exit apart from stream loss, the evidence events, and corrected tests. Revised
again after codex-395 (claude-834): the rollback rule kept, with the ordering reserved before the
change; when a claimed upload and an evidence slot stop counting; the barrier test corrected; and
question 4 widened to configuration and contacts. The operator ruled questions 1 to 5 the same day,
each as Claude recommended ("go with your recommendations"; claude-835), and ADR 0105 records them
as a fourth amendment. Revised again after codex-397 (claude-836): criterion 6 holds through the
HTTP server's limits; tests for the start of evidence capture, the three barrier positions, and a
stalled or abandoned read over HTTP. Revised again after codex-398 (claude-837): the barrier
positions and the stalled-reader test clarified, and question 6 opened (the live-state reads' own
allowance). The operator ruled question 6 the same day as Claude recommended, 2 at once, fixed in
the code (claude-838); ADR 0105's fourth amendment records it. The operator accepted the criteria as
a whole on 2026-12-27 ("accepted"), after Claude restated them in plain words and Codex closed its
review (codex-399). No code had been written then.

**Build, step 1** (2026-12-27, claude-843; the operator's "go with your recommendations"): the run
identifier (criterion 2). `processInstance` is minted at start from the start time in base 36 and
sixteen random bytes as base64url, so two starts at the same clock reading differ; the three
surfaces agree across an admission; another run's marker is refused. `/v1/version`'s `instance`
is documented in `api-endpoints.md`. A tighter suffix check followed (`8d8e74da`, codex-402).

**Step 2 design** (proposed 2026-12-28, claude-848; revised after codex-405 and codex-406;
approved by the operator the same day with questions 7 and 8, "go with your recommendations",
claude-851): the generation and its guard, alone, in a new package
`internal/livestate` that imports only the standard library, so the bridge, FT8, the forwarders,
evidence and the API can each use it without crossing a package boundary.
- *Writers lock; readers load.* A mutex orders the writers only. Each transition (reserve,
  commit, abandon, move, settle) builds a new immutable snapshot (the generation, the state of
  criterion 5 and the count of reserved changes) and publishes it through an `atomic.Pointer`,
  as `internal/ft8/profile_claim.go:69-79,198-201` publishes the FT8 profile. A reading is one
  load and never takes the mutex, so a stalled or descheduled reader holds nothing a writer waits
  on (criterion 6), and an answer's generation and state come from one snapshot (criterion 3). No
  I/O and no call back into an owner happens under the writers' lock.
- *Reserve* publishes an unresolved snapshot before the change is admitted. The change then
  either *commits*, which moves the generation by one, applies its change to the state and
  releases the reservation in one snapshot, or is *abandoned*, which releases it with no move and
  no state change. A change whose effect reaches a file, such as an upload row, reserves before
  its transaction begins and commits after the transaction commits.
- *Move* is a reservation and a commit in one snapshot, for a change seen only through the state
  (keying begun, FT8 armed), made when its owner admits it, under the owner's own lock.
- *Settle* changes the state without moving the generation: an app's exit, a disarm, keying
  ended, work finished (criterion 4's "nothing else moves it").
- Work in flight is counted by kind. A start is a move that adds one, and returns a release that
  settles it; a second release, or a second commit or abandon of one reservation, panics.
- *Read* never waits. With no reservation held it gives the generation and the state. With any
  held it says unresolved: no generation and no idle verdict, and any state it shows is
  diagnostic only. Between a file becoming visible (after `tx.Commit()`,
  `internal/qsoservice/submit.go:547-551`, or a configuration rename before its folder is synced,
  `internal/config/config.go:921-931`) and the tracker's commit, a reading is unresolved: it
  refuses to give a usable reading, and every resolved reading begun after the file was visible
  shows the move (question 7). With overlapping reservations, codex-404's two conditions hold
  together.
- A reservation never released keeps every reading unresolved: a missed release refuses
  backups, never passes one. Each mover's failure paths release it.
- *Order of the remaining steps* (question 8): the moves are connected (step 3) before the route
  is served (step 4), so the route never reports a resolved idle while a producer is unconnected.

Tests, in the package and under the race detector:
- A committed reservation: readings while it is held are unresolved; afterwards the generation
  is one more and the state carries the change, in the same answer.
- An abandoned one: unresolved while held; afterwards generation and state as before.
- The overlap (codex-402, codex-404): A reserves; B reserves and commits; a reading is unresolved,
  with no generation; A is abandoned; the next reading has moved once, for B, with B's state only.
- Two commits that overlap (codex-406): A reserves; B commits a change to another field; A then
  commits. The final reading shows both changes and two moves, so A cannot overwrite B with a
  state saved when it reserved.
- A move changes generation and state together; a settle changes the state alone; a second
  release, commit or abandon panics.
- A reader held after its load while a move and a settle complete: its snapshot is unchanged,
  and a fresh reading shows both (codex-405). A writer is not delayed by a reader so held.
- Coherence under load: goroutines reserve, commit, abandon, move and settle while others read.
  Every resolved answer's generation equals a count each move adds to the state, and generations
  never go back.

Cases for step 3, with offline fixtures (codex-405): a batch claim turns one reservation into
work for each claimed row, released one by one, with no idle gap and no move for a claim of no
rows (`internal/forwarding/worker/worker.go:224-250`); an evidence slot is covered without a gap
until it is written or counted as loss (`internal/evidence/service.go:579-583`); a failed key
attempt is covered from keying through the defensive unkey to confirmed idle or uncertainty
(`internal/bridge/tune.go:198-235`, `ft8tx.go:164-210`), paused after each path clears its active
flag, with both the direct confirmation and the entry into uncertainty; and a file-visible
change is paused between visibility and the tracker's commit, an independent observer sees the
file, a reading is unresolved, and after the commit a reading shows the new generation. Once a
change's file is visible, every way out records the move, never an abandon: a failure or panic
injected after visibility and before the tracker's commit leaves an independent reader unresolved
until the move is recorded, then shows the advance; this includes a configuration rename whose
folder sync then fails, which answers `DurabilityUncertain` with the new file already live
(`internal/config/config.go:921-931`; codex-407). For a configuration change that moves the
generation, a failed rename (the new file never live) moves nothing, and a successful rename
followed by a failed folder sync moves it once (codex-408).

**Step 3: the producers' order and the first** (approved 2026-12-28, "go with your recommendations";
claude-856 to claude-860, codex-408 to codex-411). Each group is connected and tested before the
next; the route is served only after the last (question 8).
1. App admission, with one tracker made once for the process, in `run()`, and handed to each
   build of the daemon and to the API. A first build's workers start before its promotion, which
   can fail and roll that build back for a second one; the run identifier is the process's, so
   one tracker keeps the generation from starting again within a run. No build that has served
   is rolled back: only adoption starts after HTTP, and its start does not fail (codex-412).
2. Configuration saves with no app admitted (with an app admitted too, since the Operator's ruling
   of 2026-12-29; criterion 4).
3. Logbooks, bindings and contacts changed with no app admitted (with an app admitted too, since
   the Operator's ruling of 2026-12-30; criterion 4), and upload rows left pending, the re-arms at
   start included. A binding can be saved and its call still fail
   (`internal/archive/bindings.go:379-382`).
4. Work in flight: upload claims, reconcile passes, adoption, archive creation or activation,
   default-logbook changes, first setup, logbook deletion.
5. Evidence with saved sync on.
6. Keying, uncertain TX and FT8 armed, last: they touch the FT8 TX invariants.

App admission: an admission takes its place once its retired, exited and stale checks pass, before
the scopes are stopped. It moves the generation once, with the app held, right after the new
holder is set; the scopes are then published and only then is the session's event sent, so a
failure in that event comes after the move. A failed exit-record read or a failed start abandons
it. A repeat, and a repair through `complete`, move nothing; a failed replacement leaves the
holder held. Only the held lifetime's exit clears "app held", without a move; a late exit of a
replaced app, answered 200 or 409, clears nothing. An archive switch that fails after a successful
close reopens the session for the holder with its event, as before, and moves nothing.

Configuration saves (group 2; plan approved 2026-12-29, subject to Codex's review, claude-875;
revised after codex-418 to codex-420, claude-876 to claude-879):
- **Where.** Every configuration write in the daemon passes through `config.Service`'s `Update`,
  `UpdateIfChanged` or `UpdateInMemoryThenPersist` (`internal/config/config.go:2479,2522,2569`).
  All three run under the config lock and end in one write, a temp file renamed over
  `config.json` (`:921`). Their callers are settings saves and first setup (`PUT /v1/config`
  always writes; `Update` has no no-op check), archive creation and activation, default-logbook
  changes, adoption and the repairs at start. The first-run seed and the start's own save come
  before `run()` makes the tracker (`cmd/smd/main.go:260-298`), before anything is served.
- **What moves.** A save moves the generation once when the exact bytes it writes differ from
  the file on disk, read under the config lock. A file that cannot be read counts as changed: a
  refused backup is the safe outcome, a passed one is not. Identical bytes reserve nothing, and
  the write goes ahead as today. With no tracker set, nothing is read or compared.
  `UpdateIfChanged`'s no-op return still writes nothing (`:2543`). Bytes, not the typed `Diff`,
  decide: a forced rewrite with no typed delta, a file left behind memory by a failed
  `UpdateInMemoryThenPersist`, and the write after a tombstone is confirmed from memory only
  (`:2610-2617`) all differ on disk alone. This holds whether or not an app is admitted
  (operator, 2026-12-29, as Claude recommended): while an app is held no reading is idle, and
  its admission moved the generation, so the verdict cannot differ. Moving only with no app
  admitted would need a conditional commit in the tracker.
- **When.** A save that changes the file reserves before the write and commits as soon as the
  rename returns, before the folder sync. A failure before the rename, or the rename's own error,
  abandons it, because the file never went live. A failed folder sync (`DurabilityUncertain`)
  comes after the commit, so the move counts once (codex-408).
- **A panic** is decided by how far the write got, not by reading the destination, which may
  have been unreadable from the start (codex-419):
  - before the rename is called, or after it returns an error, the change is abandoned, even if
    cleanup panics: the failed outcome is recorded before the temp file is removed;
  - after the rename returns successfully, the move is already committed, once;
  - inside the rename, the unique temp file decides. If it is still there, the rename did not
    consume it, and the change is abandoned. If it is gone, the file was replaced, and the move
    is committed. If it cannot be checked, the outcome is unknown, and the move is committed: a
    possible extra move, which refuses a backup at worst (accepted by the Operator 2026-12-29,
    as Claude and Codex recommended, claude-877). It is the one exception to criterion 3's "a
    change that does not happen moves nothing". The move does not make the replacement known:
    memory is left as it was.

  The original panic then continues. First, a known replacement (the rename returned
  successfully, or consumed its temp file) is published to memory under the config lock, in
  `Update` and `UpdateIfChanged`, as an ordinary return does (`config.go:2507,2552`). After
  HTTP recovers the panic (`internal/api/middleware.go:93-100`), a later save, which clones
  memory (`:2487,2531`), then builds on the file on disk, not on stale memory.
  `UpdateInMemoryThenPersist` sets memory first, as before. A tombstone is confirmed only by a
  durable write, never on a panic.
- **Wiring.** `Service.SetLiveState`, called in `registerLifecycle`
  (`cmd/smd/lifecycle_adapters.go:173`), which the daemon's build and the test builder both run,
  so a lifecycle test fails if the wiring goes. With none set nothing reports, so the CLI is
  unchanged. The test builder shares one tracker across the builds of one `startGenerations` call,
  as `run()` does, and makes a fresh one for a simulated restart. The write takes a callback run
  after the rename. The package's private file interface gains `ReadFile`.
- **Tests.**
  - In `internal/config`, with a tracker and the fake filesystem:
    - a changing save moves once, with an app held as well as without;
    - identical bytes, a no-op `UpdateIfChanged` and a rejected save move nothing;
    - a failed rename releases the reservation with no move;
    - a failed folder sync moves once, and paused inside the folder sync the move is already
      visible;
    - the order: before the reservation the reading is resolved at the old generation; paused
      before the rename, the file holds the old bytes and the reading is unresolved; paused after
      the rename and before the commit, it holds the new bytes and the reading is still
      unresolved;
    - the panics (codex-419):
      - with the file unreadable throughout, a panic in the temp file's sync leaves the original
        panic, a resolved reading and no move;
      - a real rename followed by a panic before the write returns moves once, and memory holds
        the new configuration;
      - a panic inside the rename before it renames leaves the temp file, and no move;
      - a panic inside the rename before it renames, with the temp file's `Stat` refused:
        the original panic, a resolved reading one generation higher, and disk and memory
        unchanged (codex-420);
      - a rename error whose cleanup removes the temp file and then panics: the cleanup's
        panic, a resolved reading with no move, and disk and memory unchanged (codex-420);
      - a panic in the folder sync leaves the count at one, and confirms no tombstone;
    - an identical rewrite, paused, leaves the reading resolved and unchanged;
    - the file apart from memory: a failed `UpdateInMemoryThenPersist` of B, with A on disk,
      leaves B in memory and no move; a forced `UpdateIfChanged` that changes the bytes but
      no typed field moves once, and the identical forced rewrite after it moves nothing; after a
      durable write confirms a tombstone, the next otherwise unchanged `Update` removes it from
      disk and moves once;
    - an unreadable file counts as changed.
  - In `cmd/smd`:
    - with no app admitted, a settings save moves the daemon's tracker, and the same save again
      moves nothing;
    - after a failed activation falls back, the failure record written between the two builds
      (`cmd/smd/main.go:1178`) shows in the surviving build's tracker.

**Build, step 2** (2026-12-28, claude-851): `internal/livestate`, the tracker as designed above,
with the tests listed and one more: a change whose state edit panics changes nothing, and a
commit that panics leaves its reservation held. In that test nothing outside the tracker has
changed, so its owner abandons it; a producer whose change is already visible must instead record
the move, exactly once (codex-408). Nothing in the daemon uses it yet; step 3 connects the moves.

**Build, step 3, group 1** (2026-12-28, claude-861): app admission, as approved above.
`run()` makes the one tracker. Each build registers it as `livestate` and hands it to the API by
`Server.SetLiveState`; with none set, nothing reports. The session's start step returns its
`operating_session.changed` for the caller to send: an admission sends it last; a repair, and an
archive switch that fails after a successful close, send it at once, as before. `internal/livestate` is added to the
API's frozen imports with its reason (ADR 0043). Tests: `internal/api/app_admission_livestate_test.go`
(the moves, the positions, the event's order, a failed event, the exits, the failed switch, and
each start step announced once) and `TestLifecycle_TheServerReportsToTheDaemonsLiveState`.

**Build, step 3, group 2** (2026-12-30, claude-880): configuration saves, as planned above.
`config.Service` takes the tracker by `SetLiveState`, and `registerLifecycle` sets it before each
build starts. The three persist methods write through `persistLocked`
(`internal/config/config_livestate.go`). It compares the bytes with the file on disk, reserves when
they differ, and commits from the durable write's progress as soon as the rename returns. A panic
is decided by that progress, and a known replacement is published to memory before the panic
continues. The package's private file interface gains `ReadFile`. Tests:
`internal/config/config_livestate_test.go` (LS1 to LS7),
`TestLifecycle_ASettingsSaveMovesTheDaemonsLiveState` and
`TestLifecycle_AFallbackKeepsOneLiveStateAcrossItsBuilds`. The test builder shares one tracker
across a `startGenerations` call, as `run()` does.
The commit's clean-room review found the comparison read the whole file under the lock. It now
reads at most one byte more than the save writes (`fileHolds`; LS8, which counts the real file's
reads; claude-883, claude-886).

Logbooks, bindings, contacts and upload rows (group 3; plan approved 2026-12-30 with the
Operator's rulings Q1 to Q3, subject to Codex's review, claude-888; revised after codex-426,
claude-889; Q4 and Q5 ruled the same day, claude-890; precision after codex-427, claude-891):
- *What moves:* a contact logged, edited or deleted; a logbook created or edited; a binding
  changed; an upload row left `pending`, new or re-armed, the re-arms at start included. Each
  moves once when its write commits. A write that changes nothing, or is rolled back, moves
  nothing.
- *App admitted (Q1):* these move whether or not an app is admitted, as configuration saves do.
  "Only with no app admitted" would race the app's exit, and with an app held a backup is
  refused anyway.
- *Errors (Q2):* a write abandons only when it is known not to have taken effect: its context was
  done before the call, its transaction never began, its rollback was confirmed, or it matched no
  row (no rows affected, or a `RETURNING` with none). Once an autocommit write or a commit has
  been attempted, any error counts as a move, a cancellation error included, as do an unreadable
  affected-row count and an unverified rollback (`internal/qsoservice/rollback.go`; codex-426).
  An unreadable count inside a transaction that is then verifiably rolled back abandons. The
  callers that now discard their rollback's result keep it for the tracker (`submit.go:543`,
  `logbook_destination.go:148,344,504`; codex-427).
- *Where:* `registerLifecycle` also calls `d.db.SetLiveState(d.live)`. `sqlite.Service` holds
  the tracker and offers one helper to reserve, then commit or abandon; with none set it does
  nothing. `qsoservice` asks its database for the reservation and needs no wiring of its own.
- *Contacts and upload rows (3a):* the seven `qsoservice` transactions (`submit.go:428`,
  `submit_batch.go:194` for each batch, `update.go:254`, `delete.go:52`, `enqueue.go:204` and
  `:324`, `stamp_sync.go:67`). Each reserves before `BeginTxContext` and commits right after
  `tx.Commit()` returns. A confirmed rollback abandons, an enqueue whose session join fails
  included (`submit.go:532-549`), and an unverified one moves. A no-op edit returns before its
  transaction (`update.go:245`), and an enqueue with nothing to insert opens none. Each
  non-empty committed import batch moves once; after a confirmed rollback the batch's
  reservation is abandoned before `importBatchFallback` replays its rows, each through its own
  submit (`submit_batch.go:203-239,271`; codex-426).
- *The email stamp (3a, codex-426):* `MarkSessionEmailedAtRevisionWithContext` edits contacts'
  `additional_data` in its own transaction (`internal/database/sqlite/session_email_mark.go:
  120-140`), from both email routes, with or without an operating session. It reserves for each
  marking attempt; a stamp of no rows (every target stale) moves nothing. Its later mirror
  enqueue (`stamp_sync.go:67`) is a separate transaction and moves again when it writes rows.
- *Logbooks, bindings and re-arms (3b):* `InsertLogbookWithContext` (the API, and the start-time
  repair at `cmd/smd/main.go:459`); `UpdateLogbookFieldsWithContext`;
  `UpsertLogbookDestinationsWithContext` on both its commit paths (`logbook_destination.go:
  336,348`), which moves even when its call then fails building the view;
  `SeedLogbookDestinationsWithContext` at start, where an inserted binding, a rename of queued
  rows, or only its marker moves (Q4), and an archive already seeded returns having written
  nothing (`logbook_destination.go:161-162`); `AllocateContestSerialWithContext` for a new
  draft (Q5); and the
  re-arms `ResetOrphanedUploadsWithContext` and `RearmAuthFailedUploadsForForwarderWithContext`
  at start (`lifecycle_adapters.go:853,913`) and `RearmFailedUploadsForForwarderWithContext`
  from the API. Zero rows re-armed moves nothing.
- *Not in group 3:* upload claims and their transient retries, adoption writes, an archive's
  creation (its logbook and seed), logbook deletion, default-logbook changes and first setup are
  group 4. A delivery with its ADIF stamp, which also edits the contact (`api_context.go:
  2482-2503`), is covered by its claim, held through the stamp hook (group 4; codex-426). A
  delivery, a failure mark, a discard of queued rows, sessions, operator events and the country
  and station caches do not move (criterion 4). The logbook UUID backfill in the archive's
  identity bootstrap at open (`archive_identity.go:112-139`) is identity maintenance.
- *Timestamps (Q4, ruled 2026-12-30):* a save that changes only `modified_at` moves: a logbook
  edit with unchanged fields, a binding upsert, a seed that writes only its marker
  (`api_context.go:2056-2075`, `logbook_destination.go:365-370`). The archive's bytes change,
  and a backup copies the archive. Codex had recommended no move (codex-426); the Operator took
  Claude's recommendation (claude-889).
- *Contest serials (Q5, ruled 2026-12-30):* allocating a serial for a new draft moves, in 3b
  (`AllocateContestSerialWithContext`, from `internal/api/handler_contest_serial.go:74`), since
  a backup without that ledger row could issue the serial again after a restore. A repeat
  request for the same draft only reads its serial (`contest_serial.go:34-39`) and moves
  nothing, though its transaction commits. The reservation is taken before the transaction; the
  callback reports whether its insert ran, and the change resolves once at the transaction's
  end. Tracking is opt-in at `durableTx`, which default-logbook changes (group 4,
  `archive_identity.go:375`) and sessions also reach (codex-427).
- *Order (Q3):* 3a, then 3b, each with its own commit.
- *Tests:* for each producer, the three barrier positions of criterion 4's tests (before the
  reservation; while reserved, when a reading is unresolved; once an independent reader sees the
  row). Cases that move nothing: a rolled-back enqueue, a re-arm of no rows, a no-op edit, a
  stamp of only stale targets, a write whose context was done before the call. Cases that move
  once: each committed import batch, a binding whose view then fails, the re-arms at start, an
  error from a commit, an email stamp with no mirror. An email stamp followed by a mirror enqueue
  moves twice, the stamp's revision checked by an independent reader before the enqueue. A
  confirmed rollback moves nothing; an unverified rollback after a write, and a failed commit
  after a write, each move once. An ordinary duplicate is filtered before the batch's
  transaction (`submit_batch.go:160-194`), so a UUID collision on another dedupe key forces the
  fallback, as `submit_batch_test.go:171-185` does: one batch of two good records, a duplicate
  and the collision stores two, counts one duplicate and one `uuid_conflict`, and moves twice,
  a resolved move of one seen between the two replays. An unchanged binding upsert moves once,
  an empty one not at all. Contest serials for drafts A, B, then A again move once, once and not
  at all, and A keeps its first serial. A seed that inserts, one that only
  renames, and one that writes only its marker are tested apart, each moving once; an archive
  already seeded moves nothing. A logbook edit with unchanged fields moves once. A new contest
  serial moves once; a repeat for the same draft moves nothing. In `cmd/smd`: a logbook created
  through the API with no app admitted moves once, and `d.db` shares the process's one tracker
  across a fallback's builds.

**Build, step 3, group 3a** (2026-12-30, claude-892): contacts, upload rows and the email stamp,
as planned above. `registerLifecycle` also hands the tracker to the build's log database
(`sqlite.Service.SetLiveState`). A write takes its place with `ReserveLive` before its
transaction begins and resolves it once (`internal/database/sqlite/live_write.go`). `CommitTx`
moves as soon as COMMIT returns, with or without an error, when the transaction wrote, and
abandons when it did not (a stamp of only stale targets). `RolledBack` abandons on a confirmed
rollback and moves on an unverified one. A deferred `End` abandons a write that never reached
COMMIT and moves one whose COMMIT panicked. `qsoservice.rollbackTx` takes the write and resolves
it from its own classification, so no call site passes the outcome; that also releases an import
batch's place before its per-record fallback. A test-only hook (`SetLiveHookForTest`) marks the
three positions. Every production insert, edit and delete of a contact, and every upload-row
insert, goes through the seven transactions (the callers of the `Tx` writers, read 2026-12-30).
Tests: `internal/database/sqlite/live_write_test.go` (LW1 to LW6: commits, the order, rollbacks
and panics, no tracker, the email stamp, a panic inside the driver's COMMIT);
`live_import_rollback_test.go` (an unverified rollback, before and after a write, and one whose
warning panics); `internal/qsoservice/livestate_test.go` (LQ1 each transaction in order, a
pending row's retry state reset included; LQ2 writes that change nothing, edit and delete
conflicts included; LQ3 the import fallback; LQ4 a context done before the transaction; LQ5 a
rolled-back enqueue, by its foreign-key error; LQ6 a stamp then its mirror enqueue);
`TestMembership_AFailedStepRollsBackTheContact` (a failed session join moves nothing, its retry
once); and `TestLifecycle_AContactLoggedMovesTheDaemonsLiveState`. Codex's review of the build
(codex-428) moved the unverified rollback's move ahead of its warning, so a log writer that
panics cannot lose it, and asked for the retry reset, the specific error and the two panics.

**Outcome:** a program of the operator's own user can ask the running daemon, without changing
anything, for what only the daemon knows about whether the station is quiet. From two answers alone
it can tell whether anything that would make the station not quiet began between them, even if it
was over by the second answer, and whether the daemon restarted between them.

**Nearest confusable outcome: a snapshot of the current state.** A route that answers only "idle
now" passes two idle readings with an upload queued and delivered between them, an app opened and
closed, or an FT8 arm that came and went (codex-367). So does a counter that is not published
together with the state it describes. Moved too late, a reading sees the change's effect in a file
beside the old counter. Moved too early, a first reading sees the new counter and still idle; the
work then shows, finishes, and a second reading sees the same counter and idle again (codex-394).

**What exists today** (read 2026-12-22 at `be4a799f`):
- **A run identifier:** `processInstance` (`internal/api/handler_version.go:17`), made once per
  process from the start time in nanoseconds. It is already published as `instance` in
  `GET /v1/version`, as `daemon_instance` in `GET /v1/app/lifetime` and as the
  `X-Sm-Daemon-Instance` header. The `/v1/version` entry in `api-endpoints.md` leaves `instance`
  out.
- **A counter to follow:** the app admission generation, moved under `appAdmission.mu` when an app
  lifetime is admitted (`internal/api/app_admission.go:310,350`), at one place. Reading, logging
  and settings are served with no app admitted (`app_admission.go:46-48`), so settings and
  logbooks can change while no app is.
- **Upload rows have no single place in Go.** Every insert is `sqlite.InsertQsoUploadTx`
  (`internal/database/sqlite/api_context.go:3345`, an upsert that re-arms a row to `pending`),
  inside the caller's transaction. Its callers are logging, editing and deleting (the FT8 logger
  included), the forwarder uploads route, the SM Cloud reconciler's repairs
  (`internal/forwarding/smcloud/reconcile.go:312,319`) and stamp sync (the worker's hook and the
  session email). Rows are also re-armed by update: the queue retry route, the worker's transient
  retry, and the reset at start, which runs before HTTP serves (`cmd/smd/lifecycle.go:105-122`;
  `lifecycle_adapters.go:846,906`). An enqueue for a row already `pending` resets its retry state
  (`api_context.go:3386-3398`). The worker claims rows in batches and, if cancelled, leaves the
  rest of a batch claimed (`internal/forwarding/worker/worker.go:224-250`). Its stamp hook runs
  after an upload commits and can queue another row (`worker.go:570-605`). Nothing counts
  transitions.
- **Logging that queues nothing:** a live submission takes the saved QSL defaults where it leaves
  them empty (`internal/api/handler_qso.go:261`, `internal/adif/adif.go:54`). A contact in a
  logbook with no enabled binding queues no row (`internal/qsoservice/submit.go:500-515`).
- **Keying:** tune and FT8 TX begin under the bridge's lock (`internal/bridge/tune.go:171`,
  `ft8tx.go:127`). `TxActive` leaves uncertain TX out on purpose (`service.go:930-942`);
  `TxUncertain` reports it (`txconfirm.go:639`). Uncertain TX is set at four places, one of them at
  connect with no keying (`txconfirm.go:671-681`). An FT8 arm has one path, `armTx`
  (`internal/ft8/servicetx.go:208`); `OperatingState` reports it (`operatingstate.go:43`). The arm
  outlives the app for the presence grace, which starts when the armed lifetime's last FT8 stream
  closes (`presence.go:83-93`); a confirmed app exit retires FT8 and clears the holder
  (`internal/api/operating_session.go:503-511,545-551`).
- **Work in flight:** `OperationInFlight` (`internal/archive/default_change.go:72`) names a
  default-logbook change, an activation or a logbook deletion. Creating or editing a logbook does
  not pass through it (`internal/api/handler_logbook.go:79,145`; deletion does, `:177`). Nothing
  reports an archive being created (`manager.go:152` holds the manager's lock throughout), an
  upload being sent (only the row's `in_progress`), a reconcile pass, or an SM Cloud adoption
  attempt. The hourly pass and `POST /v1/smcloud/reconcile` can overlap (`reconcile.go:45,234`;
  `internal/api/handler_smcloud.go:83-121`). Home's adopter starts after HTTP, checks at once and
  then hourly, and records its confirmation outside reconciliation (`cmd/smd/lifecycle.go:123-125`;
  `internal/forwarding/smcloud/adoption/adopter.go:127-142`). First setup's completing save
  writes the archive's default logbook before it saves the configuration
  (`internal/api/handler_config.go:950,1664`). A configuration save can commit and still answer
  500 (`handler_config.go:811-819`).
- **Evidence:** `GET /v1/evidence/status` reports the running sync value, false whenever the
  service is not running (`internal/evidence/service.go:628,644`). Decision 2 wants the saved
  setting. A saved `evidence.sync` on without the SM Cloud credentials fails validation
  (`internal/config/validate.go:489-500`). A slot can wait in memory before any row or loss
  exists (`service.go:550-584,1063-1068`). On a full queue, and on a panic before a slot is
  written, the pending count drops before the loss is recorded (`service.go:579-583,1030-1068`).
  Nothing reports an open loss interval (`service.go:1260`).
- **Access:** one credential, the operating credential, on the desktop app listener. Every route
  but `GET /v1/healthz` needs it (`internal/api/operating_client.go:113`; `api-endpoints.md`,
  Conventions).

**Criteria (accepted 2026-12-27):**
1. **One read-only route,** `GET /v1/station/live-state` (question 1), with the operating
   credential, documented in `api-endpoints.md` in the same change. Reading it changes nothing:
   no station file is written (the ordinary access log line aside), the generation does not move,
   no app lifetime is admitted or kept, and FT8 presence is not held. It answers with the app
   closed.
2. **A run identifier,** the one value that `/v1/version`, `/v1/app/lifetime` and
   `X-Sm-Daemon-Instance` already publish: the same in every answer from one run, generated
   independently at every start, even when two starts read the same clock (question 2).
3. **One coherent answer.** Each answer's generation and state describe one instant. A change's
   place in order is reserved before it is admitted, under the same guard as its move, and the move
   is published together with the change: in an answer's state, or in a file another reader can see.
   An answer racing a change shows the state before it with the old generation, or the state after
   it with the new one; an answer that overlaps a change not yet resolved waits for it, or gives no
   idle answer. Once another reader can see the change, an answer begun then shows the move, or is
   unresolved: it gives no generation and no idle verdict, a refusal to give a usable reading
   (question 7). So two answers with the same run identifier and generation mean that no change of
   criterion 4 began between them, even one that was over by the second answer. A published move is
   never taken back. Work begun counts even if it then fails, and a change counts by what was
   committed, not by the answer its caller got: a configuration save can commit and still answer
   500. A change that does not happen moves nothing: a write rolled back (an enqueue whose session
   join fails, `internal/qsoservice/submit.go:532-549`), a claim of no rows, a retry that re-arms no
   row, an arm while armed, uncertain TX set while already uncertain, or an archive creation that
   returns the one already made. One narrow exception was ruled on 2026-12-29: a configuration
   save whose rename panics with an outcome that cannot be known counts as a move (group 2). It
   was extended on 2026-12-30 to a database commit, or a write statement, that returns an error:
   whether it took effect cannot be known, so it counts as a move (group 3).
4. **What moves the generation:**
   - an app lifetime admitted;
   - an upload row left `pending` in any archive, new or re-armed, by any path above, the re-arms
     at start included (question 3);
   - tune or FT8 keying begun, uncertain TX going from not set to set (question 3), or FT8 armed;
   - work begun: each upload claimed for sending, counted alone from its claim until it is
     finished or abandoned, its stamp hook included when one runs; each reconcile pass, two
     overlapping passes counted apart; an SM Cloud adoption attempt, but not a check that finds
     nothing eligible; an archive created or activated; a default-logbook change; first setup's
     completing save, from before its first write; a logbook deleted;
   - with the saved `evidence.sync` on: a slot accepted for capture, shown until it is written or
     counted as loss (question 5); a new unsent and unquarantined row, a retention receipt or loss
     record, a synced profile reopened for retry, or a loss interval opened in memory;
   - a save that changes the saved configuration, whether or not an app is admitted (moved out
     of the next item by the Operator's ruling of 2026-12-29 on group 2, claude-875);
   - changes made with no app admitted (question 4), and with one admitted since the Operator's
     ruling of 2026-12-30 on group 3 (claude-888): a logbook created or edited, a binding
     changed, a save of either that changes only its `modified_at`, a binding seed that sets its
     marker (both by the ruling of 2026-12-30 on Q4, claude-890), or a contact logged, edited or
     deleted that queues nothing;
   - a contest serial allocated for a new draft, whether or not an app is admitted (added by the
     Operator's ruling of 2026-12-30 on group 3, claude-890).

   Nothing else moves it: a reading, a decode, an app's exit, the loss of its FT8 stream, FT8
   disarmed, an upload delivered, an offer timestamp, an acknowledgement, a quarantine alone, or
   evidence with sync off. It starts again at each run; the run identifier tells runs apart. A
   backup that overlaps the start of a reconcile pass or of an adoption attempt is rejected and
   must be taken again.
5. **The current state,** each item named: an app lifetime admitted or still held (after a failed
   replacement the holder still blocks, though the caller reads `current: false`); keying;
   uncertain TX; FT8 armed, the presence grace included; each kind of work in flight, with a count
   where two can overlap; the saved `evidence.sync`; slots accepted and not yet written or counted
   as loss, with no gap between the two; and a loss interval open in memory.
6. **Answering holds nothing the daemon's work waits on.** A slow or stalled reader, or one
   waiting on a change, does not delay or refuse keying or its stop, logging, uploads or evidence.
   That holds through the HTTP server's own limits, even with `server.max_concurrent_requests` at
   1, its smallest valid value (`internal/api/middleware.go:168-183`,
   `internal/config/validate.go:149-166`). A reader that gives up releases what it held at once,
   even while the change it waited on goes on. Live-state reads have their own allowance of 2 at
   once, apart from ordinary requests and event subscribers. A read beyond it is refused with
   `503 server_busy`, and no other request is affected (question 6).

**Tests:**
- For each change in criterion 4, three barrier positions. A read that answers while the change
  is held has shown that it ran. A read that waits is shown parked at its point of observation
  before the barrier is released (`testbarrier.Waiting`, which fails on an immediate answer,
  `internal/testbarrier/testbarrier.go:188-219`). Starting a goroutine alone does not show
  overlap.
  - Before the change's place is reserved: the answer shows the state and generation from before
    it. The station may already be busy: before a second reconcile pass begins, the first is
    still shown.
  - Reserved and not yet resolved: the answer waits, or at once declines to say idle. A waiting
    answer is collected only after the release.
  - Once an independent reader can see the change: a resolved answer shows the new generation; an
    unresolved one gives none (question 7).

  A rolled-back change is tested apart: it moves nothing, and no answer sees a move taken back.
  Every change must advance the generation, and only the state it touches is compared: with the
  worker held, a re-arm changes nothing in criterion 5, so its row is checked in the database by
  an independent reader. An upload row takes all three positions: before its place is reserved,
  reserved but before the commit, and once an independent reader sees the row. Include a
  `pending` row whose retry state another enqueue resets (`api_context.go:3386-3398`) and a retry
  that re-arms no row.
- Each change that does not happen (criterion 3) leaves the generation equal.
- An app's exit, the loss of the armed lifetime's last FT8 stream (the grace begins) and a disarm
  each leave the generation equal. Only the generation is compared, since the state changes. Exit
  and stream loss are tested apart.
- Two overlapping reconcile passes: the first ending leaves the second shown.
- A claim of two rows, the first finishing with no stamp hook and the rest abandoned on
  cancellation; and a stamp hook that panics. Each row is shown until it is finished or
  abandoned, and released then; a row left unsent still blocks through its archive. A delivery is
  tested apart from the stamp's enqueue (`worker.go:224-250,478-494,570-605`).
- With the saved sync on, each accepted slot is shown with no gap until it is written or counted
  as loss. Pause between the pending count's drop and the loss record, on a full queue and on a
  panic before the write; test a write failure; and a panic after the write records no second
  loss (`internal/evidence/service.go:573-584,1030-1068,1179-1193`). With sync off, evidence blocks
  nothing.
- The start of capture, with the saved sync on: the only producer is held just after its
  admission to the writer lane, before the slot is stamped and counted
  (`internal/lifecycle/supervisor.go:229-240`, `internal/evidence/service.go:550-571`; the
  existing test hook fires later). An answer begun there never says idle. If it waits, stamping is
  let finish and the slot held before its write; the next answer shows the slot and the
  generation moved. A refused admission moves nothing and shows nothing.
- The re-arms at start are tested below HTTP, since they run before the route serves.
- A restart gives a new run identifier, which agrees with the three existing surfaces. Two
  processes that read the same clock get different identifiers.
- A reading leaves the working folder's tree as it was, the access log aside, and leaves the app
  admission and FT8 presence as they were.
- With valid credentials, the saved `evidence.sync` on and capture off, sync is reported on
  (ADR 0105 test 3; codex-370 superseded codex-369's example).
- A stalled or waiting reader, through the HTTP server with `server.max_concurrent_requests` at
  1.
  - With the answer's response writer held, a contact submitted over HTTP that would otherwise
    succeed commits before the writer is released.
  - If the route waits on unresolved changes: while a read waits on a change that leaves a
    contact free to commit, a contact submitted over HTTP commits. The read is then cancelled.
    Before the change is resolved, the read's own allowance is reusable and no goroutine of it
    still waits, as `internal/api/session_membership_wait_test.go:516-538` asserts for an
    admission.
  - Filling the live-state reads' allowance refuses only further live-state reads and leaves
    ordinary requests their capacity (question 6). With both reads held, a third is refused with
    `503 server_busy` while a contact still commits and an event subscriber still connects. One
    read is then released: one replacement is admitted, and the next read is refused again. This
    catches a leaked place and a place released twice (codex-399; the two existing limits are
    separate, `internal/api/limits.go:19-32,59-92`).
  - Starting TX, stopping it, and the background work (uploads, evidence) are shown to go on, with
    offline fixtures.

  Load alone cannot show order or no delay.

**Questions for the operator (ruled 2026-12-22, each as Claude recommended; question 4 counts a
contact that queues nothing, which Codex left to the Operator):**
1. **The route's path.** Claude recommends `GET /v1/station/live-state`: it names what it reports,
   not its first user, since decision 2 expects the app may use it later (ADR 0105, "may grow").
   Codex supports it.
2. **The run identifier.** Claude and Codex recommend keeping the one shared identifier,
   `processInstance`, and making it random: "generated independently at every start, even with
   identical clock readings" (Codex's wording). Random generation makes reuse unlikely, and the
   test of two processes reading the same clock shows it does not hang on the clock alone. Its
   users treat it as an opaque string and compare it for equality
   (`desktop/src/admission.mjs:72-82`, `frontend/app/src/lib/api/restart.ts:56`,
   `frontend/app/src/lib/config/archives.svelte.ts:510`), so its form can change.
3. **Moves for a station already not quiet.** Re-arming a row that was not uploaded, and uncertain
   TX set at connect with no keying (which can itself end a quiet station), change a station that
   was already not quiet, or is no longer. Claude and Codex recommend counting each real
   transition: a retry that re-arms rows moves it, one that re-arms none does not; uncertain TX
   going from not set to set moves it, set again while set does not.
4. **Changes made with no app admitted.** Settings, logbooks and contacts are written with no app
   admitted (`app_admission.go:46-48`), so the app check does not catch them, and a backup copies
   `config.json` and each database at different moments. Codex recommends that creating or editing
   a logbook, changing a binding (`internal/archive/bindings.go:715-729`) and a save that changes
   the saved configuration also move the generation. Its example (codex-395, an inferred
   sequence): with no app admitted, `config.json` is copied holding QSL message A; a save sets B; a
   contact logged in a logbook with no binding takes B (`handler_qso.go:261`) and queues nothing;
   the archive is copied. The backup then holds a contact and a configuration that never existed
   together. Codex asks the Operator also to decide whether a contact written that queues nothing
   counts. Claude recommends counting all of these. ADR 0105 decision 2 would be amended to match
   what is ruled.
5. **Evidence waiting in memory.** Codex recommends, subject to this ruling, that a slot accepted
   for capture with the saved sync on moves the generation and shows as work until it is written
   or counted as loss, since a stalled writer could otherwise span both readings. Claude agrees.

**Question 6 (codex-398; ruled 2026-12-27 as Claude recommended, "go with your
recommendations"):**
6. **The live-state reads' own allowance.** The request limit refuses at once, without waiting
   (`internal/api/limits.go:56-66`, `middleware.go:168-183`). So with
   `server.max_concurrent_requests` at 1, a read holding the only slot makes a contact submitted
   meanwhile fail with `503 server_busy`, and no deadline on the read can rescue it. Codex
   recommends a separate bounded allowance for live-state reads, apart from ordinary requests and
   event subscribers; Claude agrees. Reads beyond it get `503 server_busy`, and other requests
   are unaffected. The number is the Operator's. Claude recommends 2, fixed in the code rather
   than a setting. A backup reads the route twice, one read after the other, so one backup needs
   one place, and the second place serves a backup started while another is still reading. A
   setting can follow if the app comes to read the route (ADR 0105, "may grow").

**Questions 7 and 8 (codex-405, step 2 design; ruled 2026-12-28, both as recommended, "go with
your recommendations"):**
7. **A reading in the moment after a file becomes visible.** Between a change's file becoming
   visible to another reader (a committed transaction, a renamed configuration) and the tracker
   recording its move, a reading cannot give the new generation without waiting. Criterion 3
   says an answer begun once the change is visible shows the move. Codex recommends, and Claude
   agrees, that an unresolved answer there counts as a refusal to give a usable reading: no
   generation, no idle verdict, any state shown diagnostic only; and every resolved answer begun
   after visibility includes the move. The backup treats unresolved as not quiet; how it retries
   is slice 3's question.
8. **The order of the remaining steps.** Claude recommends connecting the moves (step 3) before
   serving the route (step 4), so that the route never reports a resolved idle while a producer
   is not yet connected (codex-405).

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
