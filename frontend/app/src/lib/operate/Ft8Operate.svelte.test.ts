// Ft8Operate wiring tests: ladder reactivity, the Next control (deferred
// skip-if-silent), and Abandon. The SPA-side pile-up drain that used to be this
// file's subject retired with ADR 0067 — bagged stations are DAEMON state,
// worked by the sequencer's own drain (internal/ft8/adr0067_test.go B-rules);
// the SPA only renders qso.queue and posts bag/unbag/resume verbs.

import { describe, it, expect, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import Ft8Operate from './Ft8Operate.svelte';
import {
    ft8State,
    setFt8OperatorCall,
    setFt8MyGrid,
    setFt8TxActions,
    resetFt8ForTests,
    type Ft8TxResult,
    type Ft8TxActions,
    type Ft8HeldRepeat,
} from './ft8.svelte';
import { rig } from './rig.svelte';
import { session } from './session.svelte';
import { _resetForTests as resetToasts, toastsState } from '../ui/toasts.svelte';

const flush = () => new Promise((r) => setTimeout(r, 0));
const okResult = (): Promise<Ft8TxResult> => Promise.resolve({ ok: true, message: '' });

// A TX-action recorder with all seams stubbed ok; the drain only exercises
// workCaller. Also puts the rig + TX state into a "ready to transmit" shape.
function armReady(over: Partial<Ft8TxActions> = {}): void {
    setFt8TxActions({
        arm: () => Promise.resolve({ kind: 'accepted' as const }),
        callCq: okResult,
        answerCq: okResult,
        workCaller: okResult,
        abandon: okResult,
        skip: okResult,
        next: okResult,
        stopAutoWork: okResult,
        pickAnswerer: okResult,
        bagAnswerer: okResult,
        unbagAnswerer: okResult,
        resumeDrain: okResult,
        ignoreHold: (h) => Promise.resolve({ ok: true, outcome: 'bypassed', call: h.call }),
        ...over,
    });
    rig.cat = 'connected';
    rig.freq = '14.074.000';
    ft8State.selectedOffset = 1500;
    ft8State.tx.armed = true;
}

beforeEach(() => {
    resetFt8ForTests();
    resetToasts();
    session.qsos.length = 0;
    setFt8OperatorCall('7Q5MLV');
    setFt8MyGrid('KH33');
    rig.band = '20m';
    rig.cat = 'off';
    rig.freq = '14.255.000';
});

// The 'Ft8Operate pile-up drain' describe (7 rules: gates, dequeue, worked-this-
// session skip, transient-failure retry) retired with the SPA drain $effect it
// pinned. The daemon drain's equivalents live in internal/ft8/adr0067_test.go
// (B2 drain order/parity, B3 stop-pauses, B5 staleness expiry, B9 CQ-run drain).

describe('Ft8Operate ladder reactivity', () => {
    // Regression: a hard reload (cache bypassed) resolves /v1/config AFTER first paint,
    // so the operator call/grid seams are set late. They must be reactive $state or the
    // idle caller-preview ladder stays stuck showing a bare "CQ" (no callsign) forever —
    // the derived never re-runs because nothing else it depends on changes while idle.
    it('CQ rung fills in when the operator call/grid arrive late', () => {
        armReady();
        setFt8OperatorCall(''); // pre-config: seams empty
        setFt8MyGrid('');
        const { container } = render(Ft8Operate);
        flushSync();
        expect(container.textContent).not.toContain('CQ 7Q5MLV KH33');
        // Config lands after first paint.
        setFt8OperatorCall('7Q5MLV');
        setFt8MyGrid('KH33');
        flushSync();
        expect(container.textContent).toContain('CQ 7Q5MLV KH33');
    });
});

// A worked-station contact with someone queued behind it — the state Next acts on.
function workingWithQueue(theirCall = 'K1ABC', queued = '9A4ZM'): void {
    ft8State.qso.active = true;
    ft8State.qso.role = 'worker';
    ft8State.qso.theirCall = theirCall;
    ft8State.qso.state = 'calling';
    ft8State.qso.repeats = 0;
    ft8State.qso.queue = [{ call: queued, snr: -12 }];
}

describe('Ft8Operate Next control (deferred skip-if-silent)', () => {
    it('is hidden when the pile-up is empty', () => {
        armReady();
        ft8State.qso.active = true;
        ft8State.qso.role = 'worker';
        render(Ft8Operate);
        flushSync();
        expect(screen.queryByRole('button', { name: 'Next' })).toBeNull();
    });

    it('is hidden when idle even with a queue (nothing to advance from)', () => {
        armReady();
        ft8State.qso.queue = [{ call: 'K1ABC', snr: -12 }];
        render(Ft8Operate);
        flushSync();
        expect(screen.queryByRole('button', { name: 'Next' })).toBeNull();
    });

    // The skip decision lives DAEMON-side (2026-07-13): Next POSTs the arm; the
    // armed rendering follows the ft8-qso SSE (skip_armed); the daemon ends the
    // session INSTEAD of keying the repeat, so the SPA never abandons — it just
    // reacts to the falling edge (toast + hand the drain the next caller).
    it('Next arms the daemon-side skip; the SSE renders the armed state', async () => {
        const skips: boolean[] = [];
        let abandoned = 0;
        armReady({
            skip: (a) => {
                skips.push(a);
                return okResult();
            },
            abandon: () => {
                abandoned++;
                return okResult();
            },
        });
        workingWithQueue();
        render(Ft8Operate);
        flushSync();

        await fireEvent.click(screen.getByRole('button', { name: 'Next' }));
        flushSync();
        expect(skips).toEqual([true]); // intent POSTed…
        expect(abandoned).toBe(0); // …and nothing abandoned client-side

        // Confirm-by-push: the armed rendering follows the SSE, not the POST.
        ft8State.qso.skipArmed = true;
        flushSync();
        expect(screen.getByRole('button', { name: /Skip if silent/ })).toBeInTheDocument();

        // Daemon fires the skip (silent cycle): session ends WITHOUT a repeat.
        ft8State.qso = { ...ft8State.qso, active: false, skipArmed: false, theirCall: '' };
        flushSync();
        await flush();
        expect(abandoned).toBe(0); // the daemon ended it — no client abandon
        // (What happens NEXT is the daemon's business: its drain takes the
        // queue head — adr0067_test.go B2. The SPA no longer resumes anything.)
    });

    it('a reply disarms the skip daemon-side and the button returns to Next', () => {
        armReady();
        workingWithQueue();
        render(Ft8Operate);
        flushSync();
        ft8State.qso.skipArmed = true;
        flushSync();
        expect(screen.getByRole('button', { name: /Skip if silent/ })).toBeInTheDocument();

        // They came back: the daemon clears skip_armed with the session still live.
        ft8State.qso.skipArmed = false;
        flushSync();
        expect(screen.getByRole('button', { name: 'Next' })).toBeInTheDocument();
    });

    it('clicking the armed button POSTs the disarm', async () => {
        const skips: boolean[] = [];
        armReady({
            skip: (a) => {
                skips.push(a);
                return okResult();
            },
        });
        workingWithQueue();
        render(Ft8Operate);
        flushSync();
        ft8State.qso.skipArmed = true;
        flushSync();

        await fireEvent.click(screen.getByRole('button', { name: /Skip if silent/ }));
        flushSync();
        expect(skips).toEqual([false]); // cancel = disarm intent; SSE clears the amber
    });

    // The Call-CQ arm of Next moved to ft8OperateNext.svelte.test.ts (2026-07-27).
    // It no longer abandons the run and resumes the drain — it parks the stuck
    // answerer daemon-side and the run carries on. The test that lived here pinned
    // the superseded takeover, including the state it used (role 'caller' with no
    // theirCall), which now offers no Next at all: there is nothing to move on from
    // while merely calling CQ.
});

describe('Ft8Operate Abandon', () => {
    // Under ADR 0067 Abandon posts the abandon verb and NOTHING else — no
    // pause, no queue touch. Daemon-side, abandon stops the whole run (ADR
    // 0059 W6), which is a harder stop than the old SPA behaviour (pause +
    // keep queue). Stop on the run surface is the pause now.
    it('POSTs abandon only — the daemon owns what happens to the run and queue', async () => {
        let abandoned = 0;
        const verbs: string[] = [];
        armReady({
            abandon: () => {
                abandoned++;
                return okResult();
            },
            bagAnswerer: (c) => (verbs.push(`bag:${c}`), okResult()),
            unbagAnswerer: (c) => (verbs.push(`unbag:${c}`), okResult()),
            resumeDrain: () => (verbs.push('resume'), okResult()),
            stopAutoWork: () => (verbs.push('stop'), okResult()),
        });
        ft8State.qso.active = true;
        ft8State.qso.role = 'worker';
        ft8State.qso.queue = [{ call: 'K1ABC', snr: -12 }];
        render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Abandon' }));
        await flush();
        expect(abandoned).toBe(1);
        expect(verbs).toEqual([]); // no queue verb rode along
        expect(ft8State.qso.queue.length).toBe(1); // SPA state untouched — SSE owns it
    });
});

// W-0011: the CQ token field on the ladder's CQ rung, behind the per-session
// "custom" enable. Off = the standard format; on = the token rides the CQ.
describe('Ft8Operate custom CQ', () => {
    // callCq refuses until the profile is claimed and its stream open (ADR 0080),
    // so the recorder also puts the claim in the "ready" shape.
    function recordingCq(seen: string[]): void {
        armReady({
            callCq: (_o, _f, _p, _a, cq) => {
                seen.push(cq);
                return okResult();
            },
        });
        ft8State.claimed = true;
        ft8State.connected = true;
    }

    it('standard CQ by default: no token field, and Call CQ sends no modifier', async () => {
        const seen: string[] = [];
        recordingCq(seen);
        const { container } = render(Ft8Operate);
        flushSync();
        expect(container.textContent).toContain('CQ 7Q5MLV KH33');
        expect(screen.queryByLabelText('CQ modifier')).toBeNull();
        await fireEvent.click(screen.getByRole('button', { name: 'Call CQ' }));
        await flush();
        expect(seen).toEqual(['']);
    });

    it('enabling custom reveals the field; the token rides the CQ and is remembered', async () => {
        const seen: string[] = [];
        recordingCq(seen);
        const { container } = render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'custom' }));
        flushSync();
        const field = screen.getByLabelText('CQ modifier');
        await fireEvent.input(field, { target: { value: ' af ' } });
        flushSync();
        expect(ft8State.cqModifier).toBe('AF');
        expect(localStorage.getItem('sm.ft8.cqModifier')).toBe('AF');
        expect(container.textContent).toContain('7Q5MLV KH33');
        await fireEvent.click(screen.getByRole('button', { name: 'Call CQ' }));
        await flush();
        expect(seen).toEqual(['AF']);
    });

    it('custom on with an empty field is the standard CQ, and Call CQ stays enabled', async () => {
        const seen: string[] = [];
        recordingCq(seen);
        const { container } = render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'custom' }));
        flushSync();
        expect(screen.getByLabelText('CQ modifier')).toHaveProperty('value', '');
        expect(container.textContent).toContain('7Q5MLV KH33');
        const btn = screen.getByRole('button', { name: 'Call CQ' });
        expect(btn).toHaveProperty('disabled', false);
        await fireEvent.click(btn);
        await flush();
        expect(seen).toEqual(['']);
    });

    it('an unpackable token disables Call CQ and the title says the rule', async () => {
        armReady();
        render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'custom' }));
        flushSync();
        await fireEvent.input(screen.getByLabelText('CQ modifier'), { target: { value: 'AF1' } });
        flushSync();
        const btn = screen.getByRole('button', { name: 'Call CQ' });
        expect(btn).toHaveProperty('disabled', true);
        expect(btn.getAttribute('title')).toContain('one to four letters or three digits');
    });

    it('disabling custom keeps the token remembered but sends the standard CQ', async () => {
        const seen: string[] = [];
        recordingCq(seen);
        const { container } = render(Ft8Operate);
        flushSync();
        const custom = screen.getByRole('button', { name: 'custom' });
        await fireEvent.click(custom);
        flushSync();
        await fireEvent.input(screen.getByLabelText('CQ modifier'), { target: { value: 'AF' } });
        flushSync();
        await fireEvent.click(custom);
        flushSync();
        expect(screen.queryByLabelText('CQ modifier')).toBeNull();
        expect(container.textContent).toContain('CQ 7Q5MLV KH33');
        expect(ft8State.cqModifier).toBe('AF');
        await fireEvent.click(screen.getByRole('button', { name: 'Call CQ' }));
        await flush();
        expect(seen).toEqual(['']);
    });

    it('the enable is per session: only the token is persisted, never the enable', async () => {
        armReady();
        render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'custom' }));
        flushSync();
        await fireEvent.input(screen.getByLabelText('CQ modifier'), { target: { value: 'AF' } });
        flushSync();
        expect(ft8State.cqCustom).toBe(true);
        const ft8Keys = Object.keys(localStorage).filter((k) => k.startsWith('sm.ft8.'));
        expect(ft8Keys).toEqual(['sm.ft8.cqModifier']);
    });

    it('enabling custom focuses the field; it fits its content and the button shows active', async () => {
        armReady();
        render(Ft8Operate);
        flushSync();
        const custom = screen.getByRole('button', { name: 'custom' });
        expect(custom.getAttribute('aria-pressed')).toBe('false');
        await fireEvent.click(custom);
        await flush();
        const field = screen.getByLabelText('CQ modifier');
        expect(document.activeElement).toBe(field);
        expect(custom.getAttribute('aria-pressed')).toBe('true');
        // Fitted to the token: two characters minimum (the placeholder), then the length.
        expect(field.getAttribute('size')).toBe('2');
        await fireEvent.input(field, { target: { value: 'TEST' } });
        flushSync();
        expect(field.getAttribute('size')).toBe('4');
        await fireEvent.input(field, { target: { value: 'AF' } });
        flushSync();
        expect(field.getAttribute('size')).toBe('2');
    });

    it('the field and the enable disappear while a session is active', () => {
        armReady();
        ft8State.cqCustom = true;
        render(Ft8Operate);
        flushSync();
        expect(screen.getByLabelText('CQ modifier')).toBeTruthy();
        ft8State.qso.active = true;
        ft8State.qso.role = 'caller';
        ft8State.qso.state = 'calling';
        ft8State.qso.nextMessage = 'CQ AF 7Q5MLV KH33';
        flushSync();
        expect(screen.queryByLabelText('CQ modifier')).toBeNull();
        expect(screen.queryByRole('button', { name: 'custom' })).toBeNull();
    });
});

// Repeat hold (operator ruling 2026-09-13, W-0019): a station the run is holding
// as already worked on this band/profile is announced with the operator's two
// choices — Answer anyway (the pick intent on that call) or Ignore. Never
// auto-answered, never auto-skipped. Since W-0029 part 9 Ignore names the hold
// and the run, and the daemon decides from the session: a station the session
// holds a contact with is ignored for the rest of the run; any other is skipped
// for now, and answered directly if it calls again. The page says which.
// Operator ruling 2026-09-13: the role label lives on the header bar only; the
// copy under the worked call was a second "Calling CQ" a few lines apart.
describe('Ft8Operate role label appears once', () => {
    it('renders the role on the header bar and not again under the call', () => {
        armReady();
        ft8State.qso.active = true;
        ft8State.qso.role = 'caller';
        ft8State.qso.theirCall = 'K1ABC';
        render(Ft8Operate);
        flushSync();
        expect(screen.getAllByText('Calling CQ')).toHaveLength(1);
    });
});

describe('Ft8Operate repeat hold', () => {
    const hold = () => {
        ft8State.qso.active = false;
        ft8State.qso.autoWorkArmed = true;
        ft8State.qso.held = {
            call: 'ZS6BOS',
            grid: 'KG33',
            snr: -6,
            band: '20m',
            mode: 'MFSK',
            submode: 'FT4',
            reason: 'worked_before',
            holdId: 7,
            runId: 'run-1',
        };
    };

    it('names the held station, the band and mode, and offers Answer anyway / Ignore', async () => {
        const picked: string[] = [];
        const ignored: Ft8HeldRepeat[] = [];
        let nexts = 0;
        armReady({
            pickAnswerer: (call) => {
                picked.push(call);
                return okResult();
            },
            next: () => {
                nexts++;
                return okResult();
            },
            ignoreHold: (h) => {
                ignored.push({ ...h });
                return Promise.resolve({ ok: true, outcome: 'bypassed', call: h.call });
            },
        });
        hold();
        render(Ft8Operate);
        flushSync();

        const box = screen.getByRole('status', { name: 'Repeat held' });
        expect(box).toHaveTextContent('ZS6BOS');
        expect(box).toHaveTextContent(/already worked/);
        expect(box).toHaveTextContent('20m');
        expect(box).toHaveTextContent('FT4');

        await fireEvent.click(screen.getByRole('button', { name: 'Answer anyway' }));
        await flush();
        expect(picked).toEqual(['ZS6BOS']);

        expect(screen.queryByRole('button', { name: 'Next' })).toBeNull(); // the generic Next hides while held
        await fireEvent.click(screen.getByRole('button', { name: 'Ignore' }));
        await flush();
        expect(ignored).toEqual([
            {
                call: 'ZS6BOS',
                grid: 'KG33',
                snr: -6,
                band: '20m',
                mode: 'MFSK',
                submode: 'FT4',
                reason: 'worked_before',
                holdId: 7,
                runId: 'run-1',
            },
        ]);
        expect(nexts).toBe(0); // Ignore is not Next any more
    });

    // C1, in the operator's words (W-0029 part 9, question 2, ruled 2026-12-09).
    it.each([
        ['bypassed', 'ZS6BOS skipped for now. It can be answered directly if it calls again.'],
        ['declined', 'ZS6BOS is in this session. Ignored for the rest of this run.'],
    ] as const)('says what an Ignore did: %s', async (outcome, words) => {
        armReady({
            ignoreHold: (h) => Promise.resolve({ ok: true, outcome, call: h.call }),
        });
        hold();
        render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Ignore' }));
        await flush();
        expect(toastsState.items.map((t) => t.message)).toEqual([words]);
    });

    // C2: an Ignore that reached the daemon after its hold changed did nothing; the
    // page says so, and the panel goes on showing the hold the frames show.
    it('says the hold changed when the Ignore was stale', async () => {
        armReady({
            ignoreHold: () => Promise.resolve({ ok: false, stale: true, message: 'daemon words' }),
        });
        hold();
        render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Ignore' }));
        await flush();
        expect(toastsState.items.map((t) => t.message)).toEqual([
            'The hold changed before Ignore reached it, so nothing was ignored.',
        ]);
        expect(screen.getByRole('status', { name: 'Repeat held' })).toHaveTextContent('ZS6BOS');
    });

    it('shows any other refusal as it came', async () => {
        armReady({
            ignoreHold: () =>
                Promise.resolve({
                    ok: false,
                    stale: false,
                    message: 'FT transmit is unavailable.',
                }),
        });
        hold();
        render(Ft8Operate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Ignore' }));
        await flush();
        expect(toastsState.items.map((t) => t.message)).toEqual(['FT transmit is unavailable.']);
    });

    // The review of 27f5ab1a (P2): a press begun on one hold's buttons never acts on
    // the hold that replaces it. A frame can replace one hold with another directly (a
    // reconnect's replay shows only the latest), and the hold's handlers read the hold
    // at the click. The press is modelled by keeping the element it began on: a click
    // there after the replacement does nothing, and the new hold's own button acts on
    // the new hold.
    it.each(['Answer anyway', 'Ignore'] as const)(
        '%s pressed as the hold is replaced acts on neither hold',
        async (name) => {
            const acted: string[] = [];
            armReady({
                pickAnswerer: (call) => {
                    acted.push(call);
                    return okResult();
                },
                ignoreHold: (h) => {
                    acted.push(`${h.call} hold ${h.holdId}`);
                    return Promise.resolve({ ok: true, outcome: 'bypassed', call: h.call });
                },
            });
            hold();
            render(Ft8Operate);
            flushSync();
            const pressed = screen.getByRole('button', { name });

            ft8State.qso.held = {
                call: 'JE1TRF',
                grid: 'PM95',
                snr: -12,
                band: '20m',
                mode: 'MFSK',
                submode: 'FT4',
                reason: 'worked_before',
                holdId: 8,
                runId: 'run-1',
            };
            flushSync();
            expect(screen.getByRole('status', { name: 'Repeat held' })).toHaveTextContent('JE1TRF');

            await fireEvent.click(pressed);
            await flush();
            expect(acted).toEqual([]);

            await fireEvent.click(screen.getByRole('button', { name }));
            await flush();
            expect(acted).toEqual([name === 'Ignore' ? 'JE1TRF hold 8' : 'JE1TRF']);
        }
    );

    it('shows nothing when no station is held', () => {
        armReady();
        ft8State.qso.autoWorkArmed = true;
        render(Ft8Operate);
        flushSync();
        expect(screen.queryByRole('status', { name: 'Repeat held' })).toBeNull();
        expect(screen.queryByRole('button', { name: 'Answer anyway' })).toBeNull();
    });
});
