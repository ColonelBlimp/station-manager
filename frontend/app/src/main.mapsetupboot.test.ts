// The FIRST RUN on the map route (W-0029 part 7, D1; the operator's ruling of
// 2026-11-28). Until then a map-route tab awaiting setup was not a settled Map
// tab: the welcome card covered the route and its "Open Settings" exit rendered
// the shell, which with CAT enabled needed the rig stream (7126ab64 review P2).
// The Map is now a window into the session: in a first run it shows no setup
// card, so no way into the shell, and it opens no rig stream.
//
// And it follows setup finished in the main window (codex-303): the daemon
// opens a session at that save and announces it, and the Map shows it, on
// /map, with the rig stream still closed. The real main.ts, with only the
// transport stubbed.
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { socketFor } from './test/fakeSocket';
import {
    S_OPEN,
    STATE,
    ROWS,
    LOGBOOK,
    sessionState,
    member,
    members,
    ok,
    daemonWith,
    boot,
    event,
    WAIT,
    TEST_LIMIT,
} from './test/sessionControls';

// A first run: no callsign and no default logbook, with CAT enabled (a shell
// would open the rig stream).
const daemon = daemonWith({
    [STATE]: ok(sessionState(null, 0, { state: 'setup_pending' })),
});
daemon.config = {
    setup_complete: false,
    bridge: { enabled: true, driver: 'ftdx10', rig_name: 'FTdx10' },
};
// The daemon's identity names no default before setup.
const archive = (daemon.version as { archive: Record<string, unknown> }).archive;
delete archive.default_logbook_uuid;

const said = (): string =>
    (document.querySelector('[data-testid="map-state"]')?.textContent ?? '').trim();

describe('main.ts: the Map in a first run stays the Map', () => {
    beforeAll(() => boot(daemon, 'map'), TEST_LIMIT);
    afterAll(() => vi.unstubAllGlobals());

    it(
        'says setup is done in the main window, with no setup card, no rig stream and no count read',
        async () => {
            await vi.waitFor(
                () =>
                    expect(said()).toBe(
                        'Station Manager is not set up yet. Finish setup in the main window.'
                    ),
                WAIT
            );
            expect(document.body.textContent).not.toContain('Welcome to Station Manager');
            expect(socketFor('/v1/events/ws')).toBeDefined();
            expect(socketFor('/v1/rig/events/ws')).toBeUndefined();
            expect(daemon.sent.map((s) => s.url)).not.toContain('/v1/logbook/1/count');
        },
        TEST_LIMIT
    );

    it(
        'shows the session opened when setup is finished in the main window, and stays the Map',
        async () => {
            // The main window's save: the daemon is set up, opens a session for
            // the app's lifetime, and announces it.
            daemon.config = {
                setup_complete: true,
                logging_station: { station_callsign: '7Q5MLV' },
                default_logbook: { id: 1, uuid: LOGBOOK, name: 'Default', callsign: '7Q5MLV' },
                bridge: { enabled: true, driver: 'ftdx10', rig_name: 'FTdx10' },
            };
            archive.default_logbook_uuid = LOGBOOK;
            daemon.routes[STATE] = ok(sessionState(S_OPEN, 1));
            daemon.routes[ROWS] = ok(members(S_OPEN, 1, []));
            event('operating_session.changed', { generation: 1 });

            await vi.waitFor(() => expect(said()).toBe('No contacts in this session yet.'), WAIT);
            daemon.routes[ROWS] = ok(members(S_OPEN, 1, [member(1, 'G4ABC')]));
            event('qso.stored', { qso_uuid: 'x', logbook_id: 1, operating_session_id: S_OPEN });
            await vi.waitFor(
                () =>
                    expect(document.querySelector('[data-testid="map-count"]')?.textContent).toBe(
                        "1 contact · none can be drawn: the station's grid is not set"
                    ),
                WAIT
            );
            // The router is imported only now: it reads the path when it loads.
            const { router } = await import('./lib/router.svelte');
            expect(router.view).toBe('map');
            expect(window.location.pathname).toBe('/map');
            expect(socketFor('/v1/rig/events/ws')).toBeUndefined();
            expect(document.body.textContent).not.toContain('Welcome to Station Manager');
        },
        TEST_LIMIT
    );
});
