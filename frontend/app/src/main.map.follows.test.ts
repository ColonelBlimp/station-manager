// W-0029 part 7 at the PRODUCTION BOUNDARY (criterion C): the real main.ts on
// the Map route, with only the transport stubbed, judged on the arcs the Map
// draws. The Map draws the Session's rows, so it follows the session through
// every event part 6 follows: a contact logged elsewhere, an edit, a deletion,
// New, Continue (with a contact older than any time window), rows of another
// archive, and the stream reopening. One sequence, in order.
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { session } from './lib/operate/session.svelte';
import {
    ARCHIVE,
    S_OPEN,
    S_NEW,
    S_CLOSED,
    STATE,
    ROWS,
    sessionState,
    member,
    members,
    uuid,
    ok,
    daemonWith,
    boot,
    event,
    reconnect,
    stateReads,
    rowReads,
    WAIT,
    TEST_LIMIT,
} from './test/sessionControls';

const at = (
    n: number,
    call: string,
    gridsquare: string,
    over: Record<string, unknown> = {}
): unknown => ({
    ...(member(n, call) as Record<string, unknown>),
    gridsquare,
    ...over,
});

const daemon = daemonWith({
    [STATE]: ok(sessionState(S_OPEN, 4)),
    [ROWS]: ok(members(S_OPEN, 4, [at(1, 'G4OPEN', 'IO91')])),
});

const drawn = (): string[] =>
    [...document.querySelectorAll('[data-testid="arc"]')].map(
        (a) => a.getAttribute('data-key') ?? ''
    );
const tooltips = (): string[] =>
    [...document.querySelectorAll('[data-testid="arc"] title')].map((t) => t.textContent ?? '');

describe('main.ts on the Map route: the Map follows the session', () => {
    beforeAll(async () => {
        // The Map draws only with the station's grid (the arcs start there).
        (daemon.config as Record<string, unknown>).logging_station = {
            station_callsign: '7Q5MLV',
            my_gridsquare: 'KH74',
        };
        await boot(daemon, 'map');
    }, TEST_LIMIT);
    afterAll(() => vi.unstubAllGlobals());

    it('draws the open session’s contact', async () => {
        await vi.waitFor(() => expect(drawn()).toEqual([uuid(1)]), WAIT);
    });

    it('C1: a contact logged elsewhere appears with no reload', async () => {
        daemon.routes[ROWS] = ok(
            members(S_OPEN, 4, [at(2, 'K2FT8', 'FN31'), at(1, 'G4OPEN', 'IO91')])
        );
        event('qso.stored', { qso_uuid: uuid(2), logbook_id: 1, operating_session_id: S_OPEN });
        await vi.waitFor(() => expect(drawn().sort()).toEqual([uuid(1), uuid(2)].sort()), WAIT);
    });

    it('C2: an edit elsewhere moves its arc, and a deletion takes it away', async () => {
        daemon.routes[ROWS] = ok(
            members(S_OPEN, 4, [at(2, 'K2FT8', 'PF95'), at(1, 'G4OPEN', 'IO91')])
        );
        event('qso.updated', { qso_uuid: uuid(2), logbook_id: 1 });
        await vi.waitFor(() => expect(tooltips().join(' ')).toContain('PF95'), WAIT);

        daemon.routes[ROWS] = ok(members(S_OPEN, 4, [at(1, 'G4OPEN', 'IO91')]));
        event('qso.deleted', { qso_uuid: uuid(2), logbook_id: 1 });
        await vi.waitFor(() => expect(drawn()).toEqual([uuid(1)]), WAIT);
    });

    it('C3: New in the main window empties the Map to the new session', async () => {
        daemon.routes[STATE] = ok(sessionState(S_NEW, 5));
        daemon.routes[ROWS] = ok(members(S_NEW, 5, []));
        event('operating_session.changed', { archive_id: ARCHIVE, generation: 5 });
        await vi.waitFor(() => expect(session.sessionId).toBe(S_NEW), WAIT);
        await vi.waitFor(() => expect(session.rows).toBe('ok'), WAIT);
        expect(drawn()).toEqual([]);
        expect(document.querySelector('[data-testid="map-state"]')?.textContent).toBe(
            'No contacts in this session yet.'
        );
    });

    it('C3: Continue shows the continued session, a contact older than any window included', async () => {
        daemon.routes[STATE] = ok(sessionState(S_CLOSED, 6));
        daemon.routes[ROWS] = ok(
            members(S_CLOSED, 6, [
                at(7, 'VK3OLD', 'QF22', { qso_date: '20250102', time_on: '0815' }),
            ])
        );
        event('operating_session.changed', { archive_id: ARCHIVE, generation: 6 });
        await vi.waitFor(() => expect(drawn()).toEqual([uuid(7)]), WAIT);
    });

    it('C4: rows that name another archive are not drawn, and start the archive check', async () => {
        const OTHER = '01a1640f-815a-75e4-bae2-b9ef8d86f8c3';
        const identityReads = (): number =>
            daemon.sent.filter((s) => s.method === 'GET' && s.url === '/v1/version').length;
        const before = identityReads();
        daemon.routes[ROWS] = ok({
            archive_id: OTHER,
            generation: 6,
            session_id: S_CLOSED,
            members: [at(8, 'JA1OTHER', 'PM95')],
        });
        event('qso.updated', { qso_uuid: uuid(7), logbook_id: 1 });
        await vi.waitFor(() => expect(identityReads()).toBeGreaterThan(before), WAIT);
        expect(drawn()).not.toContain(uuid(8));
    });

    it('C5: the stream reopening reads the state and the rows again', async () => {
        daemon.routes[ROWS] = ok(
            members(S_CLOSED, 6, [
                at(9, 'ZS6BACK', 'KG44'),
                at(7, 'VK3OLD', 'QF22', { qso_date: '20250102', time_on: '0815' }),
            ])
        );
        const states = stateReads(daemon);
        const rowsRead = rowReads(daemon);
        await reconnect();
        await vi.waitFor(() => expect(drawn().sort()).toEqual([uuid(7), uuid(9)].sort()), WAIT);
        expect(stateReads(daemon)).toBeGreaterThan(states);
        expect(rowReads(daemon)).toBeGreaterThan(rowsRead);
    });
});
