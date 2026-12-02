// W-0029 part 7 at the PRODUCTION BOUNDARY (codex-305): a read of the state
// during an outage of the event stream. A read that was out when the stream was
// lost is DROPPED: whatever it answers says nothing now, the offline indicator
// says what is down, and the Map keeps what it showed. A read SENT during the
// outage that fails has failed: the Map says the session could not be read, and
// "Try again" reads once while the stream is still down. From an empty open
// session, one of Codex's two cases. The real main.ts, with only the transport
// stubbed; one sequence, in order.
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { screen, fireEvent } from '@testing-library/svelte';
import { session } from './lib/operate/session.svelte';
import { shellStream } from './test/mainHarness';
import { MAP_WORDS } from './lib/map/mapWords';
import {
    S_OPEN,
    STATE,
    ROWS,
    sessionState,
    members,
    ok,
    daemonWith,
    boot,
    deferred,
    stateReads,
    WAIT,
    TEST_LIMIT,
} from './test/sessionControls';

const daemon = daemonWith({
    [STATE]: ok(sessionState(S_OPEN, 4)),
    [ROWS]: ok(members(S_OPEN, 4, [])),
});

const said = (): string =>
    (document.querySelector('[data-testid="map-state"]')?.textContent ?? '').trim();
const shownAgain = (): boolean => document.dispatchEvent(new Event('visibilitychange'));

describe('main.ts on the Map route: a read of the state during an outage', () => {
    beforeAll(async () => {
        (daemon.config as Record<string, unknown>).logging_station = {
            station_callsign: '7Q5MLV',
            my_gridsquare: 'KH74',
        };
        await boot(daemon, 'map');
        await vi.waitFor(() => expect(said()).toBe(MAP_WORDS.empty), WAIT);
    }, TEST_LIMIT);
    afterAll(() => vi.unstubAllGlobals());

    it(
        'a read out when the stream is lost is dropped: the Map keeps what it showed',
        async () => {
            const held = deferred();
            daemon.routes[STATE] = {
                status: 503,
                body: { code: 'unavailable', message: 'the session could not be read' },
                hold: held.promise,
            };
            const before = stateReads(daemon);
            shownAgain();
            await vi.waitFor(() => expect(stateReads(daemon)).toBe(before + 1), WAIT);
            shellStream().emit('error'); // the stream is lost while that read is out
            held.release();
            await vi.waitFor(() => expect(session.reading).toBe(false), WAIT);
            expect(said()).toBe(MAP_WORDS.empty);
            expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
        },
        TEST_LIMIT
    );

    it(
        'a read sent during the outage that fails: the Map says so, and "Try again" reads once while the stream is still down',
        async () => {
            daemon.routes[STATE] = {
                status: 503,
                body: { code: 'unavailable', message: 'the session could not be read' },
            };
            const before = stateReads(daemon);
            shownAgain();
            await vi.waitFor(() => expect(said()).toBe(MAP_WORDS.unreadable), WAIT);
            expect(stateReads(daemon)).toBe(before + 1);
            const button = screen.getByRole('button', { name: 'Try again' });
            expect(button).toBeEnabled();

            const held = deferred();
            daemon.routes[STATE] = ok(sessionState(S_OPEN, 4), held.promise);
            await fireEvent.click(button);
            await vi.waitFor(() => expect(stateReads(daemon)).toBe(before + 2), WAIT);
            expect(button).toBeDisabled();
            expect(said()).toBe(MAP_WORDS.unreadable);
            await fireEvent.click(button);
            expect(stateReads(daemon)).toBe(before + 2);

            held.release();
            await vi.waitFor(() => expect(said()).toBe(MAP_WORDS.empty), WAIT);
            expect(stateReads(daemon)).toBe(before + 2);
        },
        TEST_LIMIT
    );
});
