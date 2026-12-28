---
number: 0105
title: Back up the running station from a one-shot command, restore it offline under a lock
status: Accepted
date: 2026-12-18
---

# 0105 — Back up the running station from a one-shot command, restore it offline under a lock

**Accepted 2026-12-18 by the operator ("I accept"), from Claude's draft for W-0033. Its four
questions were ruled the same day, as recommended. It chooses how to meet W-0033's criteria 1 to
10, accepted 2026-12-17, and does not change them. The build begins in a later session, with
slice 1. Amended three times on 2026-12-19: the lock and the journal of decision 6 (Amendments,
below). Amended a fourth time on 2026-12-22, with rulings added on 2026-12-27 and 2026-12-28: the
route of decision 2.**

## Context

W-0033's criteria fix what a backup and a restore must do; the mechanism is open. These fixed points
shape it:

- **A backup is taken while `smd` runs** (criterion 2), and only when the station is quiet
  (criterion 3): the app closed, nothing keyed or armed, no work in flight, nothing queued in any
  archive, no unsent evidence with sync on, and each bound logbook matching SM Cloud. Some of this
  only the running daemon knows: TX state (`internal/bridge/service.go:930-942`), an FT8 arm within
  the presence grace (`internal/ft8/presence.go`) and a loss interval held in memory
  (`internal/evidence/service.go`).
- **A restore runs with `smd` stopped and relies on the files alone** (ruled 2026-12-17). Nothing
  enforces "stopped" today: `smd restore`, `smd import` and `smd provision` say the daemon must not
  run (`cmd/smd/restore.go:53`, `docs/install.md:324`), and none checks. An argument `smd` does not
  know starts a daemon (`cmd/smd/main.go:125-147`).
- **A restore is never left half done, and can be undone** (criterion 8), across the data
  directory and any external archive at its own path (criterion 6).
- **SM Cloud is compared at both ends, by whole record** (criteria 3 and 10, rulings (a), (b) and
  (f)). Its confirmed advances are recovered by a separate option of `smd restore` behind a startup
  guard (rulings (c), (d)).
- **What a backup holds, where, and how it is kept** are ruled (Q1, Q3, Q4, Q7): the default place
  is `~/sm-backup`, a completed backup is never removed by Station Manager, and a backup is plain
  and owner-only.
- **A program of the operator's own user can call the daemon's API** with the operating credential
  (`docs/v2-design/api-endpoints.md`, Conventions; `scripts/smd_client.py` does).

## Decision

1. **Two one-shot `smd` commands**, beside `import`, `restore` and `provision`: `smd backup` takes a
   backup and `smd restore-backup` restores one (ruled 2026-12-18, question 1). `smd restore` stays
   the SM Cloud restore.
2. **The backup command copies; the daemon only answers.** The daemon gains one read-only route
   reporting what only it knows:
   - an identifier for this run of the daemon, new at each start;
   - a station generation: a counter that moves on every change that makes the station not quiet,
     and on no other. That is an app admitted, an upload row queued in any archive, keying or an
     FT8 arm, work beginning, an archive or default-logbook change, and, while evidence sync is
     on, an evidence row written or a loss interval opened. Evidence with sync off does not move
     it, since ruling (e) does not let it block (codex-368). Evidence sync cannot be turned on in a
     running daemon (below), so the generation has no sync transition (corrected 2026-12-19,
     codex-370).
     The generation moves before the change is admitted, under the same lock, so a reading taken
     after the change, or after the change reaches a file, sees it moved (refined, and the list
     widened, by the fourth amendment, below);
   - the current state: whether an app lifetime is admitted; keying, uncertain TX and an FT8 arm;
     work in flight (an upload being sent, a reconcile pass, an archive being created or
     activated, a default-logbook change); whether evidence sync is on; and whether a loss
     interval is open in memory, which blocks only while sync is on.

   "Sync on" here and in decision 3 means the saved setting, `evidence.sync`, not a running sync
   worker. The daemon goes on without evidence when its store fails to open or start
   (`cmd/smd/lifecycle_adapters.go:570-585`). It starts no evidence worker while capture is off
   (`internal/evidence/service.go:387-390`). A stopped worker therefore does not show that the
   Operator turned sync off (codex-369).

   The setting is file-only (`docs/v2-design/config.md:416-417`):
   - the configuration save carries no evidence field (`internal/api/handler_config.go`);
   - the daemon keeps the copy it read at start (`internal/config/config.go:2416-2420`);
   - the file is not edited while the daemon runs (`config.md:19-21`).

   It changes only across a restart, and the run identifier catches a restart.

   Corrected 2026-12-19 (codex-370): this paragraph said the daemon sees a saved change at once,
   which is not so for this setting.

   The command reads it before and after the copy. It rejects the copy if any condition fails, or
   if the run identifier or the generation differs between the readings. Two idle readings are not
   enough on their own: the SM Cloud reconciler queues repairs in the background
   (`internal/forwarding/smcloud/reconcile.go:29-31`), so a row can be queued and delivered between
   them, after its archive was copied (codex-367). A daemon restarted between the readings is
   caught by the identifier. A backup that stalls holds nothing the daemon waits on, and the
   daemon's work goes on (criterion 3).
3. **Each database is copied with `VACUUM INTO`** from the command's own connection, then checked
   with `PRAGMA integrity_check` (criterion 2). The queue and evidence conditions are checked in the
   copies themselves, so what is checked is exactly what is kept. Quarantined evidence and evidence
   with sync off, by the setting in the copied `config.json`, are kept in the copy and counted
   separately in the backup's report (ruling (e)).
   `config.json` is read whole (the daemon replaces it by rename, `internal/config/config.go:921`),
   and its selection checked as settled.
4. **One comparator for SM Cloud, used by both commands.** It walks the union of identities: every
   contact in the backup and every contact in each binding's scoped export, tombstones included,
   so a contact on one side only is found. Provisioning's `checkRoundTrip` walks the export alone
   (`internal/archive/provision.go:467`), so its whole-record equality is reused and its walk is not
   (codex-367). At a backup any difference refuses (ruling (f)). At a restore differences are
   classified and handled as ruled ((a), (b)), and the comparison is made again after the operator
   confirms and before any file is replaced; a changed result is confirmed again.
5. **A backup is one file**: a compressed tar written with the standard library (`archive/tar`,
   `compress/gzip`; no new dependency). Its first entry is a manifest:
   - the build and the time;
   - the config and schema versions;
   - the archive catalogue, with original paths;
   - each file's size and SHA-256;
   - the SM Cloud comparison's summary.

   It is built under a temporary name in the destination directory, read back and checked, and only
   then given its final name, in a way that cannot replace an existing file: a plain rename onto a
   name in use would (criterion 4). A failed attempt removes its own temporary files.
   It is owner-only (0600, in a 0700 directory) and plain (criterion 5).
6. **`smd` holds an exclusive lock on a file in the data directory for its whole run** (`flock`, as
   `internal/desktopid` already does for its creation lock). The restore takes the same lock without
   waiting. If it cannot, it refuses and names `smctl stop`. It holds the lock for the whole
   restore, so no other writer can start, and the kernel releases the lock if a process dies. The
   other offline commands take it too. Every command that takes the lock, `smd` included, then reads
   the restore journal of decision 7, and refuses while one exists except for what that journal's
   phase allows. A crash releases the lock but not the journal (codex-367).
7. **A restore is staged, journalled and switched.**
   - It extracts and checks the backup into a staging directory on each filesystem involved: the
     data directory's and each external archive's.
   - It compares the backup with SM Cloud (criterion 10).
   - Before the first move, it writes the journal: a file in the data directory, flushed to disk,
     naming every move it will make on every filesystem. It then moves the current files aside as
     the undo copy and the staged files in, recording each move before and after it is made.
   - The journal's phases, and what may run in each:
     - **staged** (nothing moved): finishing the restore, or abandoning it, which removes the
       staging;
     - **switching** (some files moved): only `smd restore-backup`, finishing or undoing. A crash on
       either side of a move is resolved by looking at both paths the journal names for it;
     - **awaiting recovery** (the backup's files in place, SM Cloud's confirmed advances not yet
       recovered): only the recovery option of `smd restore` (ruling (c)), or undo;
     - **done**: the journal is removed once the station is verified, or once an undo is complete.
   - While a journal exists, `smd` refuses to start, naming the command that clears it
     (criterion 8). This is the startup guard of ruling (d).
   - The undo copy is kept, like a backup, until the operator removes it.
   - An external archive whose path does not exist on the new install is restored into the
     managed directory, the catalogue entry is changed to match, and the restore reports it (ruled
     2026-12-18, question 3).

## Alternatives considered

### Where the copy is made

- **The daemon makes the whole backup**: one API call starts it and another reports on it. Its
  strength is that one process owns the handles, the live checks and the copy, and could hold a
  short fence over all three. Not recommended:
  - a backup copies about 100 MB, checks it and reads each bound logbook from SM Cloud, and nothing
    keeps that within the HTTP write timeout of 30 seconds (`internal/config/defaults.go:48`; not
    measured), so it would become a background job with its own state, cancellation and API;
  - a failure in backup code would happen inside the process that drives the rig.

  The before-and-after reading of decision 2 gives the same guarantee without a fence.
- **The command alone, reading files without asking the daemon.** Rejected: files cannot show
  keying, an FT8 arm or a loss interval held in memory (criterion 3).
- **Stopping `smd` for a backup too, and copying stopped files.** It is the simplest copy, but
  criterion 2 requires a backup taken while the daemon runs.

### How a database is copied

- **SQLite's online backup API** gives the same result. `VACUUM INTO` is preferred because it is
  already used here (`internal/database/sqlite/bootstrap.go:67`) and writes a compacted file. The
  backup API is the fallback (Consequences).
- **A file copy of a live WAL database** is rejected by criterion 2 and `docs/install.md`.

### The backup's form

- **A directory with a manifest** is easier to inspect, and one file can be taken from it. But it is
  many files to copy off or remove, and a directory left half removed still looks like a backup. The
  operator's own practice is one tarball per backup (`~/sm-backup`, read 2026-12-17), and the
  operator's reason for the Q3 ruling speaks of removing all but the last "backup file". This is
  question 2.

### Detecting a running daemon

- **The service manager's state** (`systemctl --user is-active`) misses a daemon started by hand.
  Any argument `smd` does not know starts one (`cmd/smd/main.go:140-143`).
- **Probing `GET /v1/healthz`** misses a daemon on another port or one still starting, and keeps no
  other writer out.

The lock covers both cases and keeps writers out for the whole restore.

### How a restore is made whole

- **Copying over the current files in place** is rejected: an interruption leaves a mixture
  (criterion 8).
- **Restoring into a new data directory and switching to it** has nothing to switch: the data
  directory is fixed (`utils.WorkingDir()`), and external archives live at their own paths.

## Consequences

- **A second `smd` on the same data directory refuses to start**, because of the lock. This is new;
  today two can run on the same data.
- **`smd restore`, `smd import` and `smd provision` refuse while the daemon runs**, enforcing what
  they now only document.
- **One new read-only API route**, documented in `api-endpoints.md` when it is built.
- **Room during a backup:** the destination needs room for the database copies and for the file
  while it is built. During a restore, each filesystem involved needs room for the staging copy and
  the undo copy, as ruled (criterion 3).
- **A long read during the copy:** `VACUUM INTO` holds a read transaction on each database while it
  copies, and the daemon's WAL can grow until it ends. This is inferred, not measured.
- **`VACUUM INTO` from a read-only connection is not verified** to work beside the running daemon.
  The first backup slice's tests settle it, with the backup API as the fallback.
- **Evidence written with the app closed and sync on rejects any backup it overlaps**, since each
  such row moves the generation; with sync off it does not. Only if capture went on, slot after
  slot, with the app closed and sync on would every backup that outlasts a slot be rejected
  (codex-368 corrected the first wording, "would block every backup"). One reading suggests
  capture stops: on 2026-12-17 the last captured slot was 08:43:15 CAT, just after FT8 was
  disarmed at 08:42:25, and none followed up to the check at 12:53, when the app was closed
  (W-0033, the station check). When the app closed was not recorded. That is one observation, not
  a guarantee; the first backup slice's tests settle it.
- **A crash loop under the service manager:** while a restore's journal exists, a restart of `smd`
  fails at once, and `smctl start` reports a failed start (`scripts/smctl.sh:100`). The refusal
  names the command that clears it.

## Build order

Each slice is tested first, and each is the operator's to direct.

1. The data-directory lock, in `smd` and the offline commands.
2. The read-only route for the daemon's live state.
3. The backup command: copies, checks, the SM Cloud comparison, the manifest and file, the
   self-check, and clean-up.
4. The restore command: staging, the comparison, the undo copy, the journal and its phases,
   finishing and undoing, and the startup guard. Until slice 5 is built, it refuses a restore that
   would need a recovery (a verified SM Cloud advance), so that every journal it can write can be
   cleared by finishing or undoing (codex-367).
5. The recovery option of `smd restore` for SM Cloud's confirmed advances (ruling (c)).

## What the tests must show

Each criterion's observable requirement is a test of the slice that builds it (codex-367).

1. **Complete:** every file of the ruled inventory is in the backup; an unreadable catalogued
   archive or any other omission refuses the backup, naming it.
2. **Consistent:** each copy passes `integrity_check`; a pending archive activation or
   default-logbook change refuses.
3. **Quiet:** each blocker refuses, named with what clears it. An upload queued and delivered
   between the two readings rejects the copy, and so does a daemon restarted between them. A
   stalled backup leaves the daemon working. The two evidence cases of criterion 3 are tested with
   sync on. With the app closed and every other gate clear: an unsent, unquarantined evidence row
   written with sync on between the readings rejects the copy, even if it was sent before the
   second reading; with sync off, such a write, or an open loss interval, lets the backup go
   ahead; and quarantined evidence is reported separately (codex-368).

   Eligibility is tested as logic on the copy. With the copied `config.json` saying sync on:
   - a copy holding no unsent, unquarantined evidence and no open interval is eligible;
   - a copy holding such evidence is not.

   Sync on with no worker running still counts as sync on. With valid credentials, capture off and
   existing unsent, unquarantined evidence, the backup is refused (codex-370; this corrects the
   codex-369 test line, which assumed sync could be turned on between the readings).
4. **Checked and whole:** the file is read back before it is published; an interrupted backup
   leaves nothing that looks finished; an existing backup is never replaced or removed.
5. **Private:** the staging and the file are owner-only from creation, and the command says that
   the backup holds credentials.
6. **Restores to a working station:** after the first start, the archive UUIDs, the active archive,
   the default logbook and the logbook identities match, including an external archive moved into
   the managed directory.
7. **Refuses what it cannot restore:** a backup from a newer build, or one that fails its check, is
   refused before anything is replaced.
8. **Never half done:** a crash on either side of each move, on each filesystem, ends in one whole
   station, finished or undone. While a journal exists, `smd` and every offline command refuse,
   except for what its phase allows.
9. **Says what it cannot bring back:** the report gives the cutoff, and separates the contacts it
   checked against SM Cloud from the uploads it cannot know about.
10. **Compares first:** a backup-only contact, a cloud-only contact, a newer version on either side
    and a conflict at an equal version are each found; a cloud advance that changes after the
    operator confirms is confirmed again.

A feasibility test, offline: `VACUUM INTO` from the command's own connection beside a running
writer (Consequences).

## Questions for the operator (ruled 2026-12-18)

The operator: "go with your recommendations, smd backup and smd restore-backup".

1. **The commands' names.** `smd restore` is taken. Claude suggests `smd backup` and
   `smd restore-backup`; another pair is `smd station-backup` and `smd station-restore`.
2. **One file or a directory.** Claude recommends one compressed file.
3. **An external archive whose path does not exist on the new install.** Criterion 6 requires it to
   be covered. Either restore it into the managed directory and record the change in the catalogue,
   reported (Claude's recommendation), or refuse until the operator names a path.
4. **The lock's side effect**: a second daemon on the same data directory refuses to start. Claude
   recommends it.

Ruled: (1) `smd backup` and `smd restore-backup`; (2) one compressed file; (3) into the managed
directory, with the catalogue changed and the change reported; (4) a second daemon refuses to start.

## Amendment (2026-12-19) — a two-step lock, read-only modes exempt, the journal's place

The operator ruled W-0033's five slice-1 questions on 2026-12-19, as Claude recommended ("go with
your recommendations, keep the ADR correction"). Codex supported questions 1 and 3 (codex-370).
This amends decisions 6 and 7, test 8 and the crash-loop consequence. The slice's criteria are in
W-0033, "Slice 1: the data-folder lock". The operator kept the same day's correction to decision 2
and test 3 (evidence sync is file-only).

- **The lock in two steps** (decision 6).
  - Every lock taker first locks the folder that holds `config.json`, before it reads or seeds
    that file.
  - When `config.json` names a `data_dir` in another folder, the taker locks that folder too. It
    does so before any write, log, database or service contact.
  - A folder reached by two paths is locked once.
  - The lock does not wait (`LOCK_NB`).
  - Two data folders that name the same external archive are not guarded.
- **Read-only modes take no lock** (decision 6). These are `smd config-check`, which the update
  procedure runs beside the old daemon, `smd import --dry-run`, `smd provision --list` and `smd
  provision --dry-run`. `smd restore --dry-run` takes the lock.
- **The journal check** (decision 6, test 8). Every lock taker refuses while a restore journal
  exists, except for what its phase allows. So do the read-only modes that read station state:
  all of them but `import --dry-run`. The check is built with slice 4, where the journal arrives.
- **Where the journal is kept.** It must be found without reading `config.json`, because a crash
  can leave `config.json` moved aside. A writer must then find the guard before a first-run seed,
  even when the data folder is redirected.

  Decision 7 put the journal in the data directory. Claude's reading of this ruling is that it is
  kept instead in the folder that holds `config.json`, beside that folder's lock. Slice 4's tests
  settle this. (Corrected by the second amendment, below: the guard is found from both folders.)
- **No retry under the service** (the crash-loop consequence). A lock refusal has its own exit
  code, for "in use" and for an unsafe lock file alike, and `packaging/smd.service` names that
  code in `RestartPreventExitStatus`. The planned exit 3 is unchanged.

  The unit stops in `failed` at once, and `smctl start` reports that the station is in use. How
  the journal refusal is reported is settled with slice 4. (Refined by the second amendment,
  below: two codes.)
- **The words.** For a station in use, Codex's wording (codex-370): `<command>: station folder
  <folder> is in use. Wait for the other command to finish, or stop the daemon (smctl stop for the
  service), then retry. No station data changed.` An unsafe lock file has its own message, which
  names the file and says it was left unchanged.

## Amendment (2026-12-19, second) — lock files, two refusal codes, the guard in both folders

The operator ruled W-0033's slice-1 questions 6 to 10 on 2026-12-19, as recommended ("go with
your recommendations"). Codex recommended questions 6, 8, 9 and 10 (codex-371, codex-373) and
supported Claude's recommendation on question 7 (codex-373); Claude supported Codex's. This
corrects the first amendment's journal place, refines its refusal code, and grants one exception
to ADR 0088's ruling A. The criteria are in W-0033, "Slice 1: the data-folder lock".

- **Lock files** (question 6). A lock file may be newly created at its exact path, in a folder the
  command actually locked, empty and 0600. This is the one exception to ruling A (ADR 0088,
  2026-10-14) on what "untouched" permits. It applies wherever a lock taker that is refused, or a
  `restore --dry-run`, says it changed nothing. Every entry that existed before, a lock file
  included, stays under strict comparison. The read-only modes take no lock and create none.
- **Two refusal codes** (question 7; refines "No retry under the service"). "In use" and an
  unsafe lock file each have their own exit code, and `packaging/smd.service` names both in
  `RestartPreventExitStatus`.

  `smctl start` reads the code from `ExecMainStatus` only when the failure belongs to this start
  and `Result` is `exit-code`, since those properties can describe an earlier run
  (`org.freedesktop.systemd1(5)`). It reports "in use" for the first code. For the second, it
  says the lock file cannot be used and points to `journalctl --user -u smd`. Anything else keeps
  today's message.
- **The guard is found from both folders** (question 8; corrects Claude's reading of "Where the
  journal is kept"). A restore's guard is found beside `config.json` before a seed, and in the
  data folder before any use. One example is one authoritative journal plus a lasting marker in
  the data folder. So a second `config.json` that names the same data folder also refuses.

  A read-only mode that reads station state must not report from half-replaced files. An example
  is a restore that starts while `provision --dry-run` waits for SM Cloud; that mode must refuse,
  so a check at its start alone is not enough. This is built and tested in slice 4.
- **Only the daemon seeds `config.json`** (question 9). A real `smd import` and both `smd restore`
  modes refuse a missing `config.json`. They name its path and create nothing, apart from a lock
  file in a folder that already exists. Today they seed one through `loadConfig`
  (`cmd/smd/import.go:105`, `cmd/smd/restore.go:88`). `smd import --dry-run` still parses a file
  with no station.
- **A real import locks first** (question 10). A real `smd import` takes both locks before it
  reads the ADIF file, so a busy station refuses at once. `smd import --dry-run` takes no lock
  and keeps today's order.

## Amendment (2026-12-19, third) — an absent data folder, creating the lock file

The operator ruled W-0033's slice-1 questions 11 and 12 on 2026-12-19 ("go with your
recommendations"). Question 11 is as Codex recommended, which Claude supported (codex-374). Question
12 is as Claude recommended, not Codex's alternative (claude-795).

- **An absent data folder** (question 11). When `config.json` names a `data_dir` that does not
  exist, the daemon creates it and locks it before any station write. An offline lock taker
  refuses, naming the folder, and leaves it absent. A real import leaves its ADIF file unopened.
  Today a run can create the folder (`internal/config/config.go:2620-2632`).
- **Creating the lock file** (question 12). The lock file is opened, created if missing, and then
  locked, in two steps, as `desktopid` does (`internal/desktopid/desktopid.go:381-397`), but
  without waiting (`LOCK_NB`).

  Two first uses at once end with one lock file, held by the winner, and the loser refuses. Codex's
  alternative was that no other process could win between creation and locking (codex-374). It
  was not chosen. Claude's example of one way to do that was to create the file already locked
  and link it into place. Attribution corrected the same day (codex-375): an earlier wording
  credited that example to Codex.
  The second amendment's "a folder the command actually locked" means a folder a lock taker locked
  in that run.
- **No process removes or replaces a lock file**, not even its holder on exit. Otherwise one
  process could still hold the old file while another creates and locks a new one.
- **A lock file a restrictive umask leaves unusable** (ruled later the same day, "go with your
  recommendations", as Claude read criterion 7; codex-375). In the absence of a default ACL, a
  created file's mode is "(mode & ~umask)" (`open(2)`, `umask(2)`), so a umask such as 0200 makes
  a new lock file 0400. It is refused as an unsafe lock file and left unchanged, and the operator
  removes it. Its creator does not correct the mode: a second process could see the wrong mode
  before it was set and refuse wrongly.

  A later run that cannot open the file for writing (`EACCES`) gets the same refusal. The file
  stays at its exact path, empty and 0400, though no one locked the folder. So does a new 0600
  file after a lock call that fails as `ENOLCK` (W-0033 criterion 6). Apart from a kill between
  creating and locking (question 12), these are the only cases where a new lock file stays in a
  folder no one locked (codex-376).

## Amendment (2026-12-22, fourth) — the live-state route

The operator ruled W-0033's slice-2 questions 1 to 5 on 2026-12-22 ("go with your
recommendations"), each as Claude recommended. Codex supported questions 1, 2, 3 and 5 and
recommended most of question 4 (codex-394, codex-395). W-0033's slice 2 section holds the full
criteria, which were not yet accepted then; the operator accepted them on 2026-12-27.

- **The route** (question 1) is `GET /v1/station/live-state`, with the operating credential.
- **The run identifier** (question 2) stays the one value the daemon already publishes
  (`processInstance`, `internal/api/handler_version.go:17`). It is generated independently at
  every start, even with identical clock readings. Today it is made from the start time.
- **Only real transitions move the generation** (question 3). A retry that re-arms rows moves it,
  and one that re-arms none does not. Uncertain TX going from not set to set moves it, even at
  connect with no keying, and setting it again while set does not.
- **Changes made with no app admitted** (question 4) also move it: a logbook created or edited, a
  binding changed, a save that changes the saved configuration, and a contact logged, edited or
  deleted that queues nothing. Settings, logbooks and contacts are served with no app admitted
  (`internal/api/app_admission.go:46-48`), and a backup copies `config.json` and each database at
  different moments. Without these, a backup could hold a contact and a configuration that never
  existed together (codex-395's example: a contact taking a QSL message saved after the
  configuration was copied).
- **Evidence waiting in memory** (question 5): with the saved sync on, a slot accepted for capture
  moves the generation and counts as work until it is written or counted as loss.
- **When the move is made** (codex-394, codex-395). Decision 2's "moves before the change is
  admitted" is refined. A change's place in order is reserved before it is admitted, under the
  same guard, and its move is published together with it. A change that does not happen, such as
  a write rolled back, moves nothing. A reading that overlaps a change not yet resolved waits for
  it or gives no idle answer. A published move is never taken back, and work begun counts even if
  it then fails.
- **The reads' own allowance** (question 6, ruled 2026-12-27, "go with your recommendations", as
  Claude recommended; codex-398). Live-state reads have their own allowance of 2 at once, fixed in
  the code, apart from ordinary requests and event subscribers. A read beyond it is refused with
  `503 server_busy`, and no other request is affected. The general request limit refuses at once
  without waiting (`internal/api/limits.go:56-66`). With `server.max_concurrent_requests` at 1, a
  stalled read holding the only slot would otherwise refuse a contact, and no deadline on the read
  could rescue it. A backup reads the route twice, one read after the other, so 2 serves one
  backup and another started meanwhile.
- **An unresolved reading, and the order of the build** (questions 7 and 8, ruled 2026-12-28, "go
  with your recommendations", as Codex and Claude recommended; codex-405, codex-406). A reading
  never waits. While any change's place is reserved it is unresolved: it gives no generation and
  no idle verdict, and so it cannot qualify either end of a backup. That includes the moment
  after a change's file is visible to another reader (a committed transaction, a renamed
  configuration) and before the move is recorded; every resolved reading begun after the file was
  visible shows the move. Readers take no lock the daemon's writers take: each change publishes
  a fresh, immutable reading. The parts of the daemon that move the generation are connected
  before the route is served, so the route never reports a resolved idle while one is not.

## Triggers to revisit

- If a backup must be taken from the app (Q2's "the app later"), the route of decision 2 may grow
  into a job the daemon runs.
- If `VACUUM INTO` proves unusable beside the running daemon, the backup API replaces it.
- If scheduled backups arrive (Q3), a timer runs the same command.

## References

- [`W-0033`](../work/W-0033-station-backup-and-restore.md): the criteria, rulings and discussion.
- ADR 0040 and ADR 0052 (SM Cloud as the log's backup), ADR 0071 (QSO archives), ADR 0088 (SM
  Cloud identity on scoped paths), ADR 0102 and ADR 0103 (the operating credential and the app
  listener).
- `docs/install.md`: the manual backup, and *There is no rollback to an older build*.
