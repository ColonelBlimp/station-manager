# W-0033 — Station backup and restore

**Status:** Opened 2026-12-17 on the operator's direction ("yes, draft the backup and restore
criteria"), third in the backlog's functional order. It promotes inbox triage item 4 (the
backup / restore / rebuild path; W-0014's parked "DB backup/restore/integrity UI"). The outcome
and criteria below are Claude's draft, **not ruled**; the decisions they need are listed for the
operator. No code.
**Outcome (draft):** the operator can take a backup of the whole station at any time, without
stopping the daemon or interrupting operating, and can restore it, on this computer or on a new
install, so that Station Manager starts with every logbook, contact, setting, credential,
destination binding, archive and pending upload it held when the backup was taken. A restore
says plainly what it cannot bring back.

**Nearest confusable outcomes:**
1. **The SM Cloud copy.** `smd restore` and `smd provision` bring back QSO data only, and only
   for logbooks whose contacts were sent to SM Cloud. They are not a station backup (inbox,
   2026-11-06; `install.md`).
2. **A copy that looks complete and is not.** A live `cp` of a WAL database, or a copy that
   leaves out `config.json` or an archive outside `db/station-manager.db` (`install.md`, the
   full-station-backup paragraph).
3. **A restore that works but sends again.** A queue restored as it stood at the backup offers
   again every upload that went out after it.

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
| `config.json` (7.6 KB, 0600) | settings, rigs, lookups, every forwarder credential including the SM Cloud token, the archive catalogue (`qso_archives`), `default_logbook_id` | the station's whole setup | nowhere |
| QSO archives: `db/station-manager.db` (24 MB, the pre-archive file adopted in place: `legacy` in `config.md`'s terms, inferred; the catalogue was not read), `db/qso-archives/<id>.db` (`managed`; one on the station), and any `external` file at its own path | logbooks, contacts, `qso_history`, the upload queue (`qso_upload`), destination bindings, `operator_event`, operating sessions, contest serials, `archive_metadata` | real data loss (the invariants' "authoritative" category) | SM Cloud: the contacts, with tombstones, of logbooks sent there only |
| `db/evidence.db` (73 MB; capped at 500 MiB, the default) | FT8 observations, coverage, loss intervals, antenna profiles, retention receipts | the station's own reception record | rows synced to SM Cloud when `evidence.sync` is on; no read endpoint |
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
that is 0755, so any local account can read it. It dates from 2026-08-10; whether it holds
credentials was not checked (it was not opened). `config.json` itself is 0600, and `db/` is 0700.
What to do with it is the operator's; nothing was changed.

## Acceptance criteria (drafted; not ruled; the mechanism is not chosen)

1. **Complete.** A backup holds everything the operator rules in (Q1). It holds every archive in
   the catalogue wherever it lives, and records when it was taken and by which build. A catalogued
   archive that cannot be read fails the backup, naming it; there is no silent partial backup.
2. **Consistent while running.** Taken while the daemon runs, including during an FT8 run that is
   logging contacts, each database in the backup is a consistent copy that passes SQLite's
   integrity check. It is never a live file copy.
3. **Never in the way.** Taking a backup does not delay or fail the logging of a contact, change
   FT8 transmit timing, or stop forwarding. Load-bearing, like "enrichment never blocks logging".
4. **Checked and whole.** A backup checks itself before it is reported done. A failed or
   interrupted backup leaves nothing that looks like a finished backup. The operator is told where
   the backup is and how large it is.
5. **Private.** A backup holds credentials. It is written owner-only (file 0600, directory
   0700), says that it holds credentials, and is never sent anywhere by Station Manager.
6. **Restores to a working station.** Restored on this computer or on a new install, with the
   same build or a newer one, the station starts with the same logbooks and contact counts,
   settings, credentials, destination bindings, archives (the same one active) and pending
   uploads as at the backup. A newer build brings an older backup's files up to its own schema
   and config version, as at any upgrade.
7. **Refuses what it cannot restore, before changing anything.** A backup from a newer build, or
   one that fails its check, is refused with the reason, and the station is left as it was.
8. **A restore can be undone.** Before a restore replaces the station's files, the current ones
   are kept, so a restore of the wrong backup can be reversed.
9. **Says what it cannot bring back.** The restore names what happened after the backup and is
   not in it: contacts logged since (SM Cloud may hold them for bound logbooks), and uploads sent
   since (Q5).

## Questions for the operator (not decided here)

1. **What is in a backup?** Required: `config.json` and every QSO archive. To rule: `evidence.db`
   (73 MB now, up to 500 MiB), `reference.db` (a refillable cache), and whether exports, logs or
   the desktop profile are wanted. Claude's recommendation: `config.json`, every archive,
   `evidence.db` and `reference.db`; leave out the logs, exports, summaries, the desktop identity
   and credential (a start makes new ones), and the desktop profile (preferences that come back
   with use).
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
   verified, and needs checking before this is built. Claude's recommendation: (b).
6. **Restore and SM Cloud.** After an older backup is restored, SM Cloud may hold later contacts
   of bound logbooks; `smd restore` can bring them back by identity (`install.md`). Should the
   restore point to it, or run it? How the reconciler behaves against a cloud copy that is ahead
   of the restored file is not verified and needs checking before this is built.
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
  `desktop/src/discovery.mjs`, `desktop/src/pin.mjs`, `internal/pskreporter/service.go`.
- [`dogfood-inbox.md`](../dogfood-inbox.md) (2026-11-06 note; triage item 4),
  [`W-0014`](W-0014-deferred-product-workstreams.md), [`W-0021`](W-0021-qso-archives.md).
