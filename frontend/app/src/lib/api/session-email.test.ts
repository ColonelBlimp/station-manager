// F-04b (ADR 0078): a session-email send is the worst write to double-fire — a
// real message in a real inbox. A FIRED timeout is the ambiguous case the caller
// must steer with the shared "outcome unknown" lead, so the outcome must carry
// timedOut. A generic (non-timeout) network failure keeps its existing cautious
// wording and carries NO timedOut marker. safeFetch/readJsonBody are the real
// thing over a mocked fetch.

import { afterEach, describe, expect, it, vi } from 'vitest';
import { sendOperatingSessionEmail, sendSessionEmail } from './session-email';
import { EMAIL_TIMEOUT_MS } from './_helpers';

afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
});

const timeoutError = (): Error =>
    Object.assign(new Error('request timed out'), { name: 'TimeoutError' });

const REQ = { to: 'qsl@example.com', uuids: ['u-1'] };

describe('sendSessionEmail — F-04b timed-out ambiguity', () => {
    it('carries timedOut on a fired timeout', async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(() => Promise.reject(timeoutError()))
        );
        const out = await sendSessionEmail(REQ);
        expect(out.kind).toBe('network');
        if (out.kind !== 'network') return;
        expect(out.timedOut).toBe(true);
    });

    it('leaves a generic (non-timeout) network failure without a timedOut marker', async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(() => Promise.reject(new TypeError('connection refused')))
        );
        const out = await sendSessionEmail(REQ);
        expect(out.kind).toBe('network');
        if (out.kind !== 'network') return;
        expect(out.timedOut).toBeUndefined();
    });

    // Email keeps its own long window (it must outlast the daemon's SMTP ceiling);
    // F-04b does not change that.
    it('still POSTs with the email timeout, not the write default', async () => {
        const spy = vi.spyOn(AbortSignal, 'timeout');
        vi.stubGlobal(
            'fetch',
            vi.fn(() =>
                Promise.resolve(
                    new Response(JSON.stringify({ status: 'sent', emailed: ['u-1'], date: '' }), {
                        status: 200,
                        headers: { 'Content-Type': 'application/json' },
                    })
                )
            )
        );
        await sendSessionEmail(REQ);
        expect(spy).toHaveBeenCalledWith(EMAIL_TIMEOUT_MS);
    });
});

// Slice 5 (W-0021 revision 3): the dialog validates the partition itself; this
// layer only refuses to invent lists. Each of sent, omitted and emailed must be
// an array of strings, or `lists` is null. `emailed` keeps its lenient meaning
// for the Logbook's caller.
describe('sendSessionEmail — sent/omitted/emailed lists', () => {
    const reply = (body: unknown) =>
        vi.stubGlobal(
            'fetch',
            vi.fn(() =>
                Promise.resolve(
                    new Response(JSON.stringify(body), {
                        status: 200,
                        headers: { 'Content-Type': 'application/json' },
                    })
                )
            )
        );

    it('returns the three lists as sent', async () => {
        reply({ status: 'sent', sent: ['a', 'a'], omitted: ['b'], emailed: ['a'], date: '' });
        const out = await sendSessionEmail(REQ);
        expect(out.kind === 'sent' && out.lists).toEqual({
            sent: ['a', 'a'],
            omitted: ['b'],
            emailed: ['a'],
        });
    });

    it.each([
        ['no sent', { omitted: [], emailed: ['a'] }],
        ['no omitted', { sent: ['a'], emailed: ['a'] }],
        ['null emailed', { sent: ['a'], omitted: [], emailed: null }],
        ['a non-string entry', { sent: ['a', 7], omitted: [], emailed: ['a'] }],
        ['a string, not a list', { sent: 'a', omitted: [], emailed: ['a'] }],
    ])('%s gives no lists', async (_name, body) => {
        reply({ status: 'sent', date: '', ...body });
        const out = await sendSessionEmail(REQ);
        expect(out.kind).toBe('sent');
        expect(out.kind === 'sent' && out.lists).toBeNull();
    });
});

// W-0029 part 8: the Session's email is its own route and names the session;
// the Logbook's email of selected contacts keeps its route and names none.
describe('the two email routes', () => {
    const S = '01a1f83c-da20-7000-8000-0000000000a1';
    const answer = (status: number, body: unknown) => {
        const f = vi.fn((_input: RequestInfo | URL, _init?: RequestInit) =>
            Promise.resolve(
                new Response(JSON.stringify(body), {
                    status,
                    headers: { 'Content-Type': 'application/json' },
                })
            )
        );
        vi.stubGlobal('fetch', f);
        return f;
    };
    const sent = { status: 'sent', sent: ['u-1'], omitted: [], emailed: ['u-1'], date: '' };

    it("the Session's email POSTs to its route, naming the session", async () => {
        const f = answer(200, sent);
        const out = await sendOperatingSessionEmail(S, REQ);
        expect(out.kind).toBe('sent');
        expect(f.mock.calls[0][0]).toBe('/v1/operating-session/email');
        expect(JSON.parse(f.mock.calls[0][1]?.body as string)).toEqual({
            ...REQ,
            operating_session_id: S,
        });
    });

    it("the Logbook's email keeps its route and names no session", async () => {
        const f = answer(200, sent);
        await sendSessionEmail(REQ);
        expect(f.mock.calls[0][0]).toBe('/v1/session/email');
        expect(JSON.parse(f.mock.calls[0][1]?.body as string)).toEqual(REQ);
    });

    it.each(['operating_session_changed', 'not_session_member'])(
        "the Session's email maps a 409 %s to session_changed",
        async (code) => {
            answer(409, { code, message: 'refused' });
            const out = await sendOperatingSessionEmail(S, REQ);
            expect(out).toEqual({ kind: 'session_changed', code, message: 'refused' });
        }
    );

    it("the Session's email keeps every other answer as the Logbook's has it", async () => {
        answer(503, { code: 'mailer_disabled', message: 'off' });
        expect((await sendOperatingSessionEmail(S, REQ)).kind).toBe('mailer_disabled');
        answer(409, { code: 'something_else', message: 'no' });
        expect((await sendOperatingSessionEmail(S, REQ)).kind).toBe('invalid');
    });

    // codex-321: the daemon answers 503 for more than a disabled mailer (it is
    // busy, or shutting down). Only mailer_disabled says email is not set up.
    it.each([
        ['Logbook', (): Promise<{ kind: string }> => sendSessionEmail(REQ)],
        ['Session', (): Promise<{ kind: string }> => sendOperatingSessionEmail(S, REQ)],
    ] as const)("the %s's email reads only mailer_disabled as not configured", async (_, send) => {
        for (const code of ['server_busy', 'shutting_down', 'request_abandoned']) {
            answer(503, { code, message: 'not now' });
            expect(await send()).toEqual({ kind: 'server', code, message: 'not now' });
        }
        answer(503, { code: 'mailer_disabled', message: 'off' });
        expect((await send()).kind).toBe('mailer_disabled');
    });

    it("a timeout on the Session's email is still the outcome-unknown case", async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(() => Promise.reject(timeoutError()))
        );
        const out = await sendOperatingSessionEmail(S, REQ);
        expect(out.kind === 'network' && out.timedOut).toBe(true);
    });
});
