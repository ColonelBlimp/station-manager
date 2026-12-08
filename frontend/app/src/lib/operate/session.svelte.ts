/*
    The Session as the page shows it: the daemon's operating session and its
    contacts (ADR 0100 §7; W-0029 part 6, criteria A to D).

    The daemon owns the session. This module holds what the page has READ of
    it and nothing else: no row is added because this window logged a contact,
    and nothing is kept in the browser's storage. The panel, the rail's count,
    the Export dialog, the in-place edit and Band Activity's worked check all
    read `session.qsos`, so they cannot disagree.

    Two things are read.
      - The session's STATE (which session is open, at which generation, when
        it started) is read and drawn by the recovery gate (recovery.svelte.ts),
        by its one rule. Each state it draws is handed here (sessionStateDrawn).
      - The session's ROWS are read here (GET /v1/operating-session/members),
        whole, newest first, as the daemon orders them.

    The rules for the rows (each has its own test):
      - an event carries no row. A contact stored, edited or deleted, an email
        stamp, this window's own submit or edit: each only asks for the rows to
        be read again (refreshSessionRows). So an event from a daemon whose
        archive the page has not proven can change nothing: what is drawn is an
        answer, and an answer names its archive (B9);
      - an answer is drawn only if the page was bound to its archive when the
        read was sent and still is, and it is of the session and generation the
        page shows. Anything else is dropped, and the state is read again (B2);
      - one read is out at a time. A change that arrives while it is out is
        followed by ONE more read, for everything that arrived during it. The
        reads are therefore answered in the order they were sent, each from a
        later snapshot than the one before: a late answer cannot undo a newer
        one, cannot put back a contact deleted since, and cannot leave two
        contacts in another order than the daemon's (B3, B4, B10);
      - when the event stream reopens, or the session shown changes, a read
        that is still out is given up (its answer is never drawn) and a new one
        is sent at once: changes made while the stream was down were announced
        to nobody, and a read sent on the earlier connection may be older than
        them (B3, B6);
      - when the session shown changes, its rows are gone before the new ones
        are read: no row of the session before stays, even for a moment (B5);
      - a read that fails takes away nothing drawn. With no rows on screen,
        the panel says the rows could not be read: never that the session is
        empty, even when the last answer was an empty list, and never that it
        is still reading once nothing is being read (B7). It is tried again at
        the next change or reopening;
      - the rows on screen can be OLDER than something the page knows has
        happened: a contact this window just logged, an email it just sent, a
        change an event announced, a session that may have changed, whatever
        is being missed while the stream is down. From the moment the page
        knows of it until a read TAKEN AFTER it has been drawn the Session is
        behind (session.behind, with the reason in session.hold), and the
        Export dialog exports and sends nothing. Two reads have to have
        answered since: the ROWS, which say who is in the session; and, when
        the session may have changed or the stream has reopened, the STATE,
        which alone says whether this workspace may act on it (the same
        session at the same generation can be open for one app and awaiting
        its recovery answer for another). And the stream has to be open: until
        it has opened for the first time nothing can announce a change. So: a download from those rows would leave out the contact just
        logged, and a send would mail again the contacts just mailed. Rows on
        screen are kept while it is behind; what is known is that they are not
        all, or not as they now are;
      - a control sent from this window (New, Continue; slice 3) may close the
        session shown. From the moment it is sent until its outcome has been
        drawn, the rows on screen may be of a session that is no longer the
        open one: the gate says where the control stands (session.control),
        and while it stands anywhere the Session is behind. If the page could
        not find out what the control did ("unknown"), it stays so until a
        state sent after that has been drawn, and "Read again" asks for the
        state as well as the rows.

    ADR 0045: this module never imports lib/api. main.ts injects the read of
    the rows, the read of the state and the bound archive (setSessionPorts).
*/

import { fileUnderArchive, registerArchiveStore } from './archiveStores.svelte';

export interface SessionQso {
    /** Stable for the page's life for one contact (the list's key). */
    id: number;
    /** The contact's UUID (ADR 0016): what an edit, an export and an email name. */
    uuid?: string;
    callsign: string;
    timeOn: string; // HH:MM:SS (UTC)
    band: string;
    mode: string; // the operator-friendly literal: the ADIF submode when there is one
    rstSent: string;
    rstRcvd: string;
    name: string;
    country: string; // '' when unknown
    comment: string;
    /** The contact's own record says it was forwarded by email (ruling 6). */
    emailed?: boolean;
    /** Its grid and coordinates, as its record has them; absent when it has
     *  none. The Map draws these rows (W-0029 part 7); the panel ignores them. */
    gridsquare?: string;
    lat?: string;
    lon?: string;
}

/** One contact as the daemon's read gives it. */
export interface SessionRowLike {
    uuid: string;
    call: string;
    /** ADIF HHMM or HHMMSS. */
    timeOn: string;
    band: string;
    mode: string;
    submode?: string;
    rstSent: string;
    rstRcvd: string;
    name: string;
    country: string;
    comment: string;
    emailed: boolean;
    gridsquare?: string;
    lat?: string;
    lon?: string;
}

export type SessionRowsReadLike =
    | {
          kind: 'ok';
          archiveId: string;
          generation: number;
          sessionId: string | null;
          members: SessionRowLike[];
      }
    | { kind: 'error'; message: string };

/** The session's state as the recovery gate draws it. */
export interface DrawnSessionState {
    archiveId: string;
    generation: number;
    state: 'open' | 'none' | 'setup_pending' | 'recovery_pending' | 'archive_switching';
    session: { id: string; openedAt: string; sittingStartedAt: string | null } | null;
}

/** How a read of the state ended: its answer was drawn; it was not (it failed,
 *  or the gate refused its answer); or it was dropped because the event
 *  stream's connection changed while it was out. */
export type StateReadEnd = 'drawn' | 'undrawn' | 'dropped';

export interface SessionPorts {
    readRows: () => Promise<SessionRowsReadLike>;
    /** Ask for the session's state to be read and drawn again. It settles when
     *  that read has finished, saying how it ended. What a drawn state answers
     *  is not taken from here: the gate hands every state it draws to
     *  sessionStateDrawn, with the count of questions when its request was
     *  sent, whoever sent it (codex-305). */
    readState: () => Promise<StateReadEnd>;
    /** The archive the page is bound to; null while none is proven. */
    archive: () => string | null;
}

/** What the panel says of the rows of the session shown. */
export type SessionRowsStatus = 'none' | 'loading' | 'ok' | 'failed';

export const session: {
    /** The rows drawn, newest stored first, as the daemon orders them. */
    qsos: SessionQso[];
    /** The state last drawn; null until one has been. */
    state: DrawnSessionState['state'] | null;
    /** The open session shown; null when none is. */
    sessionId: string | null;
    /** The session's first start (RFC 3339); null with no session shown. */
    openedAt: string | null;
    /** The start of the sitting now open (RFC 3339); null with none. */
    sittingStartedAt: string | null;
    rows: SessionRowsStatus;
    /** Why the rows could not be read; '' when nothing went wrong. */
    error: string;
    /** The rows on screen are older than something the page knows has
     *  happened, and no read taken after it has been drawn yet. Always false
     *  with no session shown. */
    behind: boolean;
    /** Why the rows are behind, for whoever holds an action on it: a read is
     *  on its way; the last one failed and nothing is being read; the event
     *  stream is down. '' when they are not behind. */
    hold: '' | 'reading' | 'failed' | 'stream';
    /** The STATE could not be read, with or without a session shown: the page
     *  learnt it may have changed (it was said to have; the stream reopened;
     *  the rows answered for another session), a read sent since ended with
     *  nothing drawn and nothing else reading, and no state has been drawn
     *  since from a request sent after every question then open, whoever
     *  sent it (codex-305). It stays while it is read again, until one is
     *  (codex-304): a retry on its way does not make the last state drawn
     *  known again. A failed ordinary read leaves the recovery gate clear, so
     *  the state it shows is still the last one drawn: this says it may no
     *  longer be. The Map, which has nothing else to show, says so (W-0029
     *  part 7, codex-303). A read DROPPED because the event stream's
     *  connection changed while it was out is not counted: the opening reads
     *  again. One that fails during an outage is (codex-305). */
    stateUnread: boolean;
    /** The last read of the rows of the session shown failed, and none has
     *  been drawn since. It stays while they are read again, until one is:
     *  rows on screen are said to be possibly out of date until a read has
     *  shown them current (codex-305). */
    rowsUnread: boolean;
    /** A read this module sent, of the state or of the rows, is on its way,
     *  whether or not the event stream is up. What asks again waits for it
     *  (the Map's "Try again"; codex-304). */
    reading: boolean;
    /** Where a control sent from this window stands, as the recovery gate
     *  says: "out" from the moment it is sent until its outcome has been
     *  drawn; "unknown" when the page could not find out what it did and
     *  nothing is reading; '' otherwise. It is stated with no session shown
     *  too, where nothing is "behind". */
    control: '' | 'out' | 'unknown';
} = $state({
    qsos: [],
    state: null,
    sessionId: null,
    openedAt: null,
    sittingStartedAt: null,
    rows: 'none',
    error: '',
    behind: false,
    hold: '',
    stateUnread: false,
    rowsUnread: false,
    reading: false,
    control: '',
});

let ports: SessionPorts | null = null;
// The session and generation the rows on screen are of.
let shown: { archiveId: string; sessionId: string; generation: number } | null = null;
// Counts the reads given up. A read notes it when it is sent: if it has moved
// by the time the answer comes, that read was given up and nothing of it is
// drawn.
let epoch = 0;
let out = false; // a read is out
let outAt = 0; // the count of changes (asks, below) when the read out was sent
let again = false; // a change arrived while it was out
// The things the page has learnt may have changed the rows, counted; and the
// count a drawn read was SENT at. While the first is ahead, no read taken after
// the last of them has been drawn: the rows on screen are behind.
let asks = 0;
let asksRead = 0;
// The same for the STATE: the times the page has learnt the session's state
// may have changed (it was said to have; the stream reopened; the rows answered
// for another session), and the count a state read that was DRAWN was sent at.
// While the first is ahead, nothing sent since has said this workspace may act.
let stateAsks = 0;
let stateAsksRead = 0;
// The count of state questions when session.stateUnread was last set: a state
// drawn from a request sent at or after it answers what was then unread.
let unreadAt = 0;
// The highest count of state questions at which a read of the state that has
// ended without drawing (it failed, or the gate withheld its answer) was SENT,
// since no read was last out. Whether it has been answered is judged when the
// last read out ends, however that one ends: an older read dropped for its
// connection after it does not take the failure back (the clean-room review
// of 859f1272). A state drawn from a request sent at or after it answers it.
let failedAt = 0;
// The event stream is open. False until it has opened for the first time, and
// whenever it is down: changes cannot be announced then, so nothing read can
// be known to be current until the stream is open and the reads are made again.
let streamUp = false;
// Reads of the state this module asked for that have not finished.
let stateReads = 0;
// Rows have answered for another session or generation than the one shown, and
// nothing has been drawn or asked from outside since. The first time, the state
// is read. If the state is then drawn unchanged and the rows answer the same
// way again, the daemon's two answers disagree and go on doing so: the page
// stops and says the session could not be read, with the actions held. It does
// not ask each for the other for ever (codex-276).
let disagreed = false;
// A state question was found open while a read of the state was already out
// (settleState). If that read ends without settling it, one more is sent: the
// same rule the rows have. It is set only by something that happened (a
// session came to be shown, the operator asked again), never by a read
// failing, so a daemon that cannot be read is not asked in a loop.
let stateAgain = false;

// mark says whether the rows are behind, and why, from what is known now. It
// is called after everything that can change the answer.
function mark(): void {
    const unsettled = session.control !== '';
    const behind =
        shown !== null && (!streamUp || asks > asksRead || stateAsks > stateAsksRead || unsettled);
    session.behind = behind;
    if (!behind) session.hold = '';
    else if (!streamUp) session.hold = 'stream';
    else if (out || stateReads > 0 || session.control === 'out') session.hold = 'reading';
    else session.hold = 'failed';
    session.reading = out || stateReads > 0;
}

// Ask for the state to be read, and know while that read is on its way. What
// a drawn state settles is decided where it is drawn (sessionStateDrawn): every
// state question known when its request was SENT, whoever sent it.
function readState(): Promise<StateReadEnd> {
    if (ports === null) return Promise.resolve('undrawn');
    const sentAt = stateAsks;
    stateReads++;
    mark();
    let end: StateReadEnd = 'undrawn';
    return ports
        .readState()
        .then((e) => (end = e))
        .finally(() => {
            stateReads--;
            if (end === 'undrawn') failedAt = Math.max(failedAt, sentAt);
            const open = stateAsks > stateAsksRead;
            if (open && stateAgain && stateReads === 0) {
                // The read that was out settled nothing (it failed, or the
                // gate refused its answer: sent before the archive was proven,
                // or older than the state shown), and the question was asked
                // again while it was out.
                stateAgain = false;
                void readState();
            } else if (!open) {
                stateAgain = false;
            }
            // Unread from the moment a read ends with a question still open
            // and nothing reading. A read dropped for its connection did not
            // fail: the stream changed, and its opening reads (codex-305). A
            // read that ended undrawn before it, and that no state drawn since
            // has answered, did.
            const failed = end !== 'dropped' || failedAt > stateAsksRead;
            if (open && stateReads === 0 && failed) {
                session.stateUnread = true;
                unreadAt = stateAsks;
            }
            if (stateReads === 0) failedAt = 0;
            mark();
        });
}
// One number per contact for the page's life, so a row keeps its place in the
// keyed list from one read to the next.
// A plain record, not a Map: nothing reads it reactively, and it is cleared by
// being replaced.
let ids: Record<string, number> = {};
let nextId = 1;

const KEY_PREFIX = 'sm.session.qsos.';
const TIMER_KEY = 'sm.session.startedAt';

/** Inject the reads and the bound archive (main.ts). */
export function setSessionPorts(p: SessionPorts): void {
    ports = p;
}

// What earlier builds kept in the tab's storage (a list for each archive, and
// the clock's start) is removed and never shown (B8).
function removeEarlierBuildsStorage(): void {
    try {
        const stale: string[] = [];
        for (let i = 0; i < sessionStorage.length; i++) {
            const k = sessionStorage.key(i);
            if (k !== null && (k.startsWith(KEY_PREFIX) || k === TIMER_KEY)) stale.push(k);
        }
        for (const k of stale) sessionStorage.removeItem(k);
    } catch {
        // storage unavailable: there is nothing of an earlier build to remove
    }
}

function forget(): void {
    shown = null;
    epoch++; // a read that is out belongs to what was shown before
    again = false;
    session.qsos = [];
    session.state = null;
    session.sessionId = null;
    session.openedAt = null;
    session.sittingStartedAt = null;
    session.rows = 'none';
    session.error = '';
    asksRead = asks;
    mark();
}

registerArchiveStore({
    load() {
        removeEarlierBuildsStorage();
    },
    clear() {
        forget();
        ids = {};
        nextId = 1;
    },
});

/** The operator-friendly mode literal a session row shows (USB, FT8, FT4): the
 *  ADIF submode when the record has one, the mode otherwise — the same rule the
 *  logbook renders pairs by, so an FT4 contact filed as MFSK/FT4 reads "FT4". */
export function sessionModeLiteral(mode?: string, submode?: string): string {
    return submode !== undefined && submode !== '' ? submode : (mode ?? '');
}

/** ADIF HHMM[SS] → the list's HH:MM[:SS]; anything else is shown as it is. */
export function sessionDisplayTime(t: string): string {
    if (!/^\d{4}(\d{2})?$/.test(t)) return t;
    const parts = [t.slice(0, 2), t.slice(2, 4)];
    if (t.length === 6) parts.push(t.slice(4, 6));
    return parts.join(':');
}

function idFor(uuid: string): number {
    ids[uuid] ??= nextId++;
    return ids[uuid];
}

function toRow(m: SessionRowLike): SessionQso {
    return {
        id: idFor(m.uuid),
        uuid: m.uuid,
        callsign: m.call,
        timeOn: sessionDisplayTime(m.timeOn),
        band: m.band,
        mode: sessionModeLiteral(m.mode, m.submode),
        rstSent: m.rstSent,
        rstRcvd: m.rstRcvd,
        name: m.name,
        country: m.country,
        comment: m.comment,
        emailed: m.emailed,
        ...(m.gridsquare !== undefined ? { gridsquare: m.gridsquare } : {}),
        ...(m.lat !== undefined ? { lat: m.lat } : {}),
        ...(m.lon !== undefined ? { lon: m.lon } : {}),
    };
}

/**
 * How many times the page has learnt the session's state may have changed. The
 * recovery gate notes it as it sends each request, and hands it back with the
 * state drawn from that request (its stateQuestions port; codex-305).
 */
export function sessionStateQuestions(): number {
    return stateAsks;
}

/**
 * The recovery gate has drawn a state (its rule has already refused one of
 * another archive, or older than the one shown). The session shown follows it.
 * `questionsWhenSent` is what sessionStateQuestions said when the request it
 * came from was sent: the state answers every question counted by then,
 * whether the Session sent that request or the gate did (the read that decides
 * two answers in doubt, a read for the question's count, an answer). A
 * question counted after it was sent stays open until a read of its own is
 * drawn (codex-305).
 */
export function sessionStateDrawn(state: DrawnSessionState, questionsWhenSent = 0): void {
    stateAsksRead = Math.max(stateAsksRead, questionsWhenSent);
    if (questionsWhenSent >= unreadAt) session.stateUnread = false;
    session.state = state.state;
    const open = state.state === 'open' ? state.session : null;
    if (open === null) {
        shown = null;
        epoch++;
        out = false; // the read that was out is given up
        again = false;
        session.qsos = [];
        session.sessionId = null;
        session.openedAt = null;
        session.sittingStartedAt = null;
        session.rows = 'none';
        session.error = '';
        session.rowsUnread = false;
        asksRead = asks; // no session shown: there are no rows to be behind
        mark();
        return;
    }
    session.openedAt = open.openedAt;
    session.sittingStartedAt = open.sittingStartedAt;
    if (
        shown !== null &&
        shown.archiveId === state.archiveId &&
        shown.sessionId === open.id &&
        shown.generation === state.generation
    ) {
        // The session and generation already shown: its rows stand. But if
        // the page had learnt they might be behind (the session was said to
        // have changed, and has not), they are read again before they are
        // trusted: a read sent now is taken after that.
        if (asks > asksRead) void read();
        settleState();
        return;
    }
    // Another session, or this one at another generation (New and then
    // Continue bring a session back at a new one): its rows are read again,
    // not kept, and nothing of the session before stays while they are.
    shown = { archiveId: state.archiveId, sessionId: open.id, generation: state.generation };
    session.sessionId = open.id;
    session.qsos = [];
    session.rows = 'loading';
    session.error = '';
    session.rowsUnread = false;
    asks++; // nothing of this session has been read yet
    disagreed = false;
    settleState();
    readAfresh();
}

// A state question left open, with no read of the state on its way: ask. A
// state drawn answers only the questions counted when its request was sent,
// whoever sent it; one counted after that, or whose read failed and was not
// answered by any drawn since, is asked again here.
function settleState(): void {
    if (stateAsks <= stateAsksRead) return;
    if (stateReads === 0) void readState();
    else stateAgain = true; // one is out: if it settles nothing, ask once more
}

// Give up a read that is out and send one now.
function readAfresh(): void {
    epoch++;
    out = false;
    again = false;
    mark();
    void read();
}

async function read(): Promise<void> {
    if (ports === null || shown === null) return;
    if (out) {
        // Another read is needed only for a change counted since the one out
        // was sent: that one answers for everything counted before it (a state
        // drawn unchanged asks for the rows again, and the read out may already
        // be the one it asks for; codex-303, counted request by request).
        if (asks > outAt) again = true;
        return;
    }
    out = true;
    outAt = asks;
    mark();
    const sentEpoch = epoch;
    const sentFor = ports.archive();
    const sentAtAsks = asks;
    let answer: SessionRowsReadLike;
    try {
        answer = await ports.readRows();
    } catch (e) {
        answer = { kind: 'error', message: e instanceof Error ? e.message : String(e) };
    }
    if (sentEpoch !== epoch) return; // given up: a later read is the one to draw
    out = false;
    if (draw(answer, sentFor)) {
        // This read was taken after everything counted when it was sent.
        asksRead = Math.max(asksRead, sentAtAsks);
        session.rowsUnread = false;
    } else if (answer.kind === 'error') {
        session.rowsUnread = true;
    }
    mark();
    if (again) {
        again = false;
        void read();
    }
}

const STATE_UNREAD =
    'The daemon answered for another session than the one shown, and the session could not be read again.';

// draw reports whether the answer was drawn as the rows of the session shown.
function draw(answer: SessionRowsReadLike, sentFor: string | null): boolean {
    if (ports === null || shown === null) return false;
    if (answer.kind === 'error') {
        // Rows on screen stay. With none on screen the failure is said, even
        // when the last answer was an empty list: the page asked because
        // something may have changed, and "no contacts" is no longer known.
        if (session.qsos.length === 0) {
            session.rows = 'failed';
            session.error = answer.message;
        }
        return false;
    }
    if (sentFor === null || answer.archiveId !== sentFor || ports.archive() !== sentFor) {
        // Another archive's rows, or the page's archive was not proven: not
        // drawn. Rows that positively name ANOTHER archive than the one the
        // page proved are also what starts the page's own archive check (the
        // same sink every write from another archive goes to): nothing else
        // may notice, when the event stream first opens on that daemon.
        if (sentFor !== null && answer.archiveId !== sentFor) {
            fileUnderArchive(answer.archiveId, 'session rows', () => {});
        }
        return false;
    }
    if (answer.sessionId !== shown.sessionId || answer.generation !== shown.generation) {
        // Rows of a session or generation the page does not show: the page's
        // state, or this answer, is behind. The state is read; drawing a new
        // one is what asks for its rows. If that read draws nothing new (it
        // failed), nothing is being read any more, and with no rows on screen
        // the panel must say so and not go on saying it is reading.
        if (disagreed) {
            // The second time running: stop. The hold stays, as "failed".
            if (session.qsos.length === 0) {
                session.rows = 'failed';
                session.error = STATE_UNREAD;
            }
            return false;
        }
        disagreed = true;
        const at = epoch;
        stateAsks++;
        void readState().then(() => {
            if (epoch !== at || shown === null) return; // a state was drawn: its rows are being read
            if (session.qsos.length === 0 && !out) {
                session.rows = 'failed';
                session.error = STATE_UNREAD;
            }
        });
        return false;
    }
    disagreed = false;
    session.qsos = answer.members.map(toRow);
    session.rows = 'ok';
    session.error = '';
    return true;
}

/**
 * The session's contacts may have changed: a contact was stored, edited or
 * deleted, an email stamped one, this window logged or edited one. The rows
 * are read again. It carries no row and draws nothing by itself.
 */
export function refreshSessionRows(): void {
    ask();
}

// Something may have changed the rows: they are behind until a read sent from
// now on has been drawn, and one is asked for.
function ask(): void {
    if (shown === null) return;
    disagreed = false; // something happened: start over
    asks++;
    // A state question still open (its read failed) is asked again with the
    // rows: "Read again" retries both.
    settleState();
    // So is the state a control left not known: nothing but a state drawn
    // says which session is open now.
    if (session.control === 'unknown' && stateReads === 0) void readState();
    mark();
    void read();
}

/**
 * A contact was stored. When the daemon says it joined a session the page does
 * not show (the contact that opens a session is announced before the session's
 * own change), the state is read: drawing it is what brings the rows.
 */
export function sessionContactStored(sessionId: string | undefined): void {
    if (sessionId === undefined || sessionId === '') return; // it joined no session
    if (shown === null || shown.sessionId !== sessionId) {
        sessionMayHaveChanged();
        return;
    }
    ask();
}

/**
 * The event stream has opened or reopened. Changes made while it was down were
 * announced to nobody, so the rows are read again now, and a read sent before
 * is given up: it may be older than those changes.
 */
export function sessionStreamReopened(): void {
    streamUp = true;
    disagreed = false;
    // The state is read at every opening (it is the recovery gate's read too),
    // and for a session shown it must answer before the workspace may act.
    stateAsks++;
    void readState();
    if (shown === null) {
        mark();
        return;
    }
    asks++;
    readAfresh();
}

/**
 * The session may have changed (operating_session.changed, or a stored contact
 * naming a session the page does not show). The state is read; and from this
 * moment the rows on screen may be another session's, so they are behind until
 * the state has been read and rows taken after this have been drawn. A read of
 * the rows that was already out proves nothing.
 */
export function sessionMayHaveChanged(): void {
    disagreed = false;
    if (shown !== null) asks++;
    stateAsks++;
    void readState();
}

/**
 * The recovery gate says where a control sent from this window stands (see
 * session.control). It reads nothing by itself: the gate reads the state, and
 * a state drawn for another session is what brings that session's rows.
 */
export function sessionControlStands(standing: '' | 'out' | 'unknown'): void {
    session.control = standing;
    mark();
}

/**
 * The event stream is down. Changes cannot be announced while it is, so the
 * rows are behind from now until it is back and they have been read again:
 * nothing read during the outage can be known to be current after it.
 */
export function sessionStreamLost(): void {
    streamUp = false;
    mark();
}

/** Test seam — draw rows as if a read of the session shown had answered them.
 *  With sessionId, they are that session's, and it is the session shown. */
export function _seedSessionForTests(rows: Omit<SessionQso, 'id'>[], sessionId?: string): void {
    if (sessionId !== undefined) session.sessionId = sessionId;
    session.state = 'open';
    session.rows = 'ok';
    session.qsos = rows.map((r, i) => ({
        ...r,
        id: r.uuid !== undefined && r.uuid !== '' ? idFor(r.uuid) : -(i + 1),
    }));
}

/** Test seam — restore the singleton between cases. */
export function _resetSessionForTests(opts: { streamOpen?: boolean } = {}): void {
    // A test of something that READS the Session starts with the stream open,
    // which is where a page spends its life. The page's own start, with the
    // stream not yet open, is asked for by name ({ streamOpen: false }) and is
    // what main.sessionboot.test.ts shows through the real main.ts.
    streamUp = opts.streamOpen ?? true;
    stateAsks = 0;
    stateAsksRead = 0;
    unreadAt = 0;
    failedAt = 0;
    session.stateUnread = false;
    session.rowsUnread = false;
    forget();
    out = false;
    outAt = 0;
    asks = 0;
    asksRead = 0;
    stateReads = 0;
    stateAgain = false;
    disagreed = false;
    session.control = '';
    mark();
    ports = null;
    ids = {};
    nextId = 1;
}
