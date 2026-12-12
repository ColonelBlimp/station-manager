// Render-path test: decodes pushed through the state module's ft8-decode handler
// must appear in the mounted pane, grouped by slot, with CQ + calling-you tints.
// Guards the ft8State ↔ Band Activity wiring (the feed logic is covered in
// ft8.svelte.test.ts).

import { describe, it, expect, beforeEach } from 'vitest';
import { TEST_ARCHIVE } from '../../test/archive';
import {
    bindArchiveStores,
    setStoresMismatchSink,
    _reloadArchiveStoresForTests,
} from './archiveStores.svelte';

const OTHER_ARCHIVE = '01a1640f-815a-75e4-bae2-b9ef8d86f8c3';
import { render, screen, fireEvent } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import Ft8BandActivity from './Ft8BandActivity.svelte';
import {
    ft8State,
    ft8Link,
    setFt8OperatorCall,
    setFt8MyGrid,
    setFt8TxActions,
    setFt8DisplayPrefs,
    resetFt8ForTests,
    reloadFt8EngagedFromStorage,
    type Ft8AnswerArgs,
    type Ft8WorkArgs,
    type Ft8TxResult,
    type Ft8TxActions,
} from './ft8.svelte';
import { setFt8Enricher, resetFt8EnrichForTests } from './ft8Enrich.svelte';
import { rig } from './rig.svelte';
import {
    session,
    sessionStateDrawn,
    refreshSessionRows,
    sessionControlStands,
    setSessionPorts,
    _resetSessionForTests,
    type SessionRowsReadLike,
} from './session.svelte';
import { _resetForTests as resetToasts, toastsState } from '../ui/toasts.svelte';
import { noteDaemonDate, _resetDaemonClockForTests } from '../api/daemonClock.svelte';
import type { DecodeReport } from '../api/ft8-sse';

const flush = () => new Promise((r) => setTimeout(r, 0));
const okResult = (): Promise<Ft8TxResult> => Promise.resolve({ ok: true, message: '' });

// A TX-action recorder with all seams stubbed ok; individual tests capture the one
// they exercise. Also puts the rig + TX state into a "ready to transmit" shape.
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
        ignoreHold: () => Promise.resolve({ ok: false as const, stale: false, message: '' }),
        ...over,
    });
    rig.cat = 'connected';
    rig.freq = '14.074.000';
    ft8State.selectedOffset = 1500;
    ft8State.tx.armed = true;
}

beforeEach(() => {
    resetFt8ForTests();
    ft8State.claimed = true; // the profile claim stands (ADR 0080); the gate is pinned in ft8.svelte.test.ts
    ft8State.connected = true; // …and its stream is open (TX-starting intents need both)
    resetFt8EnrichForTests();
    resetToasts();
    _resetDaemonClockForTests();
    _resetSessionForTests();
    rig.band = '20m';
    rig.cat = 'off';
    rig.freq = '14.255.000';
});

function decode(
    startUtc: string,
    lines: { text: string; freq_hz: number; snr: number }[]
): DecodeReport {
    return {
        slot: { start_utc: startUtc, period: 'even' },
        decodes: lines.map((l) => ({ ...l, dt_s: 0 })),
    };
}

// A slot start on the 15 s lattice, `slotsAgo` slots before now, with a chosen
// parity. Fixtures below used a hardcoded 2026-07-09 date until decode staleness
// landed (2026-07-31): a fixed date ages past the three-minute limit, the row stops
// being workable, and the test fails for a reason that has nothing to do with what
// it asserts. Anything testing a CLICK therefore needs a slot that is fresh
// relative to now. Parity is kept explicit because the pile-up rules depend on it.
function freshSlot(parity: 'even' | 'odd', slotsAgo = 0): string {
    let k = Math.floor(Date.now() / 15000) - slotsAgo;
    if ((k % 2 === 0) !== (parity === 'even')) k -= 1;
    return new Date(k * 15000).toISOString();
}

describe('Ft8BandActivity renderer', () => {
    it('shows the empty state before any decode', () => {
        render(Ft8BandActivity);
        expect(screen.getByText(/Decodes appear here/)).toBeInTheDocument();
    });

    it('renders live decodes grouped by slot, with CQ + calling-you tints', () => {
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);

        ft8Link.onDecode(
            decode('2026-07-09T14:30:15Z', [
                { text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -12 },
                { text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }, // calling us
            ])
        );
        flushSync();

        // Both decodes rendered.
        expect(screen.getByText('CQ W1ABC FN42')).toBeInTheDocument();
        expect(screen.getByText('7Q5MLV PA3KUS JO21')).toBeInTheDocument();
        // Slot divider carries the UTC clock.
        expect(screen.getByText(/14:30:15/)).toBeInTheDocument();

        // CQ row tinted amber; the station calling us tinted blue.
        const cqRow = screen.getByText('CQ W1ABC FN42').closest('tr');
        expect(cqRow?.className).toContain('amber');
        const callRow = screen.getByText('7Q5MLV PA3KUS JO21').closest('tr');
        expect(callRow?.className).toContain('blue');
    });

    it('floats CQ rows to the top and drops slot dividers when cq_to_top is set', () => {
        setFt8OperatorCall('7Q5MLV');
        setFt8DisplayPrefs({ cqToTop: true });
        render(Ft8BandActivity);

        // Older slot carries a CQ; the newer slot a plain third-party exchange
        // (neither a CQ nor directed at us). Newest-first, the plain row would
        // normally sit above the CQ — cq_to_top must invert that.
        ft8Link.onDecode(
            decode('2026-07-09T14:30:00Z', [{ text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -12 }])
        );
        ft8Link.onDecode(
            decode('2026-07-09T14:30:30Z', [{ text: 'PA3KUS DL1ABC -07', freq_hz: 1400, snr: -3 }])
        );
        flushSync();

        // No slot-divider rows in cq-to-top mode (the feed is no longer slot-ordered).
        expect(screen.queryByText('14:30:00')).toBeNull();
        expect(screen.queryByText('14:30:30')).toBeNull();

        // The CQ (older slot) is floated ABOVE the newer plain exchange.
        // A plain line is now two targets (its addressee, then the rest), so it is found
        // by the sender's part of it.
        const cq = screen.getByText('CQ W1ABC FN42');
        const plain = screen.getByText('DL1ABC -07');
        expect(cq.compareDocumentPosition(plain) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    });

    it('shows a per-CQ short-path bearing from the operator grid + decode grid', () => {
        setFt8MyGrid('IO91'); // London-ish
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -8 }]));
        flushSync();
        // FN42 (New England) from IO91 is roughly WNW — just assert a degree value renders.
        const row = screen.getByText('CQ W1ABC FN42').closest('tr');
        expect(row?.textContent).toMatch(/\d+°/);
    });

    it('renders the country flag once the enricher resolves', async () => {
        setFt8Enricher(() =>
            Promise.resolve({
                country: 'United States',
                ccode: 'US',
                dxcc: '291',
                isNewEntity: false,
                grid: 'FN42',
                name: '',
                qth: '',
                email: '',
                cqZone: '',
                ituZone: '',
                countryNotFound: false,
            })
        );
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -8 }]));
        flushSync();
        await flush();
        flushSync();
        expect(screen.getByText('CQ W1ABC FN42').closest('tr')?.textContent).toContain('🇺🇸');
    });

    it('enriches a station calling you — flag rendered + country/DXCC in the tooltip', async () => {
        setFt8OperatorCall('7Q5MLV');
        setFt8Enricher(() =>
            Promise.resolve({
                country: 'Netherlands',
                ccode: 'NL',
                dxcc: '263',
                isNewEntity: false,
                grid: 'JO21',
                name: '',
                qth: '',
                email: '',
                cqZone: '',
                ituZone: '',
                countryNotFound: false,
            })
        );
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }]));
        flushSync();
        await flush();
        flushSync();

        // A calling station now gets a flag (previously CQ-only).
        const btn = screen.getByText('7Q5MLV PA3KUS JO21');
        expect(btn.closest('tr')?.textContent).toContain('🇳🇱');
        // …and its work tooltip carries the country + DXCC entity.
        const title = btn.getAttribute('title') ?? '';
        expect(title).toContain('Work this station calling you');
        expect(title).toContain('Netherlands');
        expect(title).toContain('263');
    });

    it('typed filter hides non-matching rows; a station calling you always shows', () => {
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode('t1', [
                { text: 'CQ VK3ABC QF22', freq_hz: 1500, snr: -5 },
                { text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -8 },
                { text: '7Q5MLV DL1XYZ JO31', freq_hz: 800, snr: 2 }, // calling us
            ])
        );
        ft8State.bandFilter = 'VK';
        flushSync();

        expect(screen.getByText('CQ VK3ABC QF22')).toBeInTheDocument(); // token starts with VK
        expect(screen.queryByText('CQ W1ABC FN42')).toBeNull(); // filtered out
        expect(screen.getByText('7Q5MLV DL1XYZ JO31')).toBeInTheDocument(); // caller bypasses the filter
    });

    // Inbox 2026-09-12: with a filter set and nothing matching, the operator sat
    // wondering why Band Activity was empty — the funnel's colour was the only cue.
    it('an active typed filter is announced in the header with the hidden count, and can be cleared from there', async () => {
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode('t1', [
                { text: 'CQ VK3ABC QF22', freq_hz: 1500, snr: -5 },
                { text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -8 },
                { text: 'CQ W2DEF FN31', freq_hz: 1100, snr: -9 },
                { text: '7Q5MLV DL1XYZ JO31', freq_hz: 800, snr: 2 }, // calling us — never hidden, never counted
            ])
        );
        flushSync();
        expect(screen.queryByRole('status', { name: 'Active filter' })).toBeNull(); // no filter, no chip

        ft8State.bandFilter = 'VK';
        flushSync();
        const chip = screen.getByRole('status', { name: 'Active filter' });
        expect(chip).toHaveTextContent('Filter: VK');
        expect(chip).toHaveTextContent('2 hidden');

        await fireEvent.click(screen.getByRole('button', { name: 'Clear Band Activity filter' }));
        flushSync();
        expect(ft8State.bandFilter).toBe('');
        expect(screen.queryByRole('status', { name: 'Active filter' })).toBeNull();
        expect(screen.getByText('CQ W1ABC FN42')).toBeInTheDocument();
    });

    it('a filter hiding every decode says so in the empty state; a quiet band keeps the waiting text', () => {
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        expect(screen.getByText('Decodes appear here as slots are received.')).toBeInTheDocument();

        ft8Link.onDecode(
            decode('t1', [
                { text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -8 },
                { text: 'CQ W2DEF FN31', freq_hz: 1100, snr: -9 },
            ])
        );
        ft8State.bandFilter = 'ZS';
        flushSync();

        expect(screen.queryByText('Decodes appear here as slots are received.')).toBeNull();
        const empty = screen.getByText(/No decodes match/);
        expect(empty).toHaveTextContent('ZS');
        expect(empty).toHaveTextContent('2 hidden');
    });

    // Codex review of 5cbc6be2, P2: cq_to_top always yielded one (possibly empty)
    // group, so the filter explanation was unreachable in that display mode.
    it('with cq_to_top on, a filter hiding every decode still shows the explanation', () => {
        setFt8OperatorCall('7Q5MLV');
        setFt8DisplayPrefs({ cqToTop: true });
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -8 }]));
        ft8State.bandFilter = 'ZS';
        flushSync();

        expect(screen.getByText(/No decodes match/)).toHaveTextContent('1 hidden');
        expect(screen.queryByRole('table')).toBeNull();
    });

    // Codex review of 5cbc6be2, P2: a row the TYPED filter matched but hide-hashed
    // removed was counted against the typed filter, so the pane blamed a prefix
    // that had matched — and clearing the chip left the row hidden unexplained.
    it('hide-hashed removals are attributed to hide-hashed, never to the typed filter', () => {
        setFt8OperatorCall('7Q5MLV');
        setFt8DisplayPrefs({ hideHashedCalls: true });
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: '<...> W1ABC -07', freq_hz: 1200, snr: -8 }]));
        ft8State.bandFilter = 'W1'; // matches the row hide-hashed removed
        flushSync();

        const chip = screen.getByRole('status', { name: 'Active filter' });
        expect(chip).toHaveTextContent('Filter: W1');
        expect(chip).not.toHaveTextContent('hidden'); // the typed filter hid nothing
        expect(screen.queryByText(/No decodes match/)).toBeNull();
    });

    // Operator, 2026-11-24, of "1 unidentifiable decode hidden (hide hashed calls).":
    // "useless information", and "remove it. If the op wants to seen hashed decodes, they
    // can switch it on in the config." A row that hide-hashed removed is not shown and not
    // counted anywhere; the panel reads as it does when nothing has been decoded.
    it('a row hide-hashed removed is neither shown nor counted', () => {
        setFt8OperatorCall('7Q5MLV');
        setFt8DisplayPrefs({ hideHashedCalls: true });
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: '<...> 4X5MZ R-02', freq_hz: 430, snr: -8 }]));
        flushSync();

        expect(screen.getByText('Decodes appear here as slots are received.')).toBeInTheDocument();
        expect(screen.queryByText(/unidentifiable/)).toBeNull();
        expect(screen.queryByText(/hidden/)).toBeNull();
        expect(screen.queryByRole('table')).toBeNull();
    });

    it('a typed filter that hides every row counts its own rows only, not the hashed ones', () => {
        setFt8OperatorCall('7Q5MLV');
        setFt8DisplayPrefs({ hideHashedCalls: true });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode('t1', [
                { text: '<...> 4X5MZ R-02', freq_hz: 430, snr: -8 },
                { text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -8 },
            ])
        );
        ft8State.bandFilter = 'ZS';
        flushSync();

        const empty = screen.getByText(/No decodes match/);
        expect(empty).toHaveTextContent('No decodes match “ZS” — 1 hidden by the filter.');
        expect(empty).not.toHaveTextContent(/unidentifiable/);
    });

    it('hide-hashed (config) drops <...> decodes but keeps identifiable ones', () => {
        setFt8OperatorCall('7Q5MLV');
        setFt8DisplayPrefs({ hideHashedCalls: true });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode('t1', [
                { text: 'CQ <...> FN42', freq_hz: 1500, snr: -5 },
                { text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -8 },
            ])
        );
        flushSync();

        expect(screen.queryByText('CQ <...> FN42')).toBeNull();
        expect(screen.getByText('CQ W1ABC FN42')).toBeInTheDocument();
    });
});

describe('Ft8BandActivity click-to-work (first RF path)', () => {
    it('answering a CQ: clicking an armed+ready CQ row calls answerCq with the parsed exchange', async () => {
        setFt8OperatorCall('7Q5MLV');
        const calls: Ft8AnswerArgs[] = [];
        armReady({
            answerCq: (a) => {
                calls.push(a);
                return okResult();
            },
        });
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();

        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(calls).toHaveLength(1);
        expect(calls[0].theirCall).toBe('W1ABC');
        expect(calls[0].theirGrid).toBe('FN42');
        expect(calls[0].offsetHz).toBe(1500);
        expect(calls[0].opFreqMHz).toBeCloseTo(14.074, 3); // dial freq, not dial+offset
        expect(calls[0].fd).toBe(false);
    });

    it('working a caller: clicking a directed-at-me row calls workCaller with our SNR as the report', async () => {
        setFt8OperatorCall('7Q5MLV');
        const calls: Ft8WorkArgs[] = [];
        armReady({
            workCaller: (a) => {
                calls.push(a);
                return okResult();
            },
        });
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }]));
        flushSync();

        await fireEvent.click(screen.getByText('7Q5MLV PA3KUS JO21'));
        await flush();

        expect(calls).toHaveLength(1);
        expect(calls[0].theirCall).toBe('PA3KUS');
        expect(calls[0].theirGrid).toBe('JO21');
        expect(calls[0].theirSnr).toBe(2);
    });

    it('does NOT transmit when TX is disarmed', async () => {
        setFt8OperatorCall('7Q5MLV');
        let answered = 0;
        armReady({
            answerCq: () => {
                answered++;
                return okResult();
            },
        });
        ft8State.tx.armed = false; // disarmed — the whole point of the gate
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();

        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();
        expect(answered).toBe(0);
    });

    // See the directed-call case below: a station worked earlier this session is still
    // answerable. Working it again is the operator's call — and sometimes the only way
    // to give the other station a contact they never completed.
    it('DOES re-answer a station already logged this session on this band', async () => {
        setFt8OperatorCall('7Q5MLV');
        let answered = 0;
        armReady({
            answerCq: () => {
                answered++;
                return okResult();
            },
        });
        session.qsos.push({
            id: 1,
            callsign: 'W1ABC',
            timeOn: '14:00:00',
            band: '20m',
            mode: 'FT8',
            rstSent: '',
            rstRcvd: '',
            name: '',
            country: '',
            comment: '',
        });
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();

        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();
        expect(answered).toBe(1);
    });
});

describe('Ft8BandActivity ctrl+click bags daemon-side (ADR 0067)', () => {
    // The curated SPA stack retired: ctrl/cmd+click on a calling-you row POSTs
    // the bag verb (capture-only — no TX start), and the daemon's refusals come
    // back as toasts. The old rules this replaces — CQ rows never queue, and the
    // single-parity lock — moved daemon-side: bag refuses a station that isn't
    // LISTED (`ft8_answerer_not_listed`), and the listing itself is what carries
    // parity (internal/ft8/adr0067_test.go B-rules, collectAnswerersLocked).
    it('ctrl+clicking a calling-you row posts the bag verb and starts no TX', async () => {
        const bagged: string[] = [];
        const answered: string[] = [];
        armReady({
            bagAnswerer: (call) => {
                bagged.push(call);
                return okResult();
            },
            answerCq: (a) => {
                answered.push(a.theirCall);
                return okResult();
            },
            workCaller: (a) => {
                answered.push(a.theirCall);
                return okResult();
            },
        });
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        flushSync();

        await fireEvent.click(screen.getByText('7Q5MLV PA3KUS JO21'), { ctrlKey: true });
        expect(bagged).toEqual(['PA3KUS']);
        expect(answered).toEqual([]); // capture, not a TX start
    });

    it('ctrl+click on a CQ row posts nothing — only callers bag', async () => {
        const bagged: string[] = [];
        armReady({
            bagAnswerer: (call) => {
                bagged.push(call);
                return okResult();
            },
        });
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -12 }])
        );
        flushSync();

        await fireEvent.click(screen.getByText('CQ W1ABC FN42'), { ctrlKey: true });
        expect(bagged).toEqual([]);
    });

    it('a refused bag surfaces the daemon message as a toast', async () => {
        armReady({
            bagAnswerer: () =>
                Promise.resolve({
                    ok: false,
                    message: 'no pick run is listing callers — start one first',
                }),
        });
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        flushSync();

        await fireEvent.click(screen.getByText('7Q5MLV PA3KUS JO21'), { ctrlKey: true });
        await flush();
        expect(toastsState.items.map((t) => t.message).join(' ')).toMatch(/no pick run/);
    });
});

describe('Ft8BandActivity bag chord hint (ruling 2026-09-16)', () => {
    // "Instructions should not be seen if they cannot be actioned": the daemon
    // accepts a bag only for a station LISTED in a live pick context
    // (BagAnswerer: pickContextLocked + s.answerers), and the SPA sees exactly
    // that set as qso.answerers. So the row tooltip names the chord only for a
    // listed station — never in an auto-first run, never for a station already
    // bagged (it left the list for the queue) or being worked (never listed).
    it('names Ctrl+click only while the daemon lists the station as an answerer', () => {
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        flushSync();
        const row = () => screen.getByText('7Q5MLV PA3KUS JO21');

        // No pick context (auto-first run or no run): the base hint only.
        expect(row().title).toContain('Work this station calling you');
        expect(row().title).not.toContain('Ctrl+click');

        // The daemon lists PA3KUS → a bag would be accepted → the chord is named.
        ft8State.qso.answerers = [{ call: 'PA3KUS', snr: 2 }];
        flushSync();
        expect(row().title).toContain('(Ctrl+click to queue)');

        // Bagged: it moved from answerers to queue → the chord goes again.
        ft8State.qso.answerers = [];
        ft8State.qso.queue = [{ call: 'PA3KUS', snr: 2 }];
        flushSync();
        expect(row().title).not.toContain('Ctrl+click');
    });
});

describe('Ft8BandActivity row markers', () => {
    // The Q badge follows the DAEMON's bagged queue (ADR 0067) — a ctrl+click
    // alone marks nothing, because the bag is confirm-by-push; the badge
    // appears when the ft8-qso frame carries the station in `queue`.
    it('marks a bagged caller (Q) and the currently-worked station (working dot)', () => {
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [
                { text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }, // caller → bagged
                { text: '7Q5MLV DL1XYZ JO31', freq_hz: 900, snr: 1 }, // caller → will be worked
            ])
        );
        flushSync();

        // The daemon reports PA3KUS bagged → Q badge, and nothing worked yet.
        ft8State.qso.queue = [{ call: 'PA3KUS', snr: 2 }];
        flushSync();
        expect(screen.getByTitle('Bagged — the drain works these in order')).toBeInTheDocument();
        expect(screen.queryByTitle('Working now')).toBeNull();

        // A QSO with DL1XYZ goes active → its row gets the working dot; PA3KUS keeps Q.
        ft8State.qso.active = true;
        ft8State.qso.theirCall = 'DL1XYZ';
        flushSync();
        expect(screen.getByTitle('Working now')).toBeInTheDocument();
        expect(screen.getByTitle('Bagged — the drain works these in order')).toBeInTheDocument();
    });
});

// Directed call (WSJT-X double-click): the SENDER of a plain decode row is
// callable without waiting for their CQ — a DX running a pile-up can go many
// minutes between CQs (the T22TT case, 2026-07-13). Double-click only; a
// single click on a plain row must never start a transmission.
describe('Ft8BandActivity directed call (double-click a plain row)', () => {
    it('double-click calls the sender via answerCq with the decode slot + fd:false', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({
            answerCq: (a) => (got.push(a), okResult()),
        });
        // ONE reading of the clock, used for both the decode and the expectation.
        // freshSlot() reads Date.now(), so calling it twice is a RACE: even-parity
        // slots are 30 s apart, and a slot boundary landing between the two calls
        // moves the expected value by a whole pair. That turned CI red on 503f31c7.
        const slot = freshSlot('even');
        render(Ft8BandActivity);
        ft8Link.onDecode(decode(slot, [{ text: 'K1ABC T22TT RI91', freq_hz: 1200, snr: -7 }]));
        flushSync();

        const rowBtn = screen.getByTitle(
            'Double-click to call T22TT (directed call — no CQ needed)'
        );
        await fireEvent.dblClick(rowBtn);
        await flush();

        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({
            theirCall: 'T22TT',
            theirGrid: 'RI91',
            slotUtc: slot,
            offsetHz: 1500,
            fd: false,
            theirSnr: -7,
        });
    });

    it('a single click on a plain row never transmits', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode('2026-07-09T14:30:00Z', [{ text: 'K1ABC T22TT -05', freq_hz: 1200, snr: -7 }])
        );
        flushSync();

        await fireEvent.click(
            screen.getByTitle('Double-click to call T22TT (directed call — no CQ needed)')
        );
        await flush();
        expect(got).toHaveLength(0);
    });

    it('a hashed sender is not callable — its part of the row stays plain text', () => {
        setFt8OperatorCall('7Q5MLV');
        armReady();
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode('2026-07-09T14:30:00Z', [{ text: 'K1ABC <T22TT> R-07', freq_hz: 1200, snr: -7 }])
        );
        flushSync();

        // Nothing offers to call the hashed sender. The addressee, K1ABC, is a real
        // callsign and is offered in its own right (2026-11-17).
        expect(screen.queryByTitle(/directed call — no CQ needed/)).toBeNull();
        expect(screen.queryByTitle(/Double-click to call <T22TT>/)).toBeNull();
        const to = screen.getByTitle(/^Double-click to call K1ABC \(the station being called/);
        expect(to.closest('td')?.textContent?.replace(/\s+/g, ' ').trim()).toBe(
            'K1ABC <T22TT> R-07'
        );
    });

    it('a row with neither a callable sender nor a callable addressee stays plain text', () => {
        setFt8OperatorCall('7Q5MLV');
        armReady();
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode('2026-07-09T14:30:00Z', [{ text: '<...> <T22TT> R-07', freq_hz: 1200, snr: -7 }])
        );
        flushSync();
        expect(screen.getByText('<...> <T22TT> R-07')).toBeInTheDocument();
        expect(screen.queryByTitle(/Double-click to call/)).toBeNull();
    });

    // A repeat contact is ADVISORY, never a refusal: the operator is the licensee and
    // may work a station as often as they choose, and SM knows only its own log — not
    // whether the other station has the QSO. Blocking here fired exactly when working
    // again was correct (XE1GM, dogfood 2026-07-26: never copied our RR73, asked
    // eleven times, and this guard prevented the repair).
    it('worked-this-session does NOT block the directed call — it informs and proceeds', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        session.qsos.push({
            id: 1,
            callsign: 'T22TT',
            timeOn: '14:00:00',
            band: '20m',
            mode: 'FT8',
            rstSent: '-05',
            rstRcvd: '-07',
            name: '',
            country: '',
            comment: '',
        });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'K1ABC T22TT RI91', freq_hz: 1200, snr: -7 }])
        );
        flushSync();

        await fireEvent.dblClick(
            screen.getByTitle('Double-click to call T22TT (directed call — no CQ needed)')
        );
        await flush();
        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({ theirCall: 'T22TT' });
    });
});

// Calling the station a line is ADDRESSED TO (operator, 2026-11-17: with only
// `VK9XY ZL4KX R-07` on screen, "it will not call the VK9XY"; ruled the same day: each
// callsign on a plain line is its own double-click target, and a station that has not been
// decoded here may be called). The app names the slot the line was HEARD in and says the
// station is its addressee; the daemon judges freshness on that line and listens in the
// opposite slots (codex-132: shifting the slot here made a fresh line read as stale).
describe('Ft8BandActivity call the station a line is addressed to', () => {
    const TO = 'Double-click to call VK9XY (the station ZL4KX is calling — not heard on this line)';
    const FROM = 'Double-click to call ZL4KX (directed call — no CQ needed)';

    it('double-clicking the first callsign calls the addressee, naming the slot the line was heard in', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        const slot = freshSlot('even'); // one reading of the clock (see the directed-call test)
        render(Ft8BandActivity);
        ft8Link.onDecode(decode(slot, [{ text: 'VK9XY ZL4KX R-07', freq_hz: 535, snr: -11 }]));
        flushSync();

        await fireEvent.dblClick(screen.getByTitle(TO));
        await flush();

        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({
            theirCall: 'VK9XY',
            theirGrid: '', // not heard: nothing of theirs is known
            slotUtc: slot, // the heard line's own slot: its age is the age that counts
            addressee: true, // the daemon listens in the slots opposite it
            offsetHz: 1500,
            fd: false,
            type4: false,
        });
    });

    it("the caller's grid on the line is the caller's: it is never logged as the addressee's", async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        render(Ft8BandActivity);
        // A caller's opening line carries the CALLER's grid.
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'VK9XY ZL4KX RE78', freq_hz: 535, snr: -11 }])
        );
        flushSync();
        await fireEvent.dblClick(screen.getByTitle(TO));
        await flush();
        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({ theirCall: 'VK9XY', theirGrid: '' });
    });

    it('the rest of the line still calls its sender, in the slot it was heard in', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        const slot = freshSlot('even');
        render(Ft8BandActivity);
        ft8Link.onDecode(decode(slot, [{ text: 'VK9XY ZL4KX R-07', freq_hz: 535, snr: -11 }]));
        flushSync();

        await fireEvent.dblClick(screen.getByTitle(FROM));
        await flush();
        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({ theirCall: 'ZL4KX', slotUtc: slot, theirSnr: -11 });
        expect(got[0].addressee).toBeFalsy();
    });

    it('the line reads as it did: both callsigns and the payload, in order', () => {
        setFt8OperatorCall('7Q5MLV');
        armReady();
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'VK9XY ZL4KX R-07', freq_hz: 535, snr: -11 }])
        );
        flushSync();
        const cell = screen.getByTitle(TO).closest('td');
        expect(cell?.textContent?.replace(/\s+/g, ' ').trim()).toBe('VK9XY ZL4KX R-07');
        expect(screen.getByTitle(TO).textContent).toBe('VK9XY');
        expect(screen.getByTitle(FROM).textContent?.trim()).toBe('ZL4KX R-07');
    });

    it('on FT4 it is the same request: the heard slot, and the addressee marked', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        ft8State.profile = 'FT4';
        const slot = new Date(Math.floor(Date.now() / 7500) * 7500).toISOString();
        render(Ft8BandActivity);
        ft8Link.onDecode(decode(slot, [{ text: 'VK9XY ZL4KX R-07', freq_hz: 535, snr: -11 }]));
        flushSync();

        await fireEvent.dblClick(screen.getByTitle(TO));
        await flush();
        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({ theirCall: 'VK9XY', slotUtc: slot, addressee: true });
    });

    it('a single click on the addressee never transmits', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'VK9XY ZL4KX R-07', freq_hz: 535, snr: -11 }])
        );
        flushSync();
        await fireEvent.click(screen.getByTitle(TO));
        await flush();
        expect(got).toHaveLength(0);
    });

    it('the addressee is callable when the sender is hashed, and the sender is not', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'VK9XY <...> RR73', freq_hz: 535, snr: -11 }])
        );
        flushSync();
        await fireEvent.dblClick(
            screen.getByTitle(
                'Double-click to call VK9XY (the station being called — not heard on this line)'
            )
        );
        await flush();
        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({ theirCall: 'VK9XY', theirGrid: '' });
        expect(screen.queryByTitle(/directed call — no CQ needed/)).toBeNull();
    });

    it('a hashed or compound addressee is not offered; the sender still is', () => {
        setFt8OperatorCall('7Q5MLV');
        armReady();
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [
                { text: '<VK9XY> ZL4KX R-07', freq_hz: 535, snr: -11 },
                { text: 'PJ4/NA2AA K1ABC -05', freq_hz: 900, snr: -3 },
            ])
        );
        flushSync();
        expect(screen.queryByTitle(/the station .* is calling/)).toBeNull();
        expect(screen.getByTitle(FROM)).toBeInTheDocument();
        expect(
            screen.getByTitle('Double-click to call K1ABC (directed call — no CQ needed)')
        ).toBeInTheDocument();
    });

    it("our own callsign is never offered: not on a caller's line, and not mid-exchange", () => {
        setFt8OperatorCall('7Q5MLV');
        armReady();
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [
                { text: '7Q5MLV ZL4KX QF22', freq_hz: 535, snr: -11 }, // a caller: worked as one
                { text: '7Q5MLV K1ABC R-07', freq_hz: 900, snr: -3 }, // mid-exchange: a plain row
            ])
        );
        flushSync();
        expect(screen.queryByTitle(/Double-click to call 7Q5MLV/)).toBeNull();
        // The plain row's sender is still callable, and the row reads whole.
        const from = screen.getByTitle('Double-click to call K1ABC (directed call — no CQ needed)');
        expect(from.textContent).toBe('7Q5MLV K1ABC R-07');
    });

    it('the same guards apply: TX not enabled explains itself and sends nothing', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        ft8State.tx.armed = false;
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'VK9XY ZL4KX R-07', freq_hz: 535, snr: -11 }])
        );
        flushSync();
        await fireEvent.dblClick(screen.getByTitle(TO));
        await flush();
        expect(got).toHaveLength(0);
    });
});

describe('Ft8BandActivity deliberate-repeat intent', () => {
    // A contact is over on the air BEFORE the daemon finishes logging it: the
    // sequencer publishes the terminal idle first, then enriches and submits in a
    // goroutine. So `session.qsos` is still empty when the operator re-clicks, and
    // deriving the repeat intent from it alone sent allow_duplicate:false — which,
    // for two contacts inside one minute, silently discarded the second on-air
    // exchange. The engaged-call set closes that window (codex 0f08d2b2 P1).
    it('flags a repeat from a contact the daemon has not finished logging yet', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });

        // The sequencer engaged W1ABC, then went idle — no ft8-logged yet, so
        // session.qsos is still empty.
        // 14.074 MHz = 20 m, the band the click below happens on.
        ft8Link.onQso(
            {
                active: true,
                role: 'answerer',
                their_call: 'W1ABC',
                dial_freq_mhz: 14.074,
            },
            TEST_ARCHIVE
        );
        ft8Link.onQso({ active: false }, TEST_ARCHIVE);
        expect(session.qsos).toHaveLength(0);

        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(true);
    });

    // Engagement is kept per archive (ADR 0094 update), and it decides
    // allow_duplicate — which becomes Submit's `force`, a RANDOM dedupe key. So an
    // engagement from another archive's daemon (an FT8 reconnect that beat this
    // tab's verification) must not mark a first contact here as a repeat, and an
    // archive's own engagement must come back when the tab returns to it.
    it('an engagement from another archive does not flag a repeat here', async () => {
        setStoresMismatchSink(() => {});
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });

        ft8Link.onQso(
            { active: true, role: 'answerer', their_call: 'W1ABC', dial_freq_mhz: 14.074 },
            OTHER_ARCHIVE
        );
        ft8Link.onQso({ active: false }, OTHER_ARCHIVE);

        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();
        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(false);
    });

    it('Home → Contest → Home: an engagement flags a repeat only in its own archive', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        ft8Link.onQso(
            { active: true, role: 'answerer', their_call: 'W1ABC', dial_freq_mhz: 14.074 },
            TEST_ARCHIVE
        );
        ft8Link.onQso({ active: false }, TEST_ARCHIVE);

        const clickCq = async (slot: string): Promise<boolean | undefined> => {
            const r = render(Ft8BandActivity);
            ft8Link.onDecode(decode(slot, [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
            flushSync();
            // Decodes accumulate across renders: click the newest slot's row.
            await fireEvent.click(screen.getAllByText('CQ W1ABC FN42').at(-1)!);
            await flush();
            r.unmount();
            return got[got.length - 1]?.allowDuplicate;
        };
        try {
            _reloadArchiveStoresForTests();
            bindArchiveStores(OTHER_ARCHIVE); // the tab switched to Contest
            expect(await clickCq('t1')).toBe(false);
            _reloadArchiveStoresForTests();
            bindArchiveStores(TEST_ARCHIVE); // and back to Home
            expect(await clickCq('t2')).toBe(true);
        } finally {
            _reloadArchiveStoresForTests();
            bindArchiveStores(TEST_ARCHIVE);
        }
    });

    // Both consumers define a same-session duplicate as CALL + BAND. Keying the
    // engaged set on callsign alone classified the FIRST contact on a NEW band as a
    // repeat — and allow_duplicate becomes Submit's `force`, which uses a RANDOM
    // dedupe key, so that contact would lose duplicate protection outright
    // (codex a5667b00 P2).
    it('does not flag a station engaged on a DIFFERENT band', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });

        ft8Link.onQso(
            {
                active: true,
                role: 'answerer',
                their_call: 'W1ABC',
                dial_freq_mhz: 14.074, // 20 m
            },
            TEST_ARCHIVE
        );
        ft8Link.onQso({ active: false }, TEST_ARCHIVE);

        rig.band = '40m'; // band change — this is a NEW contact, not a repeat
        rig.freq = '7.074.000';
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(false);
    });

    // A reload inside the async-logging window would otherwise drop the engagement
    // before session.qsos ever learns it — the exact data-loss case (codex a5667b00
    // P1). sessionStorage survives the reload and dies with the tab.
    it('survives a reload: engagement is restored from session storage', async () => {
        setFt8OperatorCall('7Q5MLV');
        rig.band = '20m';
        ft8Link.onQso(
            {
                active: true,
                role: 'answerer',
                their_call: 'W1ABC',
                dial_freq_mhz: 14.074, // 20 m
            },
            TEST_ARCHIVE
        );
        ft8Link.onQso({ active: false }, TEST_ARCHIVE);

        // Simulate a page reload: module state is rebuilt from storage, session.qsos
        // is empty (the daemon never got to log it).
        reloadFt8EngagedFromStorage();
        session.qsos.length = 0;

        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        setFt8OperatorCall('7Q5MLV');
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(true);
    });

    // The engagement must be filed against the band the QSO is PINNED to, not
    // whatever the rig happens to show. The two are independent streams, so a band
    // change mid-contact (or a skew between them) would otherwise file a 20 m
    // contact under 40 m — and persistence would carry that error across a reload
    // (codex 18008c10 P1).
    it('attributes the engagement to the pinned dial, not live rig state', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });

        // Contact pinned to 20 m; the rig is dragged to 40 m while it runs.
        ft8Link.onQso(
            {
                active: true,
                role: 'answerer',
                their_call: 'W1ABC',
                dial_freq_mhz: 14.074,
            },
            TEST_ARCHIVE
        );
        rig.band = '40m';
        rig.freq = '7.074.000';
        ft8Link.onQso(
            {
                active: true,
                role: 'answerer',
                their_call: 'W1ABC',
                dial_freq_mhz: 14.074,
            },
            TEST_ARCHIVE
        );
        ft8Link.onQso({ active: false }, TEST_ARCHIVE);

        // On 40 m this station has NOT been worked — the mid-contact rig state must
        // not have leaked an engagement onto this band.
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(false);
    });

    it('does not flag a station this session has never engaged', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });

        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }]));
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(false);
    });
});

/*
    DECODE STALENESS — found in dogfooding, 2026-07-31.

    UA4FKT's last decode was 01:27:45 UTC. At 01:33:16 the operator clicked their
    Band Activity row and SM transmitted a full six-rung ladder at a station that
    had left the air five and a half minutes earlier. The row was still there
    because retention is by COUNT (historyMax 100) and never by AGE — exactly ONE
    decode arrived on the whole band in that window, so the cap evicted nothing.

    ACCEPTANCE CRITERION (operator-approved 2026-07-31, threshold theirs):

      When a station stops transmitting, its row stops looking workable within one
      freshness window — and I can tell "nobody is calling" apart from "the decoder
      has stopped".

    GREY, NOT REMOVE (operator's call). Deleting rows would make a quiet band look
    identical to a dead decoder, which is the confusable state the criterion names.

    THE ROW MUST AGE WITH NO NEW DECODES ARRIVING, and that is the whole subtlety —
    on the band that produced this bug, ONE decode arrived in five and a half
    minutes. A staleness test that pushes a fresh decode to trigger the re-render
    proves nothing about the case it exists for, so S3 advances the clock instead.

    UNPARSEABLE SLOT TIMES ARE NOT STALE (S4). Unknown age is not old age — the
    same discipline the daemon keeps by returning a parse error rather than
    ErrStaleDecode.
*/
describe('Ft8BandActivity staleness', () => {
    const MINUTE = 60_000;
    const ago = (ms: number): string => new Date(Date.now() - ms).toISOString();

    // S1 — THE DISCRIMINATOR. A recent decode is worked exactly as before. Without
    // it, an implementation that refused every click would pass S2 and S3.
    it('works a fresh row normally', async () => {
        setFt8OperatorCall('7Q5MLV');
        const calls: Ft8WorkArgs[] = [];
        armReady({
            workCaller: (a) => {
                calls.push(a);
                return okResult();
            },
        });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(ago(30_000), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        flushSync();

        await fireEvent.click(screen.getByText('7Q5MLV PA3KUS JO21'));
        await flush();

        expect(calls).toHaveLength(1);
    });

    // S2 — THE CRITERION. A decode older than the limit keys nothing, and says why.
    it('does not transmit when a stale row is clicked, and explains', async () => {
        setFt8OperatorCall('7Q5MLV');
        let worked = 0;
        armReady({
            workCaller: () => {
                worked++;
                return okResult();
            },
        });
        render(Ft8BandActivity);
        // The old row, then a NEWER slot that establishes where the daemon's clock
        // is now. A lone decode cannot be stale — it is the most recent thing the
        // daemon has said — so staleness needs later activity to be measured against.
        ft8Link.onDecode(
            decode(ago(4 * MINUTE), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        ft8Link.onDecode(decode(ago(0), [{ text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -12 }]));
        flushSync();

        await fireEvent.click(screen.getByText('7Q5MLV PA3KUS JO21'));
        await flush();

        expect(worked).toBe(0);
        // Told, not silently ignored — the criterion's "tell it apart from the click
        // not registering" clause.
        expect(toastsState.items.map((t) => t.message).join(' ')).toMatch(/too old|stale/i);
        // And visibly not workable, so the click is discouraged before it happens.
        const row = screen.getByText('7Q5MLV PA3KUS JO21').closest('tr');
        expect(row?.className).toMatch(/opacity/);
    });

    // S3 — IT AGES ON ITS OWN. No new decode arrives; only time passes. This is the
    // case the bug actually occurred in, and the one a decode-driven re-render
    // cannot cover.
    it('greys a row that ages past the limit with no new decodes arriving', async () => {
        vi.useFakeTimers();
        try {
            setFt8OperatorCall('7Q5MLV');
            armReady();
            render(Ft8BandActivity);
            ft8Link.onDecode(
                decode(new Date().toISOString(), [
                    { text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 },
                ])
            );
            flushSync();

            const row = () => screen.getByText('7Q5MLV PA3KUS JO21').closest('tr');
            expect(row()?.className).not.toMatch(/opacity/);

            // Nothing pushed — the band has simply gone quiet.
            await vi.advanceTimersByTimeAsync(4 * MINUTE);
            flushSync();

            expect(row()?.className).toMatch(/opacity/);
        } finally {
            vi.useRealTimers();
        }
    });

    // S5 — CLOCK SKEW MUST NOT BLOCK A LIVE BAND (codex 9d7a3f46 P1). Staleness is
    // measured against the DAEMON's clock, so a browser running minutes fast must
    // not grey every row on arrival and refuse every click while the daemon — which
    // would have accepted them — never sees the request. Operating the SPA from
    // another machine on the LAN is enough to meet this.
    //
    // Calibrated from the HTTP `Date` header, NOT from a decode frame: the FT8 hub
    // replays the last decode to every new subscriber, so a tab opened after
    // capture stopped would otherwise adopt an ancient slot as "now" and make its
    // own stale rows look fresh (codex 0d85428e P2).
    it('works rows normally when the browser clock runs ahead of the daemon', async () => {
        setFt8OperatorCall('7Q5MLV');
        const calls: Ft8WorkArgs[] = [];
        armReady({
            workCaller: (a) => {
                calls.push(a);
                return okResult();
            },
        });
        // The daemon is 20 minutes behind this browser.
        noteDaemonDate(new Date(Date.now() - 20 * MINUTE).toUTCString());
        render(Ft8BandActivity);

        // A decode that is CURRENT by the daemon's clock, and ancient by ours.
        ft8Link.onDecode(
            decode(ago(20 * MINUTE), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        flushSync();

        const row = screen.getByText('7Q5MLV PA3KUS JO21');
        expect(row.closest('tr')?.className).not.toMatch(/opacity/);

        await fireEvent.click(row);
        await flush();
        expect(calls).toHaveLength(1);
    });

    // S6 — A REPLAYED DECODE MUST NOT MOVE THE CLOCK. The hub replays the last
    // decode frame to a new subscriber, so a tab opened long after capture stopped
    // receives an ancient slot as its FIRST frame. Calibrating from that would
    // declare it "now" and make every stale row workable again — the guard
    // defeating itself, with the daemon then rejecting the click.
    it('a decode frame does not recalibrate the clock', async () => {
        setFt8OperatorCall('7Q5MLV');
        let worked = 0;
        armReady({
            workCaller: () => {
                worked++;
                return okResult();
            },
        });
        render(Ft8BandActivity);

        // Exactly the replay shape: one ancient frame, arriving now, as the first
        // thing this tab sees. Uncalibrated, so browser-now stands in for daemon-now.
        ft8Link.onDecode(
            decode(ago(20 * MINUTE), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        flushSync();

        const row = screen.getByText('7Q5MLV PA3KUS JO21');
        expect(row.closest('tr')?.className).toMatch(/opacity/);
        await fireEvent.click(row);
        await flush();
        expect(worked).toBe(0);
    });

    // S7 — FAIL OPEN WHEN THE CLOCK IS NOT TRUSTWORTHY (codex 503f31c7 P2). A
    // suspended laptop freezes the monotonic clock while wall time runs on, and
    // from inside the page that is indistinguishable from a wall-clock step. The
    // client therefore stops claiming to know: nothing is greyed, every click goes
    // through, and the daemon — which holds the only clock that matters — decides.
    //
    // Failing open rather than closed is the load-bearing choice. Closed would
    // re-create the previous round's deadlock: greyed rows block clicks, and the
    // requests that would recalibrate the clock are exactly those clicks.
    it('does not grey or block anything while the clock is untrustworthy', async () => {
        setFt8OperatorCall('7Q5MLV');
        const calls: Ft8WorkArgs[] = [];
        armReady({
            workCaller: (a) => {
                calls.push(a);
                return okResult();
            },
        });
        // Faked BEFORE render, or the component's re-check interval is a real one
        // that advanceTimersByTime cannot drive. Only the timers — Date and
        // performance stay real until the suspend is modelled below.
        vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
        noteDaemonDate(new Date().toUTCString());
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(ago(10 * MINUTE), [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }])
        );
        ft8Link.onDecode(decode(ago(0), [{ text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -12 }]));
        flushSync();
        // Stale while the clock is believed — the discriminator for what follows.
        expect(screen.getByText('7Q5MLV PA3KUS JO21').closest('tr')?.className).toMatch(/opacity/);

        // The machine sleeps: wall time advances, monotonic time does not. Only the
        // INTERVAL is faked — Date/performance stay under the spies below, which are
        // what model the suspend.
        const perfFrozen = performance.now();
        const wallAfterSleep = Date.now() + 10 * MINUTE;
        vi.spyOn(performance, 'now').mockReturnValue(perfFrozen);
        vi.spyOn(Date, 'now').mockReturnValue(wallAfterSleep);
        // The component re-checks on its own tick, which is how a resumed tab
        // notices without any decode arriving.
        vi.advanceTimersByTime(6000);
        flushSync();
        expect(screen.getByText('7Q5MLV PA3KUS JO21').closest('tr')?.className).not.toMatch(
            /opacity/
        );

        await fireEvent.click(screen.getByText('7Q5MLV PA3KUS JO21'));
        await flush();
        expect(calls).toHaveLength(1);
        vi.useRealTimers();
        vi.restoreAllMocks();
    });

    // S4 — an unparseable slot time is NOT stale. Unknown age is not old age, and
    // refusing on a fact we do not have would be worse than allowing the click.
    it('treats a decode with an unparseable slot time as workable', async () => {
        setFt8OperatorCall('7Q5MLV');
        const calls: Ft8WorkArgs[] = [];
        armReady({
            workCaller: (a) => {
                calls.push(a);
                return okResult();
            },
        });
        render(Ft8BandActivity);
        ft8Link.onDecode(decode('t1', [{ text: '7Q5MLV PA3KUS JO21', freq_hz: 800, snr: 2 }]));
        flushSync();

        await fireEvent.click(screen.getByText('7Q5MLV PA3KUS JO21'));
        await flush();

        expect(calls).toHaveLength(1);
    });
});

/*
    WORKED-vs-ENGAGED TOAST WORDING — ADR 0065 fork 4 (operator-ratified
    2026-08-07). Live failure: VK5GR, 2026-08-07 07:20 — worked at 07:15:49,
    no reply, abandoned 07:17:24; the re-click's toast claimed "already worked
    this session" when nothing had been logged (the ENGAGED set deliberately
    includes abandoned contacts — the safe direction for allow_duplicate, the
    wrong word for the operator).

    The rule: "already worked" is RESERVED for a session.qsos hit (a logged
    QSO). An engaged-only hit says "started earlier — nothing was logged", so
    the operator can tell a real duplicate from a failed earlier attempt.
    The MECHANISM is unchanged either way: allowDuplicate / repeat stay true
    for both evidence levels.

    Fixture honesty: WS1/WS4 differentiate old vs new (the old code emits
    "already worked" on an engaged-only fixture). WS2 is the reservation
    guard (identical output before and after — it pins that the split did not
    cost the logged case its wording). WS3 differentiates against an
    implementation that checks the engaged set first.
*/
describe('Ft8BandActivity worked-vs-engaged toast wording', () => {
    function engage(call: string): void {
        // Sequencer engaged the call on 20 m (dial 14.074), then went idle —
        // nothing logged, session.qsos stays empty.
        ft8Link.onQso(
            { active: true, role: 'answerer', their_call: call, dial_freq_mhz: 14.074 },
            TEST_ARCHIVE
        );
        ft8Link.onQso({ active: false }, TEST_ARCHIVE);
    }

    function logQso(call: string): void {
        session.qsos.push({
            id: 1,
            callsign: call,
            timeOn: '05:20:09',
            band: '20m',
            mode: 'FT8',
            rstSent: '-07',
            rstRcvd: '-10',
            name: '',
            country: '',
            comment: '',
        });
    }

    const toastText = (): string => toastsState.items.map((t) => t.message).join(' | ');

    // WS1 — answer path, engaged-only: truthful wording, mechanism untouched.
    // The words are the operator's ruling 5 of 2026-11-27, which replaced ADR
    // 0065's ("You started {call} earlier this session — nothing was logged.
    // Working as new."): the page cannot know which operating session an
    // attempt was started under, nor that nothing was logged, and the message
    // is shown before the daemon has accepted the start.
    it('an engaged-but-unlogged station toasts "Earlier attempt with {call} on {band}.", and claims nothing more', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        engage('W1ABC');
        expect(session.qsos).toHaveLength(0);

        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }])
        );
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(toastsState.items.map((t) => t.message)).toEqual([
            'Earlier attempt with W1ABC on 20m.',
        ]);
        // The deliberate-repeat mechanism is NOT demoted by the wording split.
        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(true);
    });

    // WS2 — answer path, logged: the reserved wording survives the split.
    it('a genuinely logged station keeps the "already worked — working again" toast', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        logQso('W1ABC');

        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }])
        );
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(toastText()).toMatch(/W1ABC already worked this session — working again/);
        expect(toastText()).not.toMatch(/nothing was logged/i);
        expect(got).toHaveLength(1);
        expect(got[0].allowDuplicate).toBe(true);
    });

    // WS3 — logged outranks engaged: the async-logging window ends with BOTH
    // sources true, and the stronger (truthful) claim must win.
    it('a station both engaged and logged toasts "already worked", not "started earlier"', async () => {
        setFt8OperatorCall('7Q5MLV');
        armReady({ answerCq: okResult });
        engage('W1ABC');
        logQso('W1ABC');

        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }])
        );
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();

        expect(toastText()).toMatch(/already worked/i);
        expect(toastText()).not.toMatch(/nothing was logged/i);
    });

    /*
        While the page cannot vouch for the rows (W-0029 part 6, the operator's
        ruling 5, 2026-11-27): the flag that lets a repeat be STORED goes on
        being set from what is on screen, and no message is shown. A message
        is a claim; the flag only ever lets a contact be stored, and without
        it a repeat inside one minute is dropped unlogged.

        The flag and each message are asserted separately: a rule that
        silenced the message by dropping the evidence would also drop the flag.
    */
    describe('while the Session is behind, or a control is not settled', () => {
        async function clickCq(): Promise<Ft8AnswerArgs[]> {
            setFt8OperatorCall('7Q5MLV');
            const got: Ft8AnswerArgs[] = [];
            armReady({ answerCq: (a) => (got.push(a), okResult()) });
            render(Ft8BandActivity);
            ft8Link.onDecode(
                decode(freshSlot('even'), [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }])
            );
            flushSync();
            await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
            await flush();
            return got;
        }

        it.each(['reading', 'failed', 'stream'] as const)(
            'behind (%s), a logged station: the flag is sent and nothing is said',
            async (hold) => {
                logQso('W1ABC');
                session.behind = true;
                session.hold = hold;

                const got = await clickCq();

                expect(got).toHaveLength(1);
                expect(got[0].allowDuplicate).toBe(true);
                expect(toastsState.items).toEqual([]);
            }
        );

        it('behind, an earlier attempt alone: the flag is sent and nothing is said', async () => {
            engage('W1ABC');
            session.behind = true;
            session.hold = 'failed';

            const got = await clickCq();

            expect(got[0].allowDuplicate).toBe(true);
            expect(toastsState.items).toEqual([]);
        });

        it.each(['out', 'unknown'] as const)(
            'a control "%s" with no session shown, an earlier attempt alone: the flag is sent and nothing is said',
            async (standing) => {
                engage('W1ABC');
                // No session is shown, so nothing is "behind": the control's
                // standing is what says the session is not known.
                sessionStateDrawn({
                    archiveId: TEST_ARCHIVE,
                    generation: 4,
                    state: 'none',
                    session: null,
                });
                sessionControlStands(standing);
                expect(session.behind).toBe(false);

                const got = await clickCq();

                expect(got[0].allowDuplicate).toBe(true);
                expect(toastsState.items).toEqual([]);
            }
        );

        it('behind, a station never worked or started: no flag, and nothing is said', async () => {
            logQso('K9ZZZ');
            session.behind = true;
            session.hold = 'reading';

            const got = await clickCq();

            expect(got[0].allowDuplicate).toBe(false);
            expect(toastsState.items).toEqual([]);
        });

        // The two sequences Codex named (codex-288), with the real Session
        // producing "behind" from what happened.
        const S1 = '01a1f83c-da20-7000-8000-0000000000a1';
        const S2 = '01a1f83c-da20-7000-8000-0000000000a2';
        const rowOf = (call: string) => ({
            uuid: '01a21282-0000-7000-8000-0000000000b1',
            call,
            timeOn: '052009',
            band: '20m',
            mode: 'FT8',
            rstSent: '-07',
            rstRcvd: '-10',
            name: '',
            country: '',
            comment: '',
            emailed: false,
        });
        const openState = (id: string, generation: number) => ({
            archiveId: TEST_ARCHIVE,
            generation,
            state: 'open' as const,
            session: {
                id,
                openedAt: '2026-11-25T09:15:00Z',
                sittingStartedAt: '2026-11-25T09:15:00Z',
            },
        });
        function daemonRows(): ((a: SessionRowsReadLike) => void)[] {
            const sent: ((a: SessionRowsReadLike) => void)[] = [];
            setSessionPorts({
                readRows: () => new Promise<SessionRowsReadLike>((r) => sent.push(r)),
                readState: () => Promise.resolve('drawn' as const),
                archive: () => TEST_ARCHIVE,
            });
            return sent;
        }
        const rowsOf = (id: string, generation: number, calls: string[]): SessionRowsReadLike => ({
            kind: 'ok',
            archiveId: TEST_ARCHIVE,
            generation,
            sessionId: id,
            members: calls.map(rowOf),
        });

        it("a contact's call was edited and the rows are being read again: the old call sets the flag and is not said to be worked", async () => {
            const sent = daemonRows();
            sessionStateDrawn(openState(S1, 4));
            sent[0](rowsOf(S1, 4, ['W1ABC']));
            await flush();
            expect(session.behind).toBe(false);

            // The contact is edited elsewhere (its call corrected to W1ABD):
            // the rows are asked for again, and that answer is held.
            refreshSessionRows();
            expect(session.behind).toBe(true);

            const got = await clickCq();

            expect(got[0].allowDuplicate).toBe(true);
            expect(toastsState.items).toEqual([]);
        });

        it('a contact that ran across New, replayed, chosen again before its row is drawn: the flag is sent, and it is never "worked" nor "nothing was logged"', async () => {
            const sent = daemonRows();
            sessionStateDrawn(openState(S1, 4));
            sent[0](rowsOf(S1, 4, []));
            await flush();
            // The contact starts in S1.
            const running = {
                active: true,
                role: 'answerer',
                their_call: 'W1ABC',
                dial_freq_mhz: 14.074,
            };
            ft8Link.onQso(running, TEST_ARCHIVE);
            // New: another session is drawn, and its rows are being read.
            sessionStateDrawn(openState(S2, 6));
            // The stream reconnects and replays the running contact; it then ends.
            ft8Link.onQso(running, TEST_ARCHIVE);
            ft8Link.onQso({ active: false }, TEST_ARCHIVE);
            expect(session.behind).toBe(true);

            const got = await clickCq();
            expect(got[0].allowDuplicate).toBe(true);
            expect(toastsState.items).toEqual([]);

            // That attempt runs and ends too (the daemon confirms it, which
            // releases the click's latch).
            ft8Link.onQso(running, TEST_ARCHIVE);
            flushSync();
            ft8Link.onQso({ active: false }, TEST_ARCHIVE);
            flushSync();
            // The new session's rows are drawn, and the contact's row is not
            // among them yet (it is stored after the exchange ends). What the
            // page can say is that an attempt was made, and no more.
            sent[1](rowsOf(S2, 6, []));
            await flush();
            expect(session.behind).toBe(false);
            resetToasts();
            await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
            await flush();

            expect(got).toHaveLength(2);
            expect(got[1].allowDuplicate).toBe(true);
            expect(toastsState.items.map((t) => t.message)).toEqual([
                'Earlier attempt with W1ABC on 20m.',
            ]);
        });
    });

    // WS4 retired with the curated stack (ADR 0067): ctrl+click now POSTs the
    // bag verb with no worked-before interception — bagging is itself the
    // operator's deliberate choice, and the daemon's list is the source of
    // truth for who is workable. The engaged/logged wording split above still
    // governs the ANSWER paths, which is where a TX actually starts.
});

/*
    CLICK GRAMMAR UNDER THE ONE-RULE MODEL — ADR 0067 (supersedes the ADR 0065
    per-click intent grammar AW1–AW5 that lived here). The click no longer
    carries any run intent: the session's Answer mode ALONE decides how a run
    treats callers, and the wrapper stamps it on every start (pinned in
    ft8AutoWork.svelte.test.ts). What remains for this file is the negative
    space: the old arming chord must start NOTHING, and plain ctrl/cmd+click
    stays capture-only (it bags — see the bag describe above).
*/
describe('Ft8BandActivity click grammar (ADR 0067)', () => {
    it('AW1: the old arming chord (ctrl+shift+click on a CQ) starts no TX and posts no verb', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        const bagged: string[] = [];
        armReady({
            answerCq: (a) => (got.push(a), okResult()),
            bagAnswerer: (c) => (bagged.push(c), okResult()),
        });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }])
        );
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'), {
            ctrlKey: true,
            shiftKey: true,
        });
        await flush();
        expect(got).toHaveLength(0); // no answer — the chord is not a TX gesture
        expect(bagged).toHaveLength(0); // and a CQ row is not a caller to bag
    });

    it('AW2: a plain CQ click answers exactly once — the mode, not the click, shapes the run', async () => {
        setFt8OperatorCall('7Q5MLV');
        const got: Ft8AnswerArgs[] = [];
        armReady({ answerCq: (a) => (got.push(a), okResult()) });
        render(Ft8BandActivity);
        ft8Link.onDecode(
            decode(freshSlot('even'), [{ text: 'CQ W1ABC FN42', freq_hz: 1200, snr: -12 }])
        );
        flushSync();
        await fireEvent.click(screen.getByText('CQ W1ABC FN42'));
        await flush();
        expect(got).toHaveLength(1);
        expect(got[0].theirCall).toBe('W1ABC');
    });
});
