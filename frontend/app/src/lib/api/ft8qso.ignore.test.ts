import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setArchiveBindingGate, setArchiveMismatchSink, setBoundArchive } from './archive-guard';
import { ignoreFt8Hold } from './ft8qso';

// Ignore of a repeat hold (W-0029 part 9): the request names the hold it was pressed
// on — the run and the hold, and the held station's call, band, mode and submode, as
// the ft8-qso frame carried them — and the daemon answers what it did.

const HOLD = {
    runId: '01900000-0000-7000-8000-000000000001',
    holdId: 7,
    call: 'JE1TRF',
    band: '12m',
    mode: 'FT8',
    submode: '',
};

let sent: { url: string; body: Record<string, unknown> }[];
let answer: { status: number; body: unknown };

beforeEach(() => {
    sent = [];
    answer = { status: 200, body: { outcome: 'bypassed', call: 'JE1TRF' } };
    setBoundArchive('01a163a7-0f04-7f69-85e9-255664b58d11');
    setArchiveBindingGate(() => false);
    setArchiveMismatchSink(() => {});
    vi.stubGlobal(
        'fetch',
        vi.fn((input: string, init?: RequestInit) => {
            const raw = typeof init?.body === 'string' ? init.body : '{}';
            sent.push({ url: input, body: JSON.parse(raw) as Record<string, unknown> });
            return Promise.resolve(
                new Response(JSON.stringify(answer.body), {
                    status: answer.status,
                    headers: { 'Content-Type': 'application/json' },
                })
            );
        })
    );
});

afterEach(() => {
    vi.unstubAllGlobals();
});

describe('ignoreFt8Hold', () => {
    it('names the hold on its own route, never /qso/next', async () => {
        await ignoreFt8Hold(HOLD);
        expect(sent).toHaveLength(1);
        expect(sent[0].url).toContain('/v1/ft8/cq/hold/ignore');
        expect(sent[0].body).toEqual({
            run_id: HOLD.runId,
            hold_id: 7,
            call: 'JE1TRF',
            band: '12m',
            mode: 'FT8',
            submode: '',
        });
    });

    it('reads what the daemon did', async () => {
        expect(await ignoreFt8Hold(HOLD)).toEqual({
            kind: 'ok',
            outcome: 'bypassed',
            call: 'JE1TRF',
        });
        answer = { status: 200, body: { outcome: 'declined', call: 'JE1TRF' } };
        expect(await ignoreFt8Hold(HOLD)).toEqual({
            kind: 'ok',
            outcome: 'declined',
            call: 'JE1TRF',
        });
    });

    it('passes the stale refusal through with its code', async () => {
        answer = {
            status: 409,
            body: { code: 'ft8_hold_stale', message: 'the hold changed' },
        };
        expect(await ignoreFt8Hold(HOLD)).toEqual({
            kind: 'validation',
            code: 'ft8_hold_stale',
            message: 'the hold changed',
        });
    });

    it('does not read an answer it does not understand as a verdict', async () => {
        answer = { status: 200, body: { outcome: 'maybe', call: 'JE1TRF' } };
        const got = await ignoreFt8Hold(HOLD);
        expect(got.kind).toBe('server');
    });
});
