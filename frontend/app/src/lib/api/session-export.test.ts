import { describe, it, expect, afterEach, vi } from 'vitest';
import { exportSessionAdif } from './session-export';
import { WRITE_TIMEOUT_MS } from './_helpers';

afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
});

// The open session the dialog names (W-0029 part 8).
const S = '01a1f83c-da20-7000-8000-0000000000a1';

function stubFetch(response: Response): void {
    vi.stubGlobal(
        'fetch',
        vi.fn(() => Promise.resolve(response))
    );
}

// safeFetch classifies a fired request timeout (name === 'TimeoutError') as
// network + timedOut; a plain rejection is a definite non-timeout failure.
const timeoutError = (): Error =>
    Object.assign(new Error('request timed out'), { name: 'TimeoutError' });

describe('exportSessionAdif', () => {
    it('returns the ADIF body + the daemon filename on 200', async () => {
        stubFetch(
            new Response('<EOH>\n<CALL:5>M0XYZ\n<EOR>', {
                status: 200,
                headers: {
                    'Content-Type': 'application/x-adif',
                    'Content-Disposition': 'attachment; filename="session-20260708-043012.adi"',
                },
            })
        );
        const out = await exportSessionAdif(S, ['a', 'b']);
        expect(out.kind).toBe('ok');
        if (out.kind === 'ok') {
            expect(out.filename).toBe('session-20260708-043012.adi');
            expect(out.body).toContain('<EOR>');
        }
    });

    // Slice 5 (W-0021 revision 3): the counts are accepted only when all three
    // headers are present and each is a non-negative integer; anything else is
    // null, never a guess.
    const withCounts = (h: Record<string, string>) =>
        new Response('<EOH>', { status: 200, headers: h });
    const ALL = {
        'X-SM-Requested-Count': '4',
        'X-SM-Exported-Count': '3',
        'X-SM-Omitted-Count': '1',
    };

    it('reads the three count headers', async () => {
        stubFetch(withCounts(ALL));
        const out = await exportSessionAdif(S, ['a']);
        expect(out.kind === 'ok' && out.counts).toEqual({ requested: 4, exported: 3, omitted: 1 });
    });

    it.each([
        ['a missing header', { ...ALL, 'X-SM-Omitted-Count': undefined }],
        ['a negative count', { ...ALL, 'X-SM-Omitted-Count': '-1' }],
        ['a fraction', { ...ALL, 'X-SM-Exported-Count': '2.5' }],
        ['a non-number', { ...ALL, 'X-SM-Requested-Count': 'four' }],
        ['an empty value', { ...ALL, 'X-SM-Requested-Count': '' }],
        ['a number with junk', { ...ALL, 'X-SM-Exported-Count': '3x' }],
    ])('%s gives no counts', async (_name, h) => {
        const headers = Object.fromEntries(
            Object.entries(h).filter((e): e is [string, string] => e[1] !== undefined)
        );
        stubFetch(withCounts(headers));
        const out = await exportSessionAdif(S, ['a']);
        expect(out.kind).toBe('ok');
        expect(out.kind === 'ok' && out.counts).toBeNull();
    });

    it('falls back to a generic filename when the header is absent', async () => {
        stubFetch(new Response('<EOH>', { status: 200 }));
        const out = await exportSessionAdif(S, ['a']);
        expect(out.kind === 'ok' && out.filename).toBe('session.adi');
    });

    // W-0029 part 8: the download is the Session's own route, and names the
    // session it is of. POST /v1/session/export is retired.
    it("POSTs to the Session's route, naming the session and the contacts", async () => {
        const f = vi.fn((_input: RequestInfo | URL, _init?: RequestInit) =>
            Promise.resolve(new Response('<EOH>', { status: 200 }))
        );
        vi.stubGlobal('fetch', f);
        await exportSessionAdif(S, ['a', 'b']);
        expect(f).toHaveBeenCalledTimes(1);
        expect(f.mock.calls[0][0]).toBe('/v1/operating-session/export');
        expect(JSON.parse(f.mock.calls[0][1]?.body as string)).toEqual({
            operating_session_id: S,
            uuids: ['a', 'b'],
        });
    });

    // The daemon's two refusals of a request that is not the open session's
    // are one outcome for the page: nothing was written, and the Session is
    // read again. Which one it was is kept.
    it.each(['operating_session_changed', 'not_session_member'])(
        'maps a 409 %s to session_changed',
        async (code) => {
            stubFetch(
                new Response(JSON.stringify({ code, message: 'refused' }), {
                    status: 409,
                    headers: { 'Content-Type': 'application/json' },
                })
            );
            const out = await exportSessionAdif(S, ['a']);
            expect(out).toEqual({ kind: 'session_changed', code, message: 'refused' });
        }
    );

    it('leaves a 409 of another code as it was', async () => {
        stubFetch(
            new Response(JSON.stringify({ code: 'something_else', message: 'no' }), {
                status: 409,
                headers: { 'Content-Type': 'application/json' },
            })
        );
        const out = await exportSessionAdif(S, ['a']);
        expect(out.kind).toBe('invalid');
    });

    it('maps a 400 no_qsos to its own kind', async () => {
        stubFetch(
            new Response(JSON.stringify({ code: 'no_qsos', message: 'none found' }), {
                status: 400,
                headers: { 'Content-Type': 'application/json' },
            })
        );
        const out = await exportSessionAdif(S, ['gone']);
        expect(out.kind).toBe('no_qsos');
    });

    it('is fail-soft on a network error', async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(() => Promise.reject(new TypeError('down')))
        );
        const out = await exportSessionAdif(S, ['a']);
        expect(out.kind).toBe('network');
    });

    // F-04b (ADR 0078): export archives a best-effort backup server-side, so a
    // timed-out export is ambiguous about that backup — carry timedOut so the
    // dialog says "outcome unknown; export again", never "Export failed".
    it('carries timedOut on a fired timeout', async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(() => Promise.reject(timeoutError()))
        );
        const out = await exportSessionAdif(S, ['a']);
        expect(out.kind).toBe('network');
        if (out.kind !== 'network') return;
        expect(out.timedOut).toBe(true);
    });

    it('leaves a generic (non-timeout) network failure without a timedOut marker', async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(() => Promise.reject(new TypeError('down')))
        );
        const out = await exportSessionAdif(S, ['a']);
        expect(out.kind).toBe('network');
        if (out.kind !== 'network') return;
        expect(out.timedOut).toBeUndefined();
    });

    // Export is a state-mutating write (it archives a backup), so it must use the
    // write-class timeout, not the read default (F-04b).
    it('POSTs with the write-class timeout, not the read default', async () => {
        const spy = vi.spyOn(AbortSignal, 'timeout');
        stubFetch(new Response('<EOH>', { status: 200 }));
        await exportSessionAdif(S, ['a']);
        expect(spy).toHaveBeenCalledWith(WRITE_TIMEOUT_MS);
    });
});
