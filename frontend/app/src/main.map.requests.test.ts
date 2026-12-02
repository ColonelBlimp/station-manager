// W-0029 part 7 at the PRODUCTION BOUNDARY (criterion D): the real main.ts on
// the Map route, with only the transport stubbed. A Map page changes nothing
// and reads only what it shows, or what proves what it shows: the build, the
// archive and default-logbook checks, the station's configuration, the event
// stream, the session's state and its members. Not the header's logbook count,
// the archive catalogue for a header selector it has not got, Continue's list,
// the count a recovery question it does not ask would state, or the logbook's
// contacts; no rig or FT8 stream; and no control, exit report or admission.
//
// Judged event by event, request by request (codex-303): a set of the paths
// asked for cannot tell a read that is needed from another read of the same
// path that is not.
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { FakeEventSource, shellStream } from './test/mainHarness';
import { socketFor } from './test/fakeSocket';
import { session } from './lib/operate/session.svelte';
import {
    S_OPEN,
    S_CLOSED,
    STATE,
    ROWS,
    CLOSED,
    sessionState,
    pendingState,
    member,
    members,
    closedList,
    uuid,
    ok,
    daemonWith,
    boot,
    event,
    reconnect,
    WAIT,
    TEST_LIMIT,
} from './test/sessionControls';

const daemon = daemonWith({
    [STATE]: ok(sessionState(S_OPEN, 4)),
    [ROWS]: ok(members(S_OPEN, 4, [member(1, 'G4OPEN')])),
    [CLOSED]: ok(closedList(4, [])),
    // What the earlier Map read: it must not be asked for.
    'GET /v1/logbook/1/qso': ok({ items: [], next_cursor: null }),
});

const VERSION = 'GET /v1/version';
const STATE_READ = 'GET /v1/operating-session';
const ROWS_READ = 'GET /v1/operating-session/members';

const sentSince = (from: number, to?: number): string[] =>
    daemon.sent
        .slice(from, to)
        .map((s) => `${s.method} ${s.url.split('?')[0]}`)
        .sort();

/** What the page sends for one event: exactly `expected`, and nothing more
 *  once it has been sent. */
async function sends(act: () => void | Promise<void>, expected: string[]): Promise<void> {
    const from = daemon.sent.length;
    await act();
    await vi.waitFor(() => expect(sentSince(from)).toEqual([...expected].sort()), WAIT);
    await vi.waitFor(() => expect(session.behind).toBe(false), WAIT);
    await new Promise((r) => setTimeout(r, 100));
    expect(sentSince(from)).toEqual([...expected].sort());
}

describe('main.ts on the Map route: what a Map page asks for', () => {
    let loaded = 0;
    beforeAll(async () => {
        await boot(daemon, 'map', false);
        await vi.waitFor(() => expect(session.qsos).toHaveLength(1), WAIT);
        await new Promise((r) => setTimeout(r, 100));
        loaded = daemon.sent.length;
    }, TEST_LIMIT);
    afterAll(() => vi.unstubAllGlobals());

    it('at the load: the build, the archive bracket with the configuration and the default check, the state once the archive is proven, and the rows of the session drawn', () => {
        expect(sentSince(0, loaded)).toEqual(
            [
                VERSION, // the build (the sidebar's footer and the title)
                VERSION, // the archive bracket, before…
                'GET /v1/config',
                'GET /v1/default-logbook',
                VERSION, // …and after
                STATE_READ,
                ROWS_READ,
            ].sort()
        );
    });

    it('when the stream opens: the state and the rows again (nothing was announced before it)', async () => {
        await sends(() => shellStream().emit('open'), [STATE_READ, ROWS_READ]);
    });

    it(
        'for each event, only the reads that show what it may have changed',
        async () => {
            // A contact joins the session shown; one is edited; one is deleted.
            await sends(
                () =>
                    event('qso.stored', {
                        qso_uuid: uuid(2),
                        logbook_id: 1,
                        operating_session_id: S_OPEN,
                    }),
                [ROWS_READ]
            );
            await sends(
                () => event('qso.updated', { qso_uuid: uuid(1), logbook_id: 1 }),
                [ROWS_READ]
            );
            await sends(
                () => event('qso.deleted', { qso_uuid: uuid(1), logbook_id: 1 }),
                [ROWS_READ]
            );
            // The session may have changed: its state, then (the same session)
            // its rows again.
            await sends(
                () => event('operating_session.changed', { generation: 4 }),
                [STATE_READ, ROWS_READ]
            );
            // The stream reopens: which archive, the state, the rows.
            await sends(() => reconnect(), [VERSION, STATE_READ, ROWS_READ]);

            // Recovery pending: the state, and no rows.
            daemon.routes[STATE] = ok(pendingState(S_CLOSED, 5));
            await sends(() => event('operating_session.changed', { generation: 5 }), [STATE_READ]);
            // A deletion then changes the count the main window's question
            // states, which the Map does not show: nothing is read.
            await sends(() => event('qso.deleted', { qso_uuid: uuid(3), logbook_id: 1 }), []);
        },
        TEST_LIMIT
    );

    it('sends nothing but reads, and opens the shell stream only', () => {
        expect(daemon.sent.filter((s) => s.method !== 'GET')).toEqual([]);
        expect(socketFor('/v1/events/ws')).toBeDefined();
        expect(socketFor('/v1/rig/events/ws')).toBeUndefined();
        expect(FakeEventSource.instances.filter((s) => s.url.includes('/v1/ft8'))).toEqual([]);
    });
});
