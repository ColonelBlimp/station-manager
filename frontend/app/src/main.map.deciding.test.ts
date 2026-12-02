// W-0029 part 7 at the PRODUCTION BOUNDARY (codex-305): two answers of one
// generation disagree, and the recovery gate sends a read of its own to decide.
// What that read draws answers the questions the Session had counted when it
// was SENT, so the Map ends on the state it drew, not on "could not be read".
// Codex's sequence: an arc on screen; a session change overlaps the Map coming
// back into view; the first answer is recovery pending, the second open at the
// same generation, and the deciding read recovery pending. Three reads of the
// state, and no click. The real main.ts, with only the transport stubbed.
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { screen } from '@testing-library/svelte';
import { recovery } from './lib/recovery.svelte';
import { MAP_WORDS } from './lib/map/mapWords';
import {
    S_OPEN,
    STATE,
    ROWS,
    sessionState,
    pendingState,
    member,
    members,
    ok,
    daemonWith,
    boot,
    event,
    deferred,
    stateReads,
    WAIT,
    TEST_LIMIT,
} from './test/sessionControls';

const daemon = daemonWith({
    [STATE]: ok(sessionState(S_OPEN, 4)),
    [ROWS]: ok(
        members(S_OPEN, 4, [
            { ...(member(1, 'G4OPEN') as Record<string, unknown>), gridsquare: 'IO91' },
        ])
    ),
});

const said = (): string =>
    (document.querySelector('[data-testid="map-state"]')?.textContent ?? '').trim();
const arcs = (): number => document.querySelectorAll('[data-testid="arc"]').length;

describe('main.ts on the Map route: the read that decides two answers in doubt', () => {
    beforeAll(async () => {
        (daemon.config as Record<string, unknown>).logging_station = {
            station_callsign: '7Q5MLV',
            my_gridsquare: 'KH74',
        };
        await boot(daemon, 'map');
        await vi.waitFor(() => expect(arcs()).toBe(1), WAIT);
    }, TEST_LIMIT);
    afterAll(() => vi.unstubAllGlobals());

    it(
        'ends on the recovery instruction it drew, with three reads of the state and no click',
        async () => {
            const changed = deferred();
            const visible = deferred();
            daemon.routes[STATE] = [
                ok(pendingState(S_OPEN, 4), changed.promise),
                ok(sessionState(S_OPEN, 4), visible.promise),
                ok(pendingState(S_OPEN, 4)), // the deciding read
            ];
            const before = stateReads(daemon);

            event('operating_session.changed');
            document.dispatchEvent(new Event('visibilitychange')); // shown again
            await vi.waitFor(() => expect(stateReads(daemon)).toBe(before + 2), WAIT);

            changed.release(); // recovery pending
            await vi.waitFor(() => expect(said()).toBe(MAP_WORDS.recovery), WAIT);
            visible.release(); // open at the same generation: in doubt, and they disagree
            await vi.waitFor(() => expect(stateReads(daemon)).toBe(before + 3), WAIT);

            // From the gate's withholding, only the deciding read's state can show.
            await vi.waitFor(() => expect(recovery.status).toBe('question'), WAIT);
            await vi.waitFor(() => expect(said()).toBe(MAP_WORDS.recovery), WAIT);
            expect(arcs()).toBe(0);
            expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
            expect(stateReads(daemon)).toBe(before + 3);
        },
        TEST_LIMIT
    );
});
