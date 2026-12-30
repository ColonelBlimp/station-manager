# Current work

Updated: 2026-12-30

- **Goal:** the software runs before the UI returns (operator, 2026-12-14); the [`backlog`](backlog.md) holds the order.
- **State:** ADRs [`0102`](decisions/0102-electron-desktop-host-for-the-ui.md) and 0100 Accepted; 0103 and 0101 **Proposed**. W-0027: A1, C1c, C1d, C2 (operating-client check, at the station), C4 (presence) and D1 (desktop RPM) accepted. A2 (Map window) installed; A3 (closing) built. W-0028 (P1) closed 2026-12-04; no P1 open. W-0029 parts 1 to 9 at the station. W-0032 (drive watch) accepted 2026-12-17.
- **Open:** W-0024 O-a, O-b (inbox, for W-0012); W-0029 part 9: holds seen 2026-12-20, one of 2026-12-17 not seen (inbox); Ignore untried.
- **Next:** [`W-0033`](work/W-0033-station-backup-and-restore.md) (backup and restore), ADR 0105: slice 1 (station lock) pushed 2026-12-21; slice 2 (read-only live state) criteria accepted 2026-12-27; step 3: app admission and configuration saves built (2 of 6). Station: alpha.5.393 (`8f1c93d5`). Migrations go up only.
- **Decisions not to revisit:** W-0004 palettes DECLINED. PT-6 `fsOps` package-private. FT8 timing stays +0.500/+0.660. `txConfirmTimeout` DEFERRED. ClubLog is not a station account. Docking evaluated and stopped (W-0026).
- **Do not:** re-open a closed dossier (W-0001/W-0003/W-0004/W-0005/W-0019/W-0022); initiate RF/hardware without per-occasion agreement; dispose of retained resources without a reviewed inventory; amend or push without operator direction.
- **Relevant files:** [`W-0027`](work/W-0027-electron-desktop-host.md), [`W-0029`](work/W-0029-operating-sessions.md), [`ADR 0100`](decisions/0100-daemon-owned-operating-sessions-with-explicit-membership.md), [`inbox`](dogfood-inbox.md).
- **Coordination:** the operator commits and pushes; non-Markdown commits draw a codex review; agent reviews go through `.scratch/`.
