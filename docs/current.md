# Current work

Updated: 2026-12-14

- **Goal:** build ADR 0102 in reviewed slices ([`W-0027`](work/W-0027-electron-desktop-host.md)); [`backlog`](backlog.md) owns priority.
- **State:** ADRs [`0102`](decisions/0102-electron-desktop-host-for-the-ui.md) and 0100 Accepted; 0103 and 0101 **Proposed**. W-0027: A1, C1c, C1d, C2 (operating-client check, at the station), C4 (presence) and D1 (desktop RPM) accepted. A3 (closing) built. W-0028 (P1) closed 2026-12-04; no P1 open. W-0029 parts 1 to 9 at the station (part 9, 2026-12-12: the FT8 repeat hold after Ignore).
- **Open:** W-0024 O-a, O-b; backup/restore (item 4); deferred live U5 and keyed U6.
- **Next:** [`W-0029`](work/W-0029-operating-sessions.md) part 9 (FT8 repeat hold after Ignore): first used 2026-12-12; two holds, each ended by the same slot's pick; Ignore untried. Station: alpha.5.371 (`d365ef2f`). A2: the Map window installed. Migrations go up only.
- **Decisions not to revisit:** W-0004 palettes DECLINED. PT-6 `fsOps` package-private. FT8 timing stays +0.500/+0.660. `txConfirmTimeout` DEFERRED. ClubLog is not a station account. Docking evaluated and stopped (W-0026).
- **Do not:** re-open a closed dossier (W-0001/W-0003/W-0004/W-0005/W-0019/W-0022); initiate RF/hardware without per-occasion agreement; dispose of retained resources without a reviewed inventory; amend or push without operator direction.
- **Relevant files:** [`W-0027`](work/W-0027-electron-desktop-host.md), [`ADR 0102`](decisions/0102-electron-desktop-host-for-the-ui.md), [`ADR 0100`](decisions/0100-daemon-owned-operating-sessions-with-explicit-membership.md), [`inbox`](dogfood-inbox.md).
- **Coordination:** the operator commits and pushes; non-Markdown commits draw a codex review; agent reviews go through `.scratch/`.
