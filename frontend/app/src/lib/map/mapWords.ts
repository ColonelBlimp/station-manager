// The Map's words (W-0029 part 7): the operator's (ruling 2, 2026-11-28), with
// Codex's for recovery pending (codex-301). A module of its own so that the
// archive gate can say the Map's line without loading the Map's chunk.
export const MAP_WORDS = {
    reading: 'Reading the session…',
    unreadable: 'The session could not be read.',
    recovery:
        'Session recovery is pending. Use the main window to continue or start a new session.',
    switching: 'The archive is being switched.',
    none: 'No session is open.',
    setup: 'Station Manager is not set up yet. Finish setup in the main window.',
    readingContacts: "Reading the session's contacts…",
    contactsUnreadable: "The session's contacts could not be read.",
    empty: 'No contacts in this session yet.',
    stale: 'These contacts may be out of date.',
    // Claude's, replacing the earlier build's own line; the operator's ruling of
    // 2026-12-02.
    noConfig: "The station's configuration could not be read, so the Map cannot draw.",
    // Codex's (codex-303), for the archive gate in a Map window, where only this
    // window's check failed; the operator's ruling of 2026-12-02.
    archiveGate: 'Reload this Map to confirm which archive it shows.',
} as const;
