// The Map follows the operating session (W-0029 part 7; ADR 0100 §7; the
// operator's rulings of 2026-11-28). It draws the Session's own rows, so these
// tests drive the REAL recovery gate and Session module with the daemon stubbed
// at their ports, and judge the Map on what it shows of them.
//
// The nearest confusable outcome is a Map whose rows happen to be the
// session's: a time window, or "the logbook since the session started". So the
// rows here are a session's members, a contact older than any window among
// them, and nothing the Map draws may come from anywhere but the Session.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import type { LogEventHandlers } from '../api/log-events';

// The station's configuration, as the page's boot applies it (main.ts). The
// Map reads it from there and asks the daemon for it no more (codex-303): if
// it ever asked, this would say so.
const STATION = { configOk: true, grid: 'KH74', bandColors: { '40m': '#101010' } };
let handlers: LogEventHandlers | null = null;
let configReads = 0;

vi.mock('../api/seams', () => ({
    fetchStationContext: (): Promise<unknown> => {
        configReads++;
        return Promise.resolve({
            configOk: true,
            myGrid: 'KH74',
            mapBandColors: { '40m': '#101010' },
        });
    },
}));
vi.mock('../api/log-events', () => ({
    openLogEvents: (h: LogEventHandlers): (() => void) => {
        handlers = h;
        return () => {};
    },
}));
// The Map reads no contact of the logbook: if it ever asked, this would say so.
const logbookReads = vi.fn();
vi.mock('../api/logbooks', () => ({
    fetchQsoPage: (...args: unknown[]): unknown => {
        logbookReads(...args);
        return Promise.resolve({ kind: 'ok', items: [], nextCursor: null });
    },
}));

import MapView from './MapView.svelte';
import { setMapStation } from './mapStation.svelte';
import { MAP_WORDS } from './mapWords';
import SessionPanel from '../operate/SessionPanel.svelte';
import { setOperatingBands } from '../operate/rig.svelte';
import {
    readSessionState,
    readSessionStateToItsEnd,
    recoveryStreamLost,
    recoveryStreamOpened,
    sessionArchiveProven,
    setRecoveryPorts,
    _resetRecoveryForTests,
    type SessionReadLike,
    type SessionStateLike,
} from '../recovery.svelte';
import {
    session,
    refreshSessionRows,
    sessionMayHaveChanged,
    sessionStateDrawn,
    sessionStateQuestions,
    sessionStreamLost,
    sessionStreamReopened,
    setSessionPorts,
    _resetSessionForTests,
    type SessionRowLike,
    type SessionRowsReadLike,
} from '../operate/session.svelte';
import { TEST_ARCHIVE } from '../../test/archive';

const S1 = '01a1f83c-da20-7000-8000-0000000000a1';
const S2 = '01a1f83c-da20-7000-8000-0000000000a2';
const uuid = (n: number): string =>
    `01a21282-0000-7000-8000-0000000000${String(n).padStart(2, '0')}`;

const open = (id: string, generation: number): SessionStateLike => ({
    archiveId: TEST_ARCHIVE,
    generation,
    state: 'open',
    session: {
        id,
        openedAt: '2026-11-20T09:15:00Z',
        sittingStartedAt: '2026-11-28T09:15:00Z',
        contactCount: 0,
        heldByYou: true,
    },
});
const stateOf = (
    name: SessionStateLike['state'],
    generation: number,
    id: string | null = null
): SessionStateLike => ({
    archiveId: TEST_ARCHIVE,
    generation,
    state: name,
    session:
        id === null
            ? null
            : {
                  id,
                  openedAt: '2026-11-20T09:15:00Z',
                  sittingStartedAt: '2026-11-20T09:15:00Z',
                  contactCount: 3,
                  heldByYou: false,
              },
});

const row = (n: number, call: string, over: Partial<SessionRowLike> = {}): SessionRowLike => ({
    uuid: uuid(n),
    call,
    timeOn: '091500',
    band: '20m',
    mode: 'FT8',
    rstSent: '-07',
    rstRcvd: '-10',
    name: '',
    country: '',
    comment: '',
    emailed: false,
    ...over,
});
const rows = (id: string, generation: number, members: SessionRowLike[]): SessionRowsReadLike => ({
    kind: 'ok',
    archiveId: TEST_ARCHIVE,
    generation,
    sessionId: id,
    members,
});

// The daemon at the two ports: each read takes the next answer queued, or waits
// (a promise) until the test gives it.
let stateAnswers: Array<SessionReadLike | Promise<SessionReadLike>>;
let rowAnswers: Array<SessionRowsReadLike | Promise<SessionRowsReadLike>>;
let stateReads: number;
let rowReads: number;
// The archive the page has proven; null before the boot has (codex-304).
let bound: string | null;

function wire(): void {
    setRecoveryPorts({
        read: () => {
            stateReads++;
            const next = stateAnswers.shift();
            if (next === undefined) throw new Error('the test queued no state read');
            return Promise.resolve(next);
        },
        answer: () => Promise.reject(new Error('the Map sends no control')),
        archive: () => bound,
        drawn: sessionStateDrawn,
        stateQuestions: sessionStateQuestions,
    });
    setSessionPorts({
        readRows: () => {
            rowReads++;
            const next = rowAnswers.shift();
            if (next === undefined) throw new Error('the test queued no rows read');
            return Promise.resolve(next);
        },
        readState: readSessionStateToItsEnd,
        archive: () => bound,
    });
}

async function settle(): Promise<void> {
    for (let i = 0; i < 20; i++) await Promise.resolve();
    flushSync();
}

// The page's own read of the state, as the boot makes it, then its rows.
async function showing(state: SessionStateLike, members?: SessionRowLike[]): Promise<void> {
    stateAnswers.push({ kind: 'ok', state });
    if (members !== undefined && state.session !== null) {
        rowAnswers.push(rows(state.session.id, state.generation, members));
    }
    await readSessionState();
    await settle();
}

const arcs = (c: HTMLElement): Element[] => [...c.querySelectorAll('[data-testid="arc"]')];
const shown = (): string => screen.getByTestId('map-state').textContent.replace(/\s+/g, ' ').trim();
const count = (): string => screen.getByTestId('map-count').textContent.replace(/\s+/g, ' ').trim();
const title = (): string => screen.getByTestId('map-title').textContent.replace(/\s+/g, ' ').trim();

beforeEach(() => {
    _resetRecoveryForTests();
    _resetSessionForTests();
    stateAnswers = [];
    rowAnswers = [];
    stateReads = 0;
    rowReads = 0;
    bound = TEST_ARCHIVE;
    handlers = null;
    configReads = 0;
    logbookReads.mockReset();
    setMapStation({ ...STATION });
    setOperatingBands(['15m', '20m', '40m']);
    wire();
});

afterEach(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, value: false });
});

describe('MapView: what it shows (A)', () => {
    it('A1, A4: every member of the session, whatever its time; one with no location counted and not drawn', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [
            row(1, 'G4ABC', { gridsquare: 'IO91' }),
            row(2, 'ZS6DX', { gridsquare: 'KG44', band: '40m' }),
            row(3, 'VU2XYZ'), // no location: a member, not drawn
        ]);

        expect(arcs(container)).toHaveLength(2);
        expect(count()).toBe('3 contacts · 2 on the map');
        expect(logbookReads).not.toHaveBeenCalled(); // nothing but the Session
    });

    it('A2: the same session and the same contacts as the Session panel, before the band filter and locations', async () => {
        const map = render(MapView);
        const panel = render(SessionPanel);
        await showing(open(S1, 4), [
            row(1, 'G4ABC', { gridsquare: 'IO91' }), // drawn
            row(2, 'ZS6DX', { gridsquare: 'KG44', band: '40m' }), // drawn, then filtered out
            row(3, 'VU2XYZ'), // no location
        ]);
        const sel = screen.getByLabelText<HTMLSelectElement>('Band');
        sel.value = '20m';
        sel.dispatchEvent(new Event('change', { bubbles: true }));
        flushSync();

        // The panel's rows are the session's members; the Map counts the same
        // members, and every arc it draws is one of them.
        const panelCalls = [...panel.container.querySelectorAll('tbody tr')].map(
            (r) => r.querySelectorAll('td')[1]?.textContent?.trim() ?? ''
        );
        expect(panelCalls).toEqual(['G4ABC', 'ZS6DX', 'VU2XYZ']);
        expect(count()).toBe('3 contacts · 2 on the map · 1 on 20m');
        const drawn = arcs(map.container).map((a) => a.getAttribute('data-key'));
        expect(drawn).toEqual([uuid(1)]);
        expect(session.qsos.map((q) => q.uuid)).toEqual([uuid(1), uuid(2), uuid(3)]);
    });

    it('A3: there is no time window, and what an earlier build kept for one is removed', async () => {
        window.localStorage.setItem('sm-map-window', '360');
        render(MapView);
        await showing(open(S1, 4), []);
        expect(screen.queryByLabelText('Time window')).toBeNull();
        expect(window.localStorage.getItem('sm-map-window')).toBeNull();
    });

    it("A5: the header says it is the Session and when it started, in the panel's words", async () => {
        render(MapView);
        await showing(open(S1, 4), []);
        expect(screen.getByTestId('map-title').textContent.replace(/\s+/g, ' ').trim()).toBe(
            'Session · Started 2026-11-20 09:15 UTC'
        );
    });

    it('A6: the band colours, the legend and the arcs from the station stay as they were', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [
            row(1, 'G4ABC', { gridsquare: 'IO91' }),
            row(2, 'ZS6DX', { gridsquare: 'KG44', band: '40m' }),
        ]);
        const strokes = arcs(container).map((a) => a.querySelector('path')?.getAttribute('stroke'));
        expect(strokes).toContain('#22c55e'); // default 20m
        expect(strokes).toContain('#101010'); // overridden 40m
        const legend = container.querySelector('[data-testid="legend"]')?.textContent ?? '';
        expect(legend).toContain('20m');
        expect(legend).toContain('40m');
        expect(container.querySelector('[data-testid="origin"]')).not.toBeNull();
    });

    it('A7: with no station grid nothing can be drawn, and the Map says so without claiming any contact is on it', async () => {
        setMapStation({ ...STATION, grid: '' });
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' }), row(2, 'VU2XYZ')]);
        expect(arcs(container)).toHaveLength(0);
        expect(count()).toBe("2 contacts · none can be drawn: the station's grid is not set");
        // The legend describes the arcs drawn: none (codex-303).
        expect(container.querySelector('[data-testid="legend"]')).toBeNull();
    });

    it('paints the newest contact on top: the rows are newest first, the arcs oldest first', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [
            row(2, 'NEWEST', { gridsquare: 'IO91' }),
            row(1, 'OLDEST', { gridsquare: 'KG44' }),
        ]);
        const titles = arcs(container).map((a) => a.querySelector('title')?.textContent ?? '');
        expect(titles[0]).toContain('OLDEST');
        expect(titles[1]).toContain('NEWEST');
    });
});

describe('MapView: whether the session is known (B1)', () => {
    it('B1.1: while the state is not yet known, nothing is drawn and the Map says it is reading', () => {
        const { container } = render(MapView);
        flushSync();
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('Reading the session…');
    });

    // codex-301: on the Map route the gate's blank screen is not drawn, and when
    // two answers of one generation disagree the gate withholds and hands the
    // Session nothing, so the Session still holds the rows it had. The Map must
    // not go on drawing them.
    it('B1.1, from an arc on screen: two answers of one generation disagree, the arc goes; the deciding read fails, and the Map says so', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        expect(arcs(container)).toHaveLength(1);

        let answerOpen!: (a: SessionReadLike) => void;
        let answerPending!: (a: SessionReadLike) => void;
        let answerDeciding!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answerOpen = r)));
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answerPending = r)));
        const first = readSessionState();
        const second = readSessionState();
        answerOpen({ kind: 'ok', state: open(S1, 4) });
        await first;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answerDeciding = r)));
        answerPending({ kind: 'ok', state: stateOf('recovery_pending', 4, S1) });
        await second;
        await settle();
        expect(session.qsos).toHaveLength(1); // the Session still holds the row
        expect(arcs(container)).toHaveLength(0); // the Map does not draw it
        expect(shown()).toBe('Reading the session…');
        // Nor when the session it no longer shows started (codex-303).
        expect(title()).toBe('Session');

        answerDeciding({ kind: 'error', message: 'Cannot reach the daemon.' });
        await settle();
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('The session could not be read. Cannot reach the daemon.');
        expect(title()).toBe('Session');
        expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument();
    });

    it('B1.2: the state could not be read: no arc, the reason, and "Try again" reads the STATE', async () => {
        const { container } = render(MapView);
        stateAnswers.push({ kind: 'error', message: 'Cannot reach the daemon.' });
        await readSessionState();
        await settle();
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('The session could not be read. Cannot reach the daemon.');

        stateAnswers.push({ kind: 'ok', state: open(S1, 4) });
        rowAnswers.push(rows(S1, 4, [row(1, 'G4ABC', { gridsquare: 'IO91' })]));
        const before = stateReads;
        await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
        await settle();
        expect(stateReads).toBe(before + 1);
        expect(arcs(container)).toHaveLength(1);
    });

    it('B1.2: "Try again" waits while the read it sent is out: a second press sends nothing', async () => {
        render(MapView);
        stateAnswers.push({ kind: 'error', message: 'Cannot reach the daemon.' });
        await readSessionState();
        await settle();
        let answer!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answer = r)));
        const before = stateReads;
        const button = screen.getByRole('button', { name: 'Try again' });
        await fireEvent.click(button);
        await settle();
        expect(button).toBeDisabled();
        await fireEvent.click(button);
        await settle();
        expect(stateReads).toBe(before + 1);
        answer({ kind: 'ok', state: stateOf('none', 4) });
        await settle();
        expect(shown()).toBe('No session is open.');
    });

    it('B1.3: recovery pending: no rows, the ruled words, and no control', async () => {
        const { container } = render(MapView);
        await showing(stateOf('recovery_pending', 4, S2));
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe(
            'Session recovery is pending. Use the main window to continue or start a new session.'
        );
        expect(screen.queryByRole('button', { name: /Continue|New|Try again/ })).toBeNull();
    });

    it('B1.4: the archive being switched: no rows, and words saying so', async () => {
        const { container } = render(MapView);
        await showing(stateOf('archive_switching', 4));
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('The archive is being switched.');
    });

    it('B1.5: no session open: no rows, and words saying so', async () => {
        const { container } = render(MapView);
        await showing(stateOf('none', 4));
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('No session is open.');
    });

    it('B1.6: a first run: the ruled words, from the session’s state, and no control', async () => {
        const { container } = render(MapView);
        await showing(stateOf('setup_pending', 0));
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('Station Manager is not set up yet. Finish setup in the main window.');
        expect(screen.queryByRole('button')).toBeNull();
    });

    // codex-303: an ordinary refresh that fails leaves the gate clear, so the
    // state drawn before it is all the Map has. With nothing on screen to keep,
    // that state is not said as if it were still known.
    it('B1.7: after an empty list, the state could not be read again: the Map says so, and "Try again" reads the state', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), []);
        expect(shown()).toBe('No contacts in this session yet.');

        stateAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        sessionMayHaveChanged(); // operating_session.changed
        await settle();
        expect(shown()).toBe('The session could not be read.');
        expect(title()).toBe('Session');

        // While "Try again"'s read is out the Map still says it could not be
        // read: the empty list is not known again until the reply (codex-304).
        let answer!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answer = r)));
        rowAnswers.push(rows(S2, 5, [row(1, 'G4ABC', { gridsquare: 'IO91' })]));
        const before = stateReads;
        await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
        await settle();
        expect(stateReads).toBe(before + 1);
        expect(shown()).toBe('The session could not be read.');
        expect(screen.getByRole('button', { name: 'Try again' })).toBeDisabled();
        answer({ kind: 'ok', state: open(S2, 5) });
        await settle();
        expect(arcs(container)).toHaveLength(1);
    });

    it('B1.7: from no session, the state could not be read again: the Map says so, and "Try again" reads the state', async () => {
        const { container } = render(MapView);
        await showing(stateOf('none', 4));
        expect(shown()).toBe('No session is open.');

        stateAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        sessionMayHaveChanged();
        await settle();
        expect(shown()).toBe('The session could not be read.');

        // Not "No session is open." while "Try again"'s read is out (codex-304).
        let answer!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answer = r)));
        rowAnswers.push(rows(S2, 5, [row(1, 'G4ABC', { gridsquare: 'IO91' })]));
        const before = stateReads;
        await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
        await settle();
        expect(stateReads).toBe(before + 1);
        expect(shown()).toBe('The session could not be read.');
        expect(screen.getByRole('button', { name: 'Try again' })).toBeDisabled();
        answer({ kind: 'ok', state: open(S2, 5) });
        await settle();
        expect(arcs(container)).toHaveLength(1);
    });

    it('B1.7: with an arc on screen, the state could not be read again: the arc stays, said to be possibly out of date, and "Try again" reads the state and the rows', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);

        stateAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        sessionMayHaveChanged();
        await settle();
        expect(arcs(container)).toHaveLength(1);
        expect(shown()).toBe('These contacts may be out of date.');

        stateAnswers.push({ kind: 'ok', state: open(S1, 4) });
        rowAnswers.push(rows(S1, 4, [row(1, 'G4ABC', { gridsquare: 'PF95' })]));
        const [states, rowsRead] = [stateReads, rowReads];
        await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
        await settle();
        expect(stateReads).toBe(states + 1);
        expect(rowReads).toBe(rowsRead + 1);
        expect(arcs(container)[0].querySelector('title')?.textContent).toContain('PF95');
        expect(screen.queryByTestId('map-state')).toBeNull();
    });

    // codex-304: "Try again" waits for the read it sent, whether or not the
    // event stream is up; and with the stream not yet open, the first press
    // reads.
    it('B1.2, with the event stream not open: the first press reads, and a second waits for it', async () => {
        _resetSessionForTests({ streamOpen: false });
        wire();
        render(MapView);
        stateAnswers.push({ kind: 'error', message: 'Cannot reach the daemon.' });
        await readSessionState();
        await settle();
        const button = screen.getByRole('button', { name: 'Try again' });
        expect(button).toBeEnabled();

        let answer!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answer = r)));
        const before = stateReads;
        await fireEvent.click(button);
        await settle();
        expect(stateReads).toBe(before + 1);
        expect(button).toBeDisabled();
        await fireEvent.click(button);
        await settle();
        expect(stateReads).toBe(before + 1);
        answer({ kind: 'ok', state: stateOf('none', 4) });
        await settle();
        expect(shown()).toBe('No session is open.');
    });

    // A read of the rows given up when the session closed is not one "Try
    // again" waits for: nothing will answer it.
    it('B1.7, after a session closed while its contacts were being read: "Try again" is not held by that read', async () => {
        render(MapView);
        await showing(open(S1, 4), []);
        rowAnswers.push(new Promise<SessionRowsReadLike>(() => {})); // never answers
        refreshSessionRows(); // a contact changed: its rows are read
        await settle();
        stateAnswers.push({ kind: 'ok', state: stateOf('none', 5) });
        sessionMayHaveChanged(); // the session closed
        await settle();
        expect(shown()).toBe('No session is open.');

        stateAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        sessionMayHaveChanged();
        await settle();
        expect(shown()).toBe('The session could not be read.');
        expect(screen.getByRole('button', { name: 'Try again' })).toBeEnabled();
    });
});

// codex-305: the read that decides two answers in doubt is the gate's own. What
// it draws answers the questions the Session had counted when it was sent, and
// none counted after.
describe('MapView: the read that decides two answers in doubt (B1)', () => {
    // Codex's sequence: an arc on screen; a session change overlaps the Map
    // coming back into view; the first answer is recovery pending, the second
    // open at the same generation, and the gate's deciding read recovery pending.
    async function overlap(): Promise<{
        container: HTMLElement;
        before: number;
        answerDeciding: (a: SessionReadLike) => void;
    }> {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        const before = stateReads;
        let answerChange!: (a: SessionReadLike) => void;
        let answerShown!: (a: SessionReadLike) => void;
        let answerDeciding!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answerChange = r)));
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answerShown = r)));
        sessionMayHaveChanged(); // operating_session.changed
        sessionMayHaveChanged(); // the Map shown again
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answerDeciding = r)));
        answerChange({ kind: 'ok', state: stateOf('recovery_pending', 4, S1) });
        await settle();
        answerShown({ kind: 'ok', state: open(S1, 4) });
        await settle();
        expect(shown()).toBe(MAP_WORDS.reading); // the two disagree: withheld
        expect(stateReads).toBe(before + 3); // the deciding read is out
        return { container, before, answerDeciding };
    }

    it('B1.1: the deciding read draws recovery pending: the Map says so, with three reads and no click', async () => {
        const { container, before, answerDeciding } = await overlap();
        answerDeciding({ kind: 'ok', state: stateOf('recovery_pending', 4, S1) });
        await settle();
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe(MAP_WORDS.recovery);
        expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
        expect(stateReads).toBe(before + 3);
    });

    it('B1.1: a change heard of after the deciding read was sent stays open until its own read answers', async () => {
        const { answerDeciding } = await overlap();
        let answerLater!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answerLater = r)));
        sessionMayHaveChanged(); // after the deciding read was sent
        await settle();
        answerDeciding({ kind: 'ok', state: stateOf('recovery_pending', 4, S1) });
        await settle();
        expect(shown()).toBe(MAP_WORDS.recovery); // what had failed is answered
        answerLater({ kind: 'error', message: 'Service Unavailable' });
        await settle();
        expect(shown()).toBe(MAP_WORDS.unreadable); // the later change was not
        expect(screen.getByRole('button', { name: 'Try again' })).toBeEnabled();
    });
});

// codex-305: a read the stream's loss drops is not a failure, and the offline
// indicator says what is down. A read SENT during the outage that fails is one.
describe('MapView: a read of the state during an outage (B1.7)', () => {
    function loseStream(): void {
        recoveryStreamLost();
        sessionStreamLost();
    }

    it('from no session: a read sent after the loss fails, the Map says so, and "Try again" reads once while the stream is still down', async () => {
        render(MapView);
        await showing(stateOf('none', 4));
        expect(shown()).toBe(MAP_WORDS.none);
        loseStream();
        stateAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        sessionMayHaveChanged(); // the Map shown again during the outage
        await settle();
        expect(shown()).toBe(MAP_WORDS.unreadable);
        const button = screen.getByRole('button', { name: 'Try again' });
        expect(button).toBeEnabled();

        let answer!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answer = r)));
        const before = stateReads;
        await fireEvent.click(button);
        await settle();
        expect(stateReads).toBe(before + 1);
        expect(button).toBeDisabled();
        expect(shown()).toBe(MAP_WORDS.unreadable);
        await fireEvent.click(button);
        await settle();
        expect(stateReads).toBe(before + 1);
        answer({ kind: 'ok', state: stateOf('none', 4) });
        await settle();
        expect(shown()).toBe(MAP_WORDS.none);
    });

    it('from an empty open session: a read sent after the loss fails, and the Map says so', async () => {
        render(MapView);
        await showing(open(S1, 4), []);
        expect(shown()).toBe(MAP_WORDS.empty);
        loseStream();
        stateAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        sessionMayHaveChanged();
        await settle();
        expect(shown()).toBe(MAP_WORDS.unreadable);
        expect(screen.getByRole('button', { name: 'Try again' })).toBeEnabled();
    });

    it('a read out when the stream is lost is dropped, not failed: the Map keeps what it showed', async () => {
        render(MapView);
        await showing(stateOf('none', 4));
        let answer!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answer = r)));
        sessionMayHaveChanged();
        await settle();
        loseStream();
        answer({ kind: 'error', message: 'Service Unavailable' });
        await settle();
        expect(shown()).toBe(MAP_WORDS.none);
        expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
    });

    // The clean-room review of 859f1272: the two reads out at once. The one
    // sent before the loss is dropped; the one sent during the outage fails.
    // The failure is said whichever of them ends last.
    for (const last of ['the older read', 'the failed read'] as const) {
        it(`a read sent during the outage fails while one sent before the loss is out: the Map says so, ${last} ending last`, async () => {
            render(MapView);
            await showing(stateOf('none', 4));
            let older!: (a: SessionReadLike) => void;
            stateAnswers.push(new Promise<SessionReadLike>((r) => (older = r)));
            sessionMayHaveChanged(); // sent with the stream up
            await settle();
            loseStream();
            let failing!: (a: SessionReadLike) => void;
            stateAnswers.push(new Promise<SessionReadLike>((r) => (failing = r)));
            sessionMayHaveChanged(); // the Map shown again during the outage
            await settle();
            const first = last === 'the older read' ? failing : older;
            const second = last === 'the older read' ? older : failing;
            const answerOf = (f: typeof older): SessionReadLike =>
                f === failing
                    ? { kind: 'error', message: 'Service Unavailable' }
                    : { kind: 'ok', state: stateOf('none', 4) };
            first(answerOf(first));
            await settle();
            second(answerOf(second));
            await settle();
            expect(shown()).toBe(MAP_WORDS.unreadable);
            expect(screen.getByRole('button', { name: 'Try again' })).toBeEnabled();
        });
    }
});

// codex-304: the event stream can open before the boot has proven the archive.
// The read its opening sends is then refused by the gate (nothing read before
// the proof is drawn), and the load's read, sent at the proof, is the one that
// answers. Whichever of the two answers first, the Map shows what it answered,
// with one read of the state each.
describe('MapView: the stream open before the archive is proven (B1)', () => {
    const cases: Array<[string, SessionStateLike, string]> = [
        ['setup pending', stateOf('setup_pending', 1), MAP_WORDS.setup],
        ['recovery pending', stateOf('recovery_pending', 1, S1), MAP_WORDS.recovery],
        ['no session', stateOf('none', 1), MAP_WORDS.none],
        ['the archive being switched', stateOf('archive_switching', 1), MAP_WORDS.switching],
        ['an open session', open(S1, 1), MAP_WORDS.empty],
    ];
    for (const order of ['first', 'last'] as const) {
        for (const [name, state, words] of cases) {
            it(`${name}, the opening's read answered ${order}`, async () => {
                _resetSessionForTests({ streamOpen: false });
                bound = null;
                wire();
                render(MapView);
                let early!: (a: SessionReadLike) => void;
                stateAnswers.push(new Promise<SessionReadLike>((r) => (early = r)));
                recoveryStreamOpened(); // the stream opens: the gate first, as main.ts has it
                sessionStreamReopened();
                await settle();
                if (order === 'first') {
                    early({ kind: 'ok', state });
                    await settle();
                }
                bound = TEST_ARCHIVE; // the boot has proven the archive
                stateAnswers.push({ kind: 'ok', state });
                if (state.session !== null && state.state === 'open') {
                    rowAnswers.push(rows(state.session.id, 1, []));
                }
                await sessionArchiveProven();
                if (order === 'last') early({ kind: 'ok', state });
                await settle();
                expect(shown()).toBe(words);
                expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
                expect(stateReads).toBe(2);
            });
        }
    }
});

describe('MapView: whether the contacts are known (B2)', () => {
    it('B2.1: the contacts being read for the first time: no arc, and words saying so', async () => {
        let release!: (a: SessionRowsReadLike) => void;
        rowAnswers.push(new Promise<SessionRowsReadLike>((r) => (release = r)));
        const { container } = render(MapView);
        await showing(open(S1, 4));
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe("Reading the session's contacts…");
        release(rows(S1, 4, [row(1, 'G4ABC', { gridsquare: 'IO91' })]));
        await settle();
        expect(arcs(container)).toHaveLength(1);
    });

    it('B2.2: read, and none: an empty map, and words saying so', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), []);
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('No contacts in this session yet.');
        expect(container.querySelector('[data-testid="origin"]')).not.toBeNull(); // the map is there
    });

    it('B2.3: a read fails with no rows on screen, after an empty list: the reason, and "Try again" reads the rows', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), []);
        // A contact joins; the read that follows fails.
        rowAnswers.push({ kind: 'error', message: 'The daemon is busy.' });
        const { refreshSessionRows } = await import('../operate/session.svelte');
        refreshSessionRows();
        await settle();
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe("The session's contacts could not be read. The daemon is busy.");

        rowAnswers.push(rows(S1, 4, [row(1, 'G4ABC', { gridsquare: 'IO91' })]));
        const before = rowReads;
        await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
        await settle();
        expect(rowReads).toBe(before + 1);
        expect(arcs(container)).toHaveLength(1);
    });

    it('B2.4: a read fails with rows on screen: they stay, said to be possibly out of date, with no reason', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        handlers?.onOpen?.(); // the stream is up: this is not an outage
        rowAnswers.push({ kind: 'error', message: 'The daemon is busy.' });
        const { refreshSessionRows } = await import('../operate/session.svelte');
        refreshSessionRows();
        await settle();
        expect(arcs(container)).toHaveLength(1);
        expect(shown()).toBe('These contacts may be out of date.');
        expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument();
    });

    // codex-305: the rows on screen are still the ones that could not be
    // refreshed while "Try again" reads them; the warning goes when they answer.
    it('B2.4: the warning stays while "Try again" reads the rows, and after a second failure; it goes when they answer', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        handlers?.onOpen?.();
        rowAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        refreshSessionRows();
        await settle();
        expect(shown()).toBe(MAP_WORDS.stale);

        let answer!: (a: SessionRowsReadLike) => void;
        rowAnswers.push(new Promise<SessionRowsReadLike>((r) => (answer = r)));
        const button = screen.getByRole('button', { name: 'Try again' });
        await fireEvent.click(button);
        await settle();
        expect(shown()).toBe(MAP_WORDS.stale);
        expect(button).toBeDisabled();
        answer({ kind: 'error', message: 'Service Unavailable' });
        await settle();
        expect(shown()).toBe(MAP_WORDS.stale);

        rowAnswers.push(rows(S1, 4, [row(1, 'G4ABC', { gridsquare: 'IO91' })]));
        await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
        await settle();
        expect(arcs(container)).toHaveLength(1);
        expect(screen.queryByTestId('map-state')).toBeNull();

        // Answered: a later change read as usual says nothing (B2.5).
        rowAnswers.push(new Promise<SessionRowsReadLike>(() => {}));
        refreshSessionRows();
        await settle();
        expect(session.behind).toBe(true);
        expect(screen.queryByTestId('map-state')).toBeNull();
    });

    it('B1.7, with an arc on screen: the warning stays while "Try again" reads the state', async () => {
        render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        stateAnswers.push({ kind: 'error', message: 'Service Unavailable' });
        sessionMayHaveChanged();
        await settle();
        expect(shown()).toBe(MAP_WORDS.stale);

        let answer!: (a: SessionReadLike) => void;
        stateAnswers.push(new Promise<SessionReadLike>((r) => (answer = r)));
        rowAnswers.push(rows(S1, 4, [row(1, 'G4ABC', { gridsquare: 'IO91' })]));
        await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
        await settle();
        expect(shown()).toBe(MAP_WORDS.stale);
        answer({ kind: 'ok', state: open(S1, 4) });
        await settle();
        expect(screen.queryByTestId('map-state')).toBeNull();
    });

    it('B2.5: while a read is under way after a change, the rows stay and nothing is said', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        rowAnswers.push(new Promise<SessionRowsReadLike>(() => {}));
        const { refreshSessionRows } = await import('../operate/session.svelte');
        refreshSessionRows();
        await settle();
        expect(session.behind).toBe(true);
        expect(arcs(container)).toHaveLength(1);
        expect(screen.queryByTestId('map-state')).toBeNull();
    });
});

describe('MapView: coming back after being hidden (C5)', () => {
    async function comeBack(): Promise<void> {
        Object.defineProperty(document, 'hidden', { configurable: true, value: true });
        document.dispatchEvent(new Event('visibilitychange'));
        Object.defineProperty(document, 'hidden', { configurable: true, value: false });
        document.dispatchEvent(new Event('visibilitychange'));
        await settle();
    }

    it('the same session and generation: the rows are read again, and an edit and a deletion show', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [
            row(1, 'G4ABC', { gridsquare: 'IO91' }),
            row(2, 'ZS6DX', { gridsquare: 'KG44' }),
        ]);
        // While hidden: one edited (another place), one deleted. No event came.
        stateAnswers.push({ kind: 'ok', state: open(S1, 4) });
        rowAnswers.push(rows(S1, 4, [row(1, 'G4ABC', { gridsquare: 'PF95' })]));
        await comeBack();
        expect(arcs(container)).toHaveLength(1);
        expect(arcs(container)[0].querySelector('title')?.textContent).toContain('PF95');
    });

    it('from a Map that showed no session: the state is found, and then its rows', async () => {
        const { container } = render(MapView);
        await showing(stateOf('none', 4));
        stateAnswers.push({ kind: 'ok', state: open(S2, 5) });
        rowAnswers.push(rows(S2, 5, [row(3, 'K1ABC', { gridsquare: 'FN42' })]));
        await comeBack();
        expect(arcs(container)).toHaveLength(1);
    });

    it('the session changed while hidden: the Map shows the new one', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        stateAnswers.push({ kind: 'ok', state: open(S2, 5) });
        rowAnswers.push(rows(S2, 5, []));
        await comeBack();
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe('No contacts in this session yet.');
    });

    it('going hidden reads nothing', async () => {
        render(MapView);
        await showing(open(S1, 4), []);
        const before = stateReads;
        Object.defineProperty(document, 'hidden', { configurable: true, value: true });
        document.dispatchEvent(new Event('visibilitychange'));
        await settle();
        expect(stateReads).toBe(before);
    });
});

describe('MapView: the band filter', () => {
    const three = (): SessionRowLike[] => [
        row(1, 'G4ABC', { gridsquare: 'IO91' }),
        row(2, 'ZS6DX', { gridsquare: 'KG44', band: '40m' }),
        row(3, 'VK3XX', { gridsquare: 'QF22' }),
    ];
    const pick = (band: string): void => {
        const sel = screen.getByLabelText<HTMLSelectElement>('Band');
        sel.value = band;
        sel.dispatchEvent(new Event('change', { bubbles: true }));
        flushSync();
    };

    it('defaults to All; a band shows only its arcs, and the counts say so', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), three());
        expect(screen.getByLabelText<HTMLSelectElement>('Band').value).toBe('');
        expect(arcs(container)).toHaveLength(3);
        pick('40m');
        expect(arcs(container)).toHaveLength(1);
        expect(count()).toBe('3 contacts · 3 on the map · 1 on 40m');
        pick('15m');
        expect(arcs(container)).toHaveLength(0);
        expect(count()).toBe('3 contacts · 3 on the map · 0 on 15m');
    });

    it('the options are the configured bands, including ones with no contact', async () => {
        render(MapView);
        await showing(open(S1, 4), three());
        const opts = [...screen.getByLabelText<HTMLSelectElement>('Band').options].map(
            (o) => o.value
        );
        expect(opts).toEqual(['', '15m', '20m', '40m']);
    });

    it('the legend describes what is shown', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), three());
        pick('40m');
        const legend = container.querySelector('[data-testid="legend"]')?.textContent ?? '';
        expect(legend).toContain('40m');
        expect(legend).not.toContain('20m');
    });
});

describe('MapView: several contacts with one station', () => {
    it('draws distinguishable arcs that still share both ends', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [
            row(2, 'CX6TU', { gridsquare: 'GF25', band: '40m' }),
            row(1, 'CX6TU', { gridsquare: 'GF25', band: '80m' }),
        ]);
        const ds = arcs(container).map((a) => a.querySelector('path')?.getAttribute('d') ?? '');
        expect(ds).toHaveLength(2);
        expect(ds[0]).not.toBe(ds[1]);
        const ends = (d: string): [string, string] => {
            const pts = d.match(/-?\d+(?:\.\d+)?,-?\d+(?:\.\d+)?/g) ?? [];
            return [pts[0] ?? '', pts.at(-1) ?? ''];
        };
        expect(ends(ds[0])).toEqual(ends(ds[1]));
    });
});

describe('MapView: the station configuration', () => {
    it('is the one the page booted with: the Map does not read it again', async () => {
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        await settle();
        expect(arcs(container)).toHaveLength(1);
        expect(configReads).toBe(0);
    });

    it('could not be read: where the session’s contacts would be drawn the Map says so, and draws nothing', async () => {
        setMapStation({ configOk: false, grid: '', bandColors: {} });
        const { container } = render(MapView);
        await showing(open(S1, 4), [row(1, 'G4ABC', { gridsquare: 'IO91' })]);
        expect(arcs(container)).toHaveLength(0);
        expect(shown()).toBe(
            "The station's configuration could not be read, so the Map cannot draw."
        );
    });

    // codex-303: a configuration that could not be read says nothing of the
    // session, and nothing of the event stream.
    it('could not be read: the session’s state is still said, and the live indicator follows the stream', async () => {
        setMapStation({ configOk: false, grid: '', bandColors: {} });
        render(MapView);
        await showing(stateOf('recovery_pending', 4, S2));
        expect(shown()).toBe(
            'Session recovery is pending. Use the main window to continue or start a new session.'
        );
        handlers?.onOpen?.();
        flushSync();
        expect(screen.getByTestId('live-dot').parentElement?.textContent?.trim()).toBe('live');
    });
});
