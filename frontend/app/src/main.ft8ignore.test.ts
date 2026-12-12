// W-0029 part 9 at the PRODUCTION BOUNDARY: the real main.ts wires the panel's Ignore
// to POST /v1/ft8/cq/hold/ignore and turns the daemon's answer into what the panel
// says. The daemon's verdict is carried as it came (criterion C1). Only
// `ft8_hold_stale` is the stale refusal (C2): any other refusal keeps the daemon's own
// words, so an Ignore refused for another reason is never told "the hold changed".
import { describe, it, expect, beforeAll, afterAll, vi } from 'vitest';
import { ignoreHold, type Ft8HeldRepeat } from './lib/operate/ft8.svelte';
import {
    STATE,
    ROWS,
    CLOSED,
    sessionState,
    members,
    closedList,
    ok,
    daemonWith,
    boot,
    sentTo,
    TEST_LIMIT,
} from './test/sessionControls';

const IGNORE = 'POST /v1/ft8/cq/hold/ignore';
const daemon = daemonWith(
    {
        [STATE]: ok(sessionState(null, 4)),
        [ROWS]: ok(members(null, 4, [])),
        [CLOSED]: ok(closedList(4, [])),
        'POST /v1/ft8/claim': ok({ mode: 'FT8' }),
    },
    true
);
const HELD: Ft8HeldRepeat = {
    call: 'JE1TRF',
    grid: 'PM95',
    snr: -12,
    band: '12m',
    mode: 'FT8',
    submode: '',
    reason: 'worked_before',
    holdId: 7,
    runId: 'run-1',
};

describe('main.ts, FT8 view: Ignore on a repeat hold', () => {
    beforeAll(() => boot(daemon, 'ft8'), TEST_LIMIT);
    afterAll(() => {
        vi.unstubAllGlobals();
        window.localStorage.removeItem('sm-op-mode');
    });

    it('names the hold, and reads what the daemon did', async () => {
        daemon.routes[IGNORE] = ok({ outcome: 'declined', call: 'JE1TRF' });
        expect(await ignoreHold(HELD)).toEqual({ ok: true, outcome: 'declined', call: 'JE1TRF' });
        daemon.routes[IGNORE] = ok({ outcome: 'bypassed', call: 'JE1TRF' });
        expect(await ignoreHold(HELD)).toEqual({ ok: true, outcome: 'bypassed', call: 'JE1TRF' });

        const sent = sentTo(daemon, 'POST', '/v1/ft8/cq/hold/ignore');
        expect(sent).toHaveLength(2);
        expect(JSON.parse(sent[0].body ?? '')).toEqual({
            run_id: 'run-1',
            hold_id: 7,
            call: 'JE1TRF',
            band: '12m',
            mode: 'FT8',
            submode: '',
        });
    });

    it('marks only ft8_hold_stale as the stale refusal', async () => {
        daemon.routes[IGNORE] = {
            status: 409,
            body: { code: 'ft8_hold_stale', message: 'the hold named is not standing' },
        };
        expect(await ignoreHold(HELD)).toEqual({
            ok: false,
            stale: true,
            message: 'the hold named is not standing',
        });

        daemon.routes[IGNORE] = {
            status: 400,
            body: { code: 'invalid_field_value', message: 'hold_id is required' },
        };
        expect(await ignoreHold(HELD)).toEqual({
            ok: false,
            stale: false,
            message: 'hold_id is required',
        });

        daemon.routes[IGNORE] = {
            status: 503,
            body: { code: 'ft8_unavailable', message: 'FT8 is not running' },
        };
        expect(await ignoreHold(HELD)).toEqual({
            ok: false,
            stale: false,
            message: 'FT8 is not running',
        });
    });
});
