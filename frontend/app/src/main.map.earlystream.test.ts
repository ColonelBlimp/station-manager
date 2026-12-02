// W-0029 part 7 at the PRODUCTION BOUNDARY (codex-304): the shell's event
// stream can open before the boot has proven the archive. The read of the
// state its opening sends is then refused by the gate (nothing read before the
// proof is drawn); the load's read, sent at the proof, is the one that answers.
// What it draws answers the questions counted when it was sent, the opening's
// among them, so the Map knows the state it drew (codex-305): here the recovery
// question, with the opening's read answering after it. Both orders
// of the two answers, for every state, are in MapView.svelte.test.ts; this
// file holds the wiring in main.ts. The real main.ts, with only the transport
// stubbed.
import { describe, it, expect, afterAll, vi } from 'vitest';
import { screen } from '@testing-library/svelte';
import { session } from './lib/operate/session.svelte';
import { socketFor } from './test/fakeSocket';
import { shellStream } from './test/mainHarness';
import { MAP_WORDS } from './lib/map/mapWords';
import {
    S_OPEN,
    STATE,
    pendingState,
    ok,
    daemonWith,
    boot,
    deferred,
    stateReads,
    WAIT,
    TEST_LIMIT,
} from './test/sessionControls';

const config = deferred();
const opening = deferred();
const daemon = daemonWith({
    // The first read of the state is the opening's, held; the second the load's.
    [STATE]: [ok(pendingState(S_OPEN, 3), opening.promise), ok(pendingState(S_OPEN, 3))],
});
daemon.configHold = config.promise; // the boot's bracket cannot finish yet

const said = (): string =>
    (document.querySelector('[data-testid="map-state"]')?.textContent ?? '').trim();

describe('main.ts on the Map route: the stream open before the archive is proven', () => {
    afterAll(() => vi.unstubAllGlobals());

    it(
        "says the recovery question's words from the load's read, and keeps them when the opening's read answers after it",
        async () => {
            const booted = boot(daemon, 'map', false);
            await vi.waitFor(() => expect(socketFor('/v1/events/ws')).toBeDefined(), WAIT);
            shellStream().emit('open');
            await vi.waitFor(() => expect(stateReads(daemon)).toBe(1), WAIT);

            config.release(); // the boot proves the archive
            await booted;
            await vi.waitFor(() => expect(said()).toBe(MAP_WORDS.recovery), WAIT);
            expect(stateReads(daemon)).toBe(2);

            opening.release(); // the opening's read answers last
            await vi.waitFor(() => expect(session.reading).toBe(false), WAIT);
            expect(said()).toBe(MAP_WORDS.recovery);
            expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
            expect(stateReads(daemon)).toBe(2);
        },
        TEST_LIMIT
    );
});
