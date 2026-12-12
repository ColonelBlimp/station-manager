// FT8 state-machine tests — the transitions the SSE transport feeds (transport
// routing itself is covered in ft8-sse.test.ts). Decode feed accumulate/single/
// cap, slot heartbeat, tx/qso mirrors, and the view-scoped lifecycle.

import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { TEST_ARCHIVE } from '../../test/archive';
import {
    ft8State,
    ft8Link,
    setFt8DisplayPrefs,
    setFt8LoggedSink,
    setFt8Transport,
    setFt8Claimer,
    reclaimFt8,
    QUIET_RECLAIMS,
    QUIET_RECLAIM_STEP_MS,
    setFt8TxActions,
    setFt8AdmissionGate,
    armTx,
    callCq,
    answerCq,
    workCaller,
    abandonQso,
    startFt8,
    type ClaimResult,
    stopFt8,
    resetFt8ForTests,
    type Ft8TxActions,
    setFt8SessionEndedSink,
} from './ft8.svelte';
import type { DecodeReport, Ft8EventHandlers } from '../api/ft8-sse';

beforeEach(() => {
    resetFt8ForTests();
    // The profile claim stands for every case not about the claim itself: the
    // TX-intent gate (ADR 0080) is pinned in its own describe below.
    ft8State.claimed = true;
    ft8State.connected = true;
});

function decodeSlot(
    startUtc: string,
    lines: { text: string; freq_hz: number; snr: number }[]
): DecodeReport {
    return {
        slot: { start_utc: startUtc, period: 'even' },
        decodes: lines.map((l) => ({ ...l, dt_s: 0.1 })),
    };
}

describe('decode feed', () => {
    it('accumulates newest-slot-first, frequency-ascending within a slot', () => {
        ft8Link.onDecode(
            decodeSlot('t1', [
                { text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -12 },
                { text: 'CQ JA1XYZ PM95', freq_hz: 800, snr: -15 },
            ])
        );
        // Within-slot: freq-ascending (800 before 1500).
        expect(ft8State.decodes.map((d) => d.freqHz)).toEqual([800, 1500]);

        ft8Link.onDecode(decodeSlot('t2', [{ text: 'CQ VE3XYZ FN03', freq_hz: 1660, snr: -9 }]));
        // Newest slot on top.
        expect(ft8State.decodes.map((d) => d.text)).toEqual([
            'CQ VE3XYZ FN03',
            'CQ JA1XYZ PM95',
            'CQ W1ABC FN42',
        ]);
    });

    it('single feed mode shows only the latest slot', () => {
        setFt8DisplayPrefs({ feedMode: 'single' });
        ft8Link.onDecode(decodeSlot('t1', [{ text: 'A', freq_hz: 1000, snr: -1 }]));
        ft8Link.onDecode(decodeSlot('t2', [{ text: 'B', freq_hz: 1000, snr: -1 }]));
        expect(ft8State.decodes.map((d) => d.text)).toEqual(['B']);
    });

    it('caps the feed at historyMax', () => {
        setFt8DisplayPrefs({ historyMax: 3 });
        for (let i = 0; i < 5; i++) {
            ft8Link.onDecode(decodeSlot(`t${i}`, [{ text: `m${i}`, freq_hz: 1000, snr: -1 }]));
        }
        expect(ft8State.decodes).toHaveLength(3);
        expect(ft8State.decodes[0].text).toBe('m4'); // newest kept
    });

    it('a silent slot advances the slot clock but adds no rows', () => {
        ft8Link.onDecode(decodeSlot('t1', [{ text: 'A', freq_hz: 1000, snr: -1 }]));
        ft8Link.onDecode({ slot: { start_utc: 't2', period: 'odd' }, decodes: null });
        expect(ft8State.slot?.start_utc).toBe('t2'); // heartbeat advanced
        expect(ft8State.decodes.map((d) => d.text)).toEqual(['A']); // unchanged
    });

    it('assigns unique keyed-each ids across slots', () => {
        ft8Link.onDecode(decodeSlot('t1', [{ text: 'A', freq_hz: 1000, snr: -1 }]));
        ft8Link.onDecode(decodeSlot('t2', [{ text: 'B', freq_hz: 1000, snr: -1 }]));
        const ids = ft8State.decodes.map((d) => d.id);
        expect(new Set(ids).size).toBe(ids.length);
    });

    // Review P1 (2026-08-07): a report captured before a QSY can ARRIVE after
    // the band-change watcher cleared the feed — publication lags capture by
    // the decode (~0.7–1.6 s) — and its rows would repopulate the new band's
    // view with the old band's stations. The report now stamps the dial its
    // slot was captured on; rows join the feed only when that dial's band
    // matches the band the view is on. The heartbeat still ticks either way,
    // and a report with no stamp (older daemon, no CAT) keeps today's
    // fail-open display behaviour.
    it('drops a late report whose capture dial belongs to another band', () => {
        ft8State.noteOperatingBand('15m'); // the view is on 15m after a QSY

        ft8Link.onDecode({
            slot: { start_utc: 't-late', period: 'even' },
            dial_mhz: 14.074, // captured before the QSY, on 20m
            decodes: [{ text: 'CQ W1ABC FN42', freq_hz: 1500, snr: -12, dt_s: 0.1 }],
        });
        expect(ft8State.decodes).toEqual([]);
        expect(ft8State.slot?.start_utc).toBe('t-late'); // slot clock still ticks

        ft8Link.onDecode({
            slot: { start_utc: 't-ok', period: 'odd' },
            dial_mhz: 21.074, // captured on the band the view is on
            decodes: [{ text: 'CQ JA1XYZ PM95', freq_hz: 800, snr: -15, dt_s: 0.1 }],
        });
        expect(ft8State.decodes.map((d) => d.text)).toEqual(['CQ JA1XYZ PM95']);

        ft8Link.onDecode({
            slot: { start_utc: 't-nodial', period: 'even' },
            decodes: [{ text: 'CQ VE3XYZ FN03', freq_hz: 1660, snr: -9, dt_s: 0.1 }],
        });
        expect(ft8State.decodes.map((d) => d.text)).toContain('CQ VE3XYZ FN03');
    });
});

describe('occupancy + status mirrors', () => {
    it('onOccupancy fills passband, busy bands and clear offsets', () => {
        ft8Link.onOccupancy({
            slot: { start_utc: 't', period: 'even' },
            passband: { low_hz: 300, high_hz: 2800 },
            signal_width_hz: 60,
            occupied: [{ low_hz: 1000, high_hz: 1050 }],
            suggested: [1500, 700],
        });
        expect(ft8State.passbandLow).toBe(300);
        expect(ft8State.passbandHigh).toBe(2800);
        expect(ft8State.signalWidth).toBe(60);
        expect(ft8State.occupied).toHaveLength(1);
        expect(ft8State.suggested).toEqual([1500, 700]);
    });

    it('onTx / onQso mirror the wire payload (snake → camel)', () => {
        ft8Link.onTx({
            armed: true,
            transmitting: true,
            offset_hz: 1500,
            message: 'K1ABC PJ4 R-08',
        });
        expect(ft8State.tx.armed).toBe(true);
        expect(ft8State.tx.offsetHz).toBe(1500);

        ft8Link.onQso(
            { active: true, role: 'answerer', their_call: 'PJ4/NA2AA', max_repeats: 6 },
            TEST_ARCHIVE
        );
        expect(ft8State.qso.theirCall).toBe('PJ4/NA2AA');
        expect(ft8State.qso.maxRepeats).toBe(6);
    });

    // ADR 0065 operator_pick: the candidate list the pile-up drawer renders comes
    // from these two frame fields — daemon rules in internal/ft8/operatorpick_test.go.
    it('onQso maps answer_mode + the operator_pick answerer list', () => {
        ft8Link.onQso(
            {
                active: true,
                role: 'caller',
                state: 'calling-cq',
                answer_mode: 'operator_pick',
                answerers: [{ call: 'DL9UW', snr: -8 }],
            },
            TEST_ARCHIVE
        );
        expect(ft8State.qso.answerMode).toBe('operator_pick');
        expect(ft8State.qso.answerers).toEqual([{ call: 'DL9UW', snr: -8 }]);

        // Absent on the wire (idle frames, auto-mode runs) → empty, never stale:
        // a terminal frame must clear the drawer with the run (daemon rule 10).
        ft8Link.onQso({ active: false }, TEST_ARCHIVE);
        expect(ft8State.qso.answerMode).toBe('');
        expect(ft8State.qso.answerers).toEqual([]);
    });

    it('onLogged routes to the injected sink', () => {
        const seen: string[] = [];
        setFt8LoggedSink((p) => seen.push(p.uuid ?? ''));
        ft8Link.onLogged({ uuid: 'u-1', callsign: 'PJ4/NA2AA' }, TEST_ARCHIVE);
        expect(seen).toEqual(['u-1']);
    });
});

describe('parity-aware occupancy', () => {
    function occ(
        period: 'even' | 'odd',
        occupied: { low_hz: number; high_hz: number }[],
        suggested: number[]
    ) {
        return {
            slot: { start_utc: 't', period },
            passband: { low_hz: 200, high_hz: 3000 },
            signal_width_hz: 50,
            occupied,
            suggested,
        };
    }

    it('keeps even + odd snapshots apart and shows the manual pick when idle', () => {
        ft8Link.onOccupancy(occ('even', [{ low_hz: 1000, high_hz: 1050 }], [1500]));
        ft8Link.onOccupancy(occ('odd', [], [2000]));

        expect(ft8State.shownParity).toBe('even'); // idle default
        expect(ft8State.occupied).toHaveLength(1);
        expect(ft8State.suggested).toEqual([1500]);

        ft8State.setOccupancyParity('odd');
        expect(ft8State.shownParity).toBe('odd');
        expect(ft8State.occupied).toEqual([]);
        expect(ft8State.suggested).toEqual([2000]);
        expect(ft8State.effectiveOffset).toBe(2000); // auto-pick follows the shown parity
    });

    it('during a QSO the shown parity LOCKS to the TX slot (opposite the worked station)', () => {
        ft8Link.onOccupancy(occ('even', [], [1500]));
        ft8Link.onOccupancy(occ('odd', [], [2000]));
        ft8State.setOccupancyParity('even'); // manual pick would be even…

        // …but their CQ is on even → we TX on odd → show odd, toggle locked.
        ft8Link.onQso(
            {
                active: true,
                role: 'answerer',
                their_call: 'W1ABC',
                their_period: 'even',
            },
            TEST_ARCHIVE
        );
        expect(ft8State.occupancyParityLocked).toBe(true);
        expect(ft8State.shownParity).toBe('odd');
        expect(ft8State.suggested).toEqual([2000]); // odd snapshot, not the manual even
    });

    it('hasOccupancy is false until the SHOWN parity has a snapshot', () => {
        expect(ft8State.hasOccupancy).toBe(false); // nothing yet (shown even)
        ft8Link.onOccupancy(occ('odd', [], [2000])); // only odd arrived
        expect(ft8State.hasOccupancy).toBe(false); // still showing even → no snapshot
        ft8State.setOccupancyParity('odd');
        expect(ft8State.hasOccupancy).toBe(true);
    });
});

describe('effectiveOffset', () => {
    it('prefers the operator pick, else the daemon top clear offset, else null', () => {
        expect(ft8State.effectiveOffset).toBeNull(); // nothing known yet
        ft8State.suggestedByParity.even = [1400, 900]; // idle shows the even snapshot
        expect(ft8State.effectiveOffset).toBe(1400); // daemon's best
        ft8State.selectedOffset = 2100;
        expect(ft8State.effectiveOffset).toBe(2100); // explicit pick wins
    });

    it('survives a view toggle (stopFt8 keeps the operator pick, clears stream data)', () => {
        ft8State.selectedOffset = 1750;
        ft8State.suggestedByParity.even = [800];
        stopFt8();
        expect(ft8State.selectedOffset).toBe(1750); // pick retained
        expect(ft8State.suggested).toEqual([]); // stream data cleared
    });

    it('selectOffset pins the pick, ending the auto fallback', () => {
        ft8State.suggestedByParity.even = [900];
        expect(ft8State.effectiveOffset).toBe(900); // auto
        ft8State.selectOffset(1234);
        expect(ft8State.selectedOffset).toBe(1234);
        expect(ft8State.effectiveOffset).toBe(1234); // pinned
    });

    it('persists the pick to localStorage so it survives a page reload (daemon redeploy)', () => {
        ft8State.selectOffset(1234);
        expect(localStorage.getItem('sm.ft8.selectedOffset')).toBe('1234');
        // The reset seam clears it too, so a fresh session starts on auto.
        resetFt8ForTests();
        expect(localStorage.getItem('sm.ft8.selectedOffset')).toBeNull();
    });
});

describe('occupancy view toggle', () => {
    it('defaults to spectrum and switches presentation without touching the pick', () => {
        expect(ft8State.occupancyView).toBe('spectrum'); // operator default, 2026-07-13
        ft8State.selectedOffset = 1500;
        ft8State.setOccupancyView('channels');
        expect(ft8State.occupancyView).toBe('channels');
        expect(ft8State.selectedOffset).toBe(1500); // view choice ≠ offset pick
    });
});

describe('TX action wrappers', () => {
    function recorder(): { calls: string[]; actions: Ft8TxActions } {
        const calls: string[] = [];
        const ok = Promise.resolve({ ok: true, message: '' });
        return {
            calls,
            actions: {
                arm: (a) => (
                    calls.push(`arm:${a}`),
                    Promise.resolve({ kind: 'accepted' as const })
                ),
                callCq: (o, f, p) => (calls.push(`cq:${o}:${f}:${p}`), ok),
                answerCq: (a) => (calls.push(`answer:${a.theirCall}:${a.fd}`), ok),
                workCaller: (a) => (calls.push(`work:${a.theirCall}`), ok),
                abandon: () => (calls.push('abandon'), ok),
                next: () => (calls.push('next'), ok),
                stopAutoWork: () => (calls.push('stopAutoWork'), ok),
                pickAnswerer: () => (calls.push('pickAnswerer'), ok),
                bagAnswerer: (c) => (calls.push(`bag:${c}`), ok),
                unbagAnswerer: (c) => (calls.push(`unbag:${c}`), ok),
                resumeDrain: () => (calls.push('resumeDrain'), ok),
                ignoreHold: () =>
                    Promise.resolve({ ok: false as const, stale: false, message: '' }),
                skip: (a) => (calls.push(`skip:${a}`), ok),
            },
        };
    }

    it('forward to the injected actions', async () => {
        const { calls, actions } = recorder();
        setFt8TxActions(actions);
        await armTx(true);
        await callCq(1500, 14.074, 'odd');
        await answerCq({
            theirCall: 'W1ABC',
            theirGrid: 'FN42',
            slotUtc: 't',
            offsetHz: 1500,
            opFreqMHz: 14.074,
            fd: false,
            theirSnr: -12,
        });
        await workCaller({
            theirCall: 'DL9UW',
            theirGrid: 'JO21',
            theirSnr: -5,
            slotUtc: 't',
            offsetHz: 1500,
            opFreqMHz: 14.074,
        });
        await abandonQso();
        expect(calls).toEqual([
            'arm:true',
            'cq:1500:14.074:odd',
            'answer:W1ABC:false',
            'work:DL9UW',
            'abandon',
        ]);
    });

    it('return an unavailable result when no actions are wired', async () => {
        const r = await armTx(true); // resetFt8ForTests cleared the seam
        expect(r.status).toBe('failed');
        if (r.status !== 'failed') return;
        expect(r.kind).toBe('transport'); // nothing was sent — not a daemon refusal
        expect(r.message).toMatch(/unavailable/i);
    });
});

/*
    F-04 confirm-by-push for the FT8 arm (ADR 0078; operator-ratified 2026-09-05).
    Arming grants permission to key but transmits nothing; the daemon 202s the
    intent and the authoritative state arrives on the ft8-tx SSE. A fired timeout
    is therefore outcome-UNKNOWN, reconciled against the next VALID ft8-tx frame
    matching the requested state — never a definite failure, never a claim of
    success. The control has NO optimistic state: it renders only pushed state,
    so a timed-out disarm can never show TX as down.

    Result (FT8-specific, deliberately smaller than the rig family's — no
    alreadySatisfied, no rollback): accepted (a 202) | observed (timeout, then a
    matching frame inside the 2 s grace) | unknown (grace exhausted) |
    failed{refused|transport} | superseded (a newer opposite request, silent).
    Every terminal result cancels the watch and its timer.

    Fake timers: only a FIRED timeout ever enters the grace; a prompt 202,
    refusal, transport failure or supersession resolves without the clock.
*/
describe('FT8 arm confirm-by-push (F-04)', () => {
    const ENABLE_UNKNOWN =
        "Couldn't confirm that TX was enabled. The control will update when Station Manager reports its state.";
    const DISABLE_UNKNOWN =
        "Couldn't confirm that TX was disabled. Check the radio; the control will update when Station Manager reports its state.";

    beforeEach(() => {
        vi.useFakeTimers();
    });
    afterEach(() => {
        vi.useRealTimers();
    });

    /** Wire a seam whose arm returns `outcome`; EVERY other action records 'OTHER'
     *  so the seam-isolation rule can assert arming touches no transmit path. */
    function armSeam(outcome: () => Promise<unknown>): string[] {
        const calls: string[] = [];
        const other = (): Promise<{ ok: boolean; message: string }> => {
            calls.push('OTHER');
            return Promise.resolve({ ok: true, message: '' });
        };
        setFt8TxActions({
            arm: (a) => {
                calls.push(`arm:${a}`);
                return outcome() as Promise<never>;
            },
            callCq: other,
            answerCq: other,
            workCaller: other,
            abandon: other,
            skip: other,
            next: other,
            stopAutoWork: other,
            pickAnswerer: other,
            bagAnswerer: other,
            unbagAnswerer: other,
            resumeDrain: other,
            ignoreHold: () => Promise.resolve({ ok: false as const, stale: false, message: '' }),
        });
        return calls;
    }
    const timedOut = () => Promise.resolve({ kind: 'timedOut', message: 'request timed out' });
    const frame = (armed: boolean): void => ft8Link.onTx({ armed, transmitting: false });

    it('a 202 resolves accepted without the clock, and the control stays pushed-state only', async () => {
        armSeam(() => Promise.resolve({ kind: 'accepted' }));
        const r = await armTx(true);
        expect(r.status).toBe('accepted');
        expect(ft8State.tx.armed).toBe(false); // no optimistic flip — the push decides
        frame(true);
        expect(ft8State.tx.armed).toBe(true);
    });

    it('a fired timeout reconciled by a matching ft8-tx frame inside the grace resolves observed', async () => {
        armSeam(timedOut);
        const p = armTx(true);
        frame(true);
        expect((await p).status).toBe('observed');
    });

    it('a timed-out ENABLE with no confirming frame resolves unknown with the enable wording', async () => {
        armSeam(timedOut);
        const p = armTx(true);
        await vi.advanceTimersByTimeAsync(2000);
        const r = await p;
        expect(r.status).toBe('unknown');
        if (r.status !== 'unknown') return;
        expect(r.message).toBe(ENABLE_UNKNOWN);
        expect(ft8State.tx.armed).toBe(false); // unknown never claims it armed
    });

    it('a timed-out DISABLE resolves unknown with the disable wording and never claims TX is down', async () => {
        frame(true); // the daemon reported armed
        armSeam(timedOut);
        const p = armTx(false);
        await vi.advanceTimersByTimeAsync(2000);
        const r = await p;
        expect(r.status).toBe('unknown');
        if (r.status !== 'unknown') return;
        expect(r.message).toBe(DISABLE_UNKNOWN);
        expect(ft8State.tx.armed).toBe(true); // still armed until the daemon says otherwise
    });

    it('a replayed frame carrying the PRE-request state does not satisfy the watch', async () => {
        armSeam(timedOut);
        const p = armTx(true); // watching for armed:true
        let settled = false;
        void p.then(() => (settled = true));
        frame(false); // a hub replay of the state before the request
        await vi.advanceTimersByTimeAsync(1999);
        expect(settled).toBe(false); // the stale value confirmed nothing
        await vi.advanceTimersByTimeAsync(1);
        expect((await p).status).toBe('unknown');
    });

    it('a daemon refusal is failed{refused} with its message; the control never shows armed', async () => {
        armSeam(() => Promise.resolve({ kind: 'refused', message: 'rig not ready' }));
        const r = await armTx(true);
        expect(r.status).toBe('failed');
        if (r.status !== 'failed') return;
        expect(r.kind).toBe('refused');
        expect(r.message).toBe('rig not ready');
        expect(ft8State.tx.armed).toBe(false);
    });

    it('a non-timeout transport failure is failed{transport}, distinct from a refusal', async () => {
        armSeam(() => Promise.resolve({ kind: 'transport', message: 'connection refused' }));
        const r = await armTx(true);
        expect(r.status).toBe('failed');
        if (r.status !== 'failed') return;
        expect(r.kind).toBe('transport');
    });

    it('an opposite request during the POST supersedes the older one, silently', async () => {
        armSeam(timedOut);
        const p1 = armTx(true);
        const p2 = armTx(false); // before #1's POST even resolved
        expect((await p1).status).toBe('superseded');
        frame(false);
        expect((await p2).status).toBe('observed');
    });

    it('an opposite request during the GRACE cancels the older wait at once — no clock, no late override', async () => {
        armSeam(timedOut);
        const p1 = armTx(true);
        await Promise.resolve();
        await Promise.resolve(); // #1's POST has timed out; it is now inside its grace
        const p2 = armTx(false);
        const r1 = await p1; // resolves WITHOUT advancing the clock: the grace wait was cancelled
        expect(r1.status).toBe('superseded');
        frame(true); // a late match for #1 — cannot revive it, cannot satisfy #2
        let settled = false;
        void p2.then(() => (settled = true));
        await Promise.resolve();
        expect(settled).toBe(false);
        frame(false);
        expect((await p2).status).toBe('observed');
    });

    it('a prompt 202 leaves no watch behind: the next timed-out request reconciles on its own frame', async () => {
        armSeam(() => Promise.resolve({ kind: 'accepted' }));
        expect((await armTx(true)).status).toBe('accepted');
        armSeam(timedOut);
        const p = armTx(true);
        frame(true);
        expect((await p).status).toBe('observed');
    });

    it('SEAM ISOLATION — arming issues only the arm intent and never a transmit-start action', async () => {
        const calls = armSeam(() => Promise.resolve({ kind: 'accepted' }));
        await armTx(true);
        await armTx(false);
        expect(calls).toEqual(['arm:true', 'arm:false']); // no callCq / answer / work / …
    });
});

describe('view-scoped lifecycle', () => {
    it('startFt8 opens via the injected transport once; stopFt8 closes + clears', () => {
        let opened = 0;
        let closed = 0;
        setFt8Transport((h) => {
            opened++;
            h.onOpen();
            return () => closed++;
        });

        void startFt8();
        void startFt8(); // idempotent — no second open
        expect(opened).toBe(1);
        expect(ft8State.connected).toBe(true);

        // Seed some volatile state, then leave the view.
        ft8Link.onDecode(decodeSlot('t1', [{ text: 'A', freq_hz: 1000, snr: -1 }]));
        stopFt8();
        expect(closed).toBe(1);
        expect(ft8State.connected).toBe(false);
        expect(ft8State.decodes).toEqual([]);
        expect(ft8State.slot).toBeNull();
    });

    it('startFt8 is a no-op with no transport injected', () => {
        ft8State.connected = false; // the shared setup models an open stream
        void startFt8();
        expect(ft8State.connected).toBe(false);
    });
});

describe('noteOperatingBand (band-change clear, dogfood 2026-07-19)', () => {
    function seedDecodes() {
        ft8Link.onDecode(
            decodeSlot('2026-07-19T05:00:00Z', [{ text: 'CQ K1ABC FN42', freq_hz: 1200, snr: -5 }])
        );
        expect(ft8State.decodes.length).toBe(1);
    }
    it('first sighting records the band', () => {
        ft8State.noteOperatingBand('20m');
        expect(ft8State.lastSeenBand).toBe('20m');
    });

    it('same band repeated leaves the feed alone (intra-band dial nudges)', () => {
        ft8State.noteOperatingBand('20m');
        seedDecodes();
        ft8State.noteOperatingBand('20m');
        expect(ft8State.decodes.length).toBe(1);
    });

    // The old third clause — "AND the pile-up queue" — retired with the SPA
    // stack (ADR 0067): the pick queue is daemon state, dropped daemon-side
    // when the dial guard ends the run.
    it('a band change clears the decode feed', () => {
        ft8State.noteOperatingBand('20m');
        seedDecodes();
        ft8State.noteOperatingBand('40m');
        expect(ft8State.decodes.length).toBe(0);
        expect(ft8State.lastSeenBand).toBe('40m');
    });

    it('an empty band (unknown dial) is ignored', () => {
        ft8State.noteOperatingBand('20m');
        seedDecodes();
        ft8State.noteOperatingBand('');
        expect(ft8State.decodes.length).toBe(1);
        expect(ft8State.lastSeenBand).toBe('20m');
    });
});

describe('session-ended notice (dogfood 2026-07-27, on air)', () => {
    // The daemon ends a session it cannot confirm the frequency of. That is a
    // deliberate safety stop, but it presented as the ladder simply vanishing —
    // indistinguishable from a hang. The first on-air read of a WORKING dial guard
    // was "moving the dial does not stop TX"; it took a log dive to see that it had.
    function activeSession() {
        ft8Link.onQso(
            {
                active: true,
                role: 'caller',
                their_call: 'K1ABC',
                their_period: 'even',
            },
            TEST_ARCHIVE
        );
    }

    it('announces the reason and who we were working when a session is cut short', () => {
        const seen: { reason: string; call: string }[] = [];
        setFt8SessionEndedSink((reason, call) => seen.push({ reason, call }));

        activeSession();
        // The terminal frame carries no callsign — the station has to come from the
        // state being replaced, which is why the notice fires before the overwrite.
        ft8Link.onQso({ active: false, end_reason: 'dial_moved' }, TEST_ARCHIVE);

        expect(seen).toEqual([{ reason: 'dial_moved', call: 'K1ABC' }]);
        expect(ft8State.qso.active).toBe(false);
    });

    it('stays silent for an ordinary end — an abandon or a completed contact', () => {
        const seen: string[] = [];
        setFt8SessionEndedSink((reason) => seen.push(reason));

        activeSession();
        ft8Link.onQso({ active: false }, TEST_ARCHIVE); // no reason: the operator caused this

        expect(seen).toEqual([]);
    });

    it('does not fire when no session was running', () => {
        const seen: string[] = [];
        setFt8SessionEndedSink((reason) => seen.push(reason));

        ft8Link.onQso({ active: false, end_reason: 'dial_unknown' }, TEST_ARCHIVE);

        expect(seen).toEqual([]);
    });
});

// W-0019 slice 4 (ADR 0080): the view claims its profile BEFORE the stream
// opens. A refusal never opens the stream and shows as ft8State.claimRefusal
// (the banner), re-claiming on the daemon's hint; a stop while a claim is in
// flight must not be followed by an open; the TX frame's mode drives the profile.
describe('profile claim before subscribe (ADR 0080)', () => {
    beforeEach(() => {
        vi.useFakeTimers();
    });
    afterEach(() => {
        vi.useRealTimers();
    });

    it('a granted claim opens the stream on the claimed profile', async () => {
        const opened: (string | undefined)[] = [];
        setFt8Transport((_h, mode) => {
            opened.push(mode);
            return () => undefined;
        });
        setFt8Claimer(() => Promise.resolve({ kind: 'ok', mode: 'FT4' }));

        await startFt8('ft4');
        expect(opened).toEqual(['ft4']);
        expect(ft8State.profile).toBe('FT4');
        expect(ft8State.claimRefusal).toBeNull();
    });

    it('a refusal shows the banner, opens nothing, and re-claims when the hint elapses', async () => {
        const opened: (string | undefined)[] = [];
        setFt8Transport((_h, mode) => {
            opened.push(mode);
            return () => undefined;
        });
        let claims = 0;
        setFt8Claimer(() => {
            claims++;
            return Promise.resolve(
                claims === 1
                    ? {
                          kind: 'refused',
                          code: 'ft8_session_active',
                          message: 'winding down',
                          retryAfterMs: 4000,
                      }
                    : { kind: 'ok', mode: 'FT4' }
            );
        });

        await startFt8('ft4');
        expect(opened).toEqual([]);
        expect(ft8State.claimRefusal).toMatchObject({
            code: 'ft8_session_active',
            message: 'winding down',
        });
        expect(ft8State.claimRefusal?.retryAt).toBeGreaterThan(Date.now());

        await vi.advanceTimersByTimeAsync(4000);
        expect(claims).toBe(2);
        expect(opened).toEqual(['ft4']);
        expect(ft8State.claimRefusal).toBeNull();
    });

    // Operator, 2026-11-24: "If the User is simply switching between FT4 and FT8 or visa
    // versa - then this warning should not be there", and "If time is needed, this time is
    // available while the slots are first decoded". On a switch the page closes its own
    // stream and claims the other mode; from the desktop app the daemon hears the claim
    // before the close and refuses it as busy, with no time to retry. That refusal is
    // claimed again quietly, and the banner is for a mode that STAYS busy or a reason the
    // operator has to act on.
    const BUSY: ClaimResult = {
        kind: 'refused',
        code: 'ft8_profile_busy',
        message: 'busy',
        retryAfterMs: 0,
    };
    function claimHarness(answers: ClaimResult[], rest: ClaimResult) {
        const opened: (string | undefined)[] = [];
        setFt8Transport((_h, mode) => {
            opened.push(mode);
            return () => undefined;
        });
        const claims: string[] = [];
        const banners: (string | null)[] = [];
        setFt8Claimer((mode) => {
            claims.push(mode);
            // What the page shows at the moment of each claim: a banner that flashed
            // between two claims would be recorded here.
            banners.push(ft8State.claimRefusal?.code ?? null);
            return Promise.resolve(answers[claims.length - 1] ?? rest);
        });
        return { opened, claims, banners };
    }

    it('a plain switch refused as busy is claimed again quietly: no banner, then the stream opens', async () => {
        const h = claimHarness([BUSY, BUSY], { kind: 'ok', mode: 'FT4' });
        await startFt8('ft4');
        expect(h.claims).toEqual(['ft4']);
        expect(h.opened).toEqual([]);
        expect(ft8State.claimRefusal).toBeNull();

        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS);
        expect(h.claims).toEqual(['ft4', 'ft4']);
        expect(ft8State.claimRefusal).toBeNull();

        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS);
        expect(h.claims).toEqual(['ft4', 'ft4', 'ft4']);
        expect(h.opened).toEqual(['ft4']);
        expect(ft8State.profile).toBe('FT4');
        expect(ft8State.claimRefusal).toBeNull();
        expect(h.banners).toEqual([null, null, null]);

        // Granted: nothing is claimed again.
        await vi.advanceTimersByTimeAsync(60_000);
        expect(h.claims.length).toBe(3);
    });

    it('a reason the operator must act on is shown at once when the quiet claim meets it', async () => {
        const h = claimHarness([BUSY], {
            kind: 'refused',
            code: 'ft8_tx_armed',
            message: 'armed',
            retryAfterMs: 0,
        });
        await startFt8('ft4');
        expect(ft8State.claimRefusal).toBeNull();
        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS);
        expect(ft8State.claimRefusal).toMatchObject({ code: 'ft8_tx_armed', retryAt: 0 });
        expect(h.opened).toEqual([]);
        // TX enabled is not waited out: the operator disables it or leaves.
        await vi.advanceTimersByTimeAsync(60_000);
        expect(h.claims.length).toBe(2);
    });

    it('a reason other than busy is never claimed again quietly', async () => {
        for (const code of ['ft8_tx_armed', 'ft8_session_active', 'ft8_tx_in_flight']) {
            stopFt8();
            const h = claimHarness([], { kind: 'refused', code, message: 'x', retryAfterMs: 0 });
            await startFt8('ft4');
            expect(ft8State.claimRefusal?.code).toBe(code);
            await vi.advanceTimersByTimeAsync(60_000);
            expect(h.claims.length).toBe(1);
        }
    });

    it('a mode that stays busy shows the banner after the quiet claims, and then the operator acts', async () => {
        const h = claimHarness([], BUSY);
        await startFt8('ft4');
        // One claim short of the limit: still quiet.
        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS * (QUIET_RECLAIMS - 1));
        expect(h.claims.length).toBe(QUIET_RECLAIMS);
        expect(ft8State.claimRefusal).toBeNull();

        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS);
        expect(h.claims.length).toBe(QUIET_RECLAIMS + 1);
        expect(ft8State.claimRefusal).toMatchObject({ code: 'ft8_profile_busy', retryAt: 0 });
        expect(h.opened).toEqual([]);

        // Nothing more is scheduled: Try again, or leaving the view.
        await vi.advanceTimersByTimeAsync(60_000);
        expect(h.claims.length).toBe(QUIET_RECLAIMS + 1);
    });

    it('Try again gives the mode the same quiet claims, the banner gone meanwhile', async () => {
        const h = claimHarness([], BUSY);
        await startFt8('ft4');
        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS * QUIET_RECLAIMS);
        expect(ft8State.claimRefusal?.code).toBe('ft8_profile_busy');
        const before = h.claims.length;

        await reclaimFt8('ft4');
        expect(ft8State.claimRefusal).toBeNull();
        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS * QUIET_RECLAIMS);
        expect(h.claims.length).toBe(before + QUIET_RECLAIMS + 1);
        expect(ft8State.claimRefusal?.code).toBe('ft8_profile_busy');
    });

    it('leaving the view ends the quiet claims: nothing is claimed or opened afterwards', async () => {
        const h = claimHarness([BUSY], { kind: 'ok', mode: 'FT4' });
        await startFt8('ft4');
        stopFt8();
        await vi.advanceTimersByTimeAsync(60_000);
        expect(h.claims).toEqual(['ft4']);
        expect(h.opened).toEqual([]);
        expect(ft8State.claimRefusal).toBeNull();
    });

    it('switching back during the quiet claims leaves only the mode now wanted', async () => {
        const opened: (string | undefined)[] = [];
        setFt8Transport((_h, mode) => {
            opened.push(mode);
            return () => undefined;
        });
        const claims: string[] = [];
        setFt8Claimer((mode) => {
            claims.push(mode);
            return Promise.resolve(mode === 'ft4' ? BUSY : { kind: 'ok', mode: 'FT8' });
        });
        await startFt8('ft4'); // refused as busy; a quiet claim is pending
        stopFt8();
        await startFt8('ft8'); // the operator went back
        expect(opened).toEqual(['ft8']);
        await vi.advanceTimersByTimeAsync(60_000);
        expect(claims).toEqual(['ft4', 'ft8']);
        expect(opened).toEqual(['ft8']);
    });

    // The clean-room review of 3c517e28: a banner for TX enabled, with a time to retry,
    // is showing; at that time the answer is busy with no time (another client has taken
    // the old mode). The old banner, with its Disable TX button and an expired countdown,
    // must not stay up over the quiet claims: its reason is no longer the daemon's.
    it('a banner already showing is taken down when a later claim turns quiet', async () => {
        const h = claimHarness(
            [{ kind: 'refused', code: 'ft8_tx_armed', message: 'armed', retryAfterMs: 4000 }],
            BUSY
        );
        await startFt8('ft4');
        expect(ft8State.claimRefusal?.code).toBe('ft8_tx_armed');

        await vi.advanceTimersByTimeAsync(4000);
        expect(h.claims.length).toBe(2);
        expect(ft8State.claimRefusal).toBeNull();

        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS * QUIET_RECLAIMS);
        expect(ft8State.claimRefusal).toMatchObject({ code: 'ft8_profile_busy', retryAt: 0 });
    });

    it('a busy refusal that names a time to retry keeps its banner and its countdown', async () => {
        const h = claimHarness([{ ...BUSY, retryAfterMs: 4000 }], { kind: 'ok', mode: 'FT4' });
        await startFt8('ft4');
        expect(ft8State.claimRefusal?.code).toBe('ft8_profile_busy');
        expect(ft8State.claimRefusal?.retryAt).toBeGreaterThan(Date.now());
        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS * QUIET_RECLAIMS);
        expect(h.claims.length).toBe(1); // the daemon's time, not the quiet step
        await vi.advanceTimersByTimeAsync(4000);
        expect(h.opened).toEqual(['ft4']);
    });

    it('a stop while the claim is in flight cancels the open', async () => {
        const opened: (string | undefined)[] = [];
        setFt8Transport((_h, mode) => {
            opened.push(mode);
            return () => undefined;
        });
        let resolve!: (r: { kind: 'ok'; mode: string }) => void;
        setFt8Claimer(() => new Promise((r) => (resolve = r)));

        const started = startFt8('ft4');
        stopFt8(); // the operator left before the daemon answered
        resolve({ kind: 'ok', mode: 'FT4' });
        await started;
        expect(opened).toEqual([]);
    });

    it('a stop cancels a pending re-claim and clears the banner', async () => {
        setFt8Transport(() => () => undefined);
        let claims = 0;
        setFt8Claimer(() => {
            claims++;
            return Promise.resolve({
                kind: 'refused',
                code: 'ft8_session_active',
                message: 'x',
                retryAfterMs: 1000,
            });
        });
        await startFt8('ft4');
        stopFt8();
        expect(ft8State.claimRefusal).toBeNull();
        await vi.advanceTimersByTimeAsync(5000);
        expect(claims).toBe(1);
    });

    it('the ft8-tx frame names the profile the slot clock follows', () => {
        ft8Link.onTx({ armed: false, transmitting: false, mode: 'FT4' });
        expect(ft8State.tx.mode).toBe('FT4');
        expect(ft8State.profile).toBe('FT4');
        ft8Link.onTx({ armed: false, transmitting: false, mode: 'FT8' });
        expect(ft8State.profile).toBe('FT8');
    });
});

// ADR 0080: every TX-STARTING intent waits for the profile claim; disarm never
// does; a transient SSE loss keeps an established claim; a 200 that names the
// other profile is a contradiction, not a grant.
describe('TX intents wait for the profile claim (ADR 0080)', () => {
    const wired = () => {
        const calls: string[] = [];
        setFt8TxActions({
            arm: (armed) => {
                calls.push(`arm:${armed}`);
                return Promise.resolve({ kind: 'accepted' });
            },
            callCq: () => {
                calls.push('callCq');
                return Promise.resolve({ ok: true, message: '' });
            },
            answerCq: () => {
                calls.push('answerCq');
                return Promise.resolve({ ok: true, message: '' });
            },
            workCaller: () => {
                calls.push('workCaller');
                return Promise.resolve({ ok: true, message: '' });
            },
            stopAutoWork: () => Promise.resolve({ ok: true, message: '' }),
            bagAnswerer: () => Promise.resolve({ ok: true, message: '' }),
            unbagAnswerer: () => Promise.resolve({ ok: true, message: '' }),
            resumeDrain: () => Promise.resolve({ ok: true, message: '' }),
            ignoreHold: () => Promise.resolve({ ok: false as const, stale: false, message: '' }),
            pickAnswerer: () => Promise.resolve({ ok: true, message: '' }),
            abandon: () => {
                calls.push('abandon');
                return Promise.resolve({ ok: true, message: '' });
            },
            skip: () => Promise.resolve({ ok: true, message: '' }),
            next: () => Promise.resolve({ ok: true, message: '' }),
        });
        return calls;
    };

    it('refuses arm, Call CQ, answer and work before the claim; disarm and abandon pass', async () => {
        const calls = wired();
        ft8State.claimed = false; // the view has not claimed yet
        expect(ft8State.claimed).toBe(false);
        expect((await armTx(true)).status).toBe('failed');
        expect((await callCq(1500, 14.08, 'next')).ok).toBe(false);
        expect(
            (
                await answerCq({
                    theirCall: 'K1ABC',
                    theirGrid: 'FN42',
                    slotUtc: 'x',
                    offsetHz: 1500,
                    opFreqMHz: 14.08,
                    fd: false,
                    theirSnr: -5,
                })
            ).ok
        ).toBe(false);
        expect(
            (
                await workCaller({
                    theirCall: 'K1ABC',
                    theirGrid: 'FN42',
                    theirSnr: -5,
                    slotUtc: 'x',
                    offsetHz: 1500,
                    opFreqMHz: 14.08,
                })
            ).ok
        ).toBe(false);
        expect(calls).toEqual([]);
        await armTx(false);
        await abandonQso();
        expect(calls).toEqual(['arm:false', 'abandon']);
    });

    it('passes them through once the claimed stream is open; a transient drop withholds TX starts, not disarm, and keeps the claim', async () => {
        const calls = wired();
        ft8State.claimed = false;
        ft8State.connected = false;
        setFt8Transport((h) => {
            h.onOpen();
            return () => undefined;
        });
        setFt8Claimer(() => Promise.resolve({ kind: 'ok', mode: 'FT4' }));
        await startFt8('ft4');
        expect(ft8State.claimed).toBe(true);
        await armTx(true);
        await callCq(1500, 14.08, 'next');
        expect(calls).toEqual(['arm:true', 'callCq']);

        // codex 67cc1b96 P1: while the stream is down the daemon may have moved
        // to the other profile (a restart puts it on FT8) — an arm now would arm
        // that one. The claim stands (no banner, disarm passes), TX starts wait.
        ft8Link.onError(false); // transient SSE loss: the browser retries
        expect(ft8State.claimed).toBe(true);
        expect(ft8State.claimRefusal).toBeNull();
        const arm = await armTx(true);
        expect(arm.status).toBe('failed');
        expect(arm.status === 'failed' && arm.message).toContain('reconnecting');
        expect((await callCq(1500, 14.08, 'next')).ok).toBe(false);
        await armTx(false);
        expect(calls).toEqual(['arm:true', 'callCq', 'arm:false']);

        ft8Link.onOpen(); // the browser's retry landed on our profile
        await armTx(true);
        expect(calls).toEqual(['arm:true', 'callCq', 'arm:false', 'arm:true']);
        stopFt8();
        expect(ft8State.claimed).toBe(false);
    });

    it('a 200 naming the other profile opens nothing and shows a malformed-claim refusal', async () => {
        ft8State.claimed = false;
        const opened: (string | undefined)[] = [];
        setFt8Transport((_h, mode) => {
            opened.push(mode);
            return () => undefined;
        });
        setFt8Claimer(() => Promise.resolve({ kind: 'ok', mode: 'FT8' }));
        await startFt8('ft4');
        expect(opened).toEqual([]);
        expect(ft8State.claimed).toBe(false);
        expect(ft8State.claimRefusal?.code).toBe('ft8_claim_malformed');
        expect(ft8State.claimRefusal?.retryAt).toBe(0);
    });
});

// ADR 0080: the claim stands only once the CURRENT stream has opened — between
// the subscription and its open event another claim can still win and the
// daemon refuses the stream; from the first open onward an error keeps it.
describe("the claim is established by the stream's first open", () => {
    it('is not claimed at construction, nor after an error before the open', async () => {
        let handlers: Ft8EventHandlers | null = null;
        setFt8Transport((h, _mode) => {
            handlers = h; // opens LATER, like a real EventSource
            return () => undefined;
        });
        setFt8Claimer(() => Promise.resolve({ kind: 'ok', mode: 'FT4' }));
        ft8State.claimed = false;

        await startFt8('ft4');
        expect(ft8State.claimed).toBe(false);
        handlers!.onError(false); // the daemon refused the subscription
        expect(ft8State.claimed).toBe(false);
        expect((await armTx(true)).status).toBe('failed');

        handlers!.onOpen();
        expect(ft8State.claimed).toBe(true);
        handlers!.onError(false); // a transient drop after the open keeps the claim
        expect(ft8State.claimed).toBe(true);
    });

    it('reclaimFt8 drops the refusal and claims again at once', async () => {
        const opened: (string | undefined)[] = [];
        setFt8Transport((h, mode) => {
            opened.push(mode);
            h.onOpen();
            return () => undefined;
        });
        let claims = 0;
        setFt8Claimer(() => {
            claims++;
            return Promise.resolve(
                claims === 1
                    ? { kind: 'refused', code: 'ft8_tx_armed', message: 'armed', retryAfterMs: 0 }
                    : { kind: 'ok', mode: 'FT4' }
            );
        });
        ft8State.claimed = false;
        await startFt8('ft4');
        expect(ft8State.claimRefusal?.code).toBe('ft8_tx_armed');
        await reclaimFt8('ft4');
        expect(claims).toBe(2);
        expect(opened).toEqual(['ft4']);
        expect(ft8State.claimRefusal).toBeNull();
        expect(ft8State.claimed).toBe(true);
    });
});

// codex 67cc1b96 P1: a stream the browser has given up on (a non-200 — the
// daemon refusing `?mode=` because it is on the other profile: a restart put it
// back on FT8, or another claim won while we were down) is not recovered by
// repeating its URL. The state module closes it, drops the claim and claims the
// profile again: a grant reopens the stream, a refusal shows the banner.
describe('a terminal stream error re-claims the profile', () => {
    function harness(grants: ClaimResult[]) {
        const opened: (string | undefined)[] = [];
        let closes = 0;
        let handlers: Ft8EventHandlers | null = null;
        setFt8Transport((h, mode) => {
            handlers = h;
            opened.push(mode);
            return () => {
                closes++;
            };
        });
        const claims: string[] = [];
        setFt8Claimer((mode) => {
            claims.push(mode);
            return Promise.resolve(
                grants[claims.length - 1] ?? { kind: 'ok', mode: mode.toUpperCase() }
            );
        });
        return { opened, claims, closes: () => closes, handlers: () => handlers! };
    }

    it('closes the stream, drops the claim, claims again and reopens on the grant', async () => {
        ft8State.claimed = false;
        ft8State.connected = false;
        const h = harness([]);
        await startFt8('ft4');
        h.handlers().onOpen();
        expect(ft8State.claimed).toBe(true);
        expect(h.opened).toEqual(['ft4']);

        h.handlers().onError(true); // CLOSED: the daemon refused ?mode=ft4
        expect(h.closes()).toBe(1);
        expect(ft8State.claimed).toBe(false);
        expect(ft8State.connected).toBe(false);
        expect((await armTx(true)).status).toBe('failed');

        await vi.waitFor(() => expect(h.opened).toEqual(['ft4', 'ft4']));
        expect(h.claims).toEqual(['ft4', 'ft4']);
        expect(ft8State.claimed).toBe(false); // until the NEW stream opens
        h.handlers().onOpen();
        expect(ft8State.claimed).toBe(true);
        expect(ft8State.connected).toBe(true);
        stopFt8();
        expect(h.closes()).toBe(2);
    });

    it('shows the refusal banner when the re-claim is refused, and opens nothing', async () => {
        ft8State.claimed = false;
        ft8State.connected = false;
        // A reason shown at once. A busy refusal is first claimed again quietly
        // (QUIET_RECLAIMS, proved in "profile claim before subscribe").
        const h = harness([
            { kind: 'ok', mode: 'FT4' },
            { kind: 'refused', code: 'ft8_tx_armed', message: 'armed', retryAfterMs: 0 },
        ]);
        await startFt8('ft4');
        h.handlers().onOpen();

        h.handlers().onError(true);
        await vi.waitFor(() => expect(h.claims).toEqual(['ft4', 'ft4']));
        expect(h.opened).toEqual(['ft4']);
        expect(ft8State.claimed).toBe(false);
        expect(ft8State.claimRefusal?.code).toBe('ft8_tx_armed');
        stopFt8();
    });

    it('a transient error re-claims nothing', async () => {
        ft8State.claimed = false;
        ft8State.connected = false;
        const h = harness([]);
        await startFt8('ft4');
        h.handlers().onOpen();
        h.handlers().onError(false);
        await Promise.resolve();
        expect(h.closes()).toBe(0);
        expect(h.claims).toEqual(['ft4']);
        expect(ft8State.claimed).toBe(true);
        stopFt8();
    });
});

// codex aa31b612 P2: a terminal error closes the reviving wrapper, so a re-claim
// that then cannot reach the daemon (or meets a 5xx — a proxy while it
// restarts) must keep a recovery trigger of its own, or the view is stuck until
// the operator leaves and re-enters. The claim is retried on the wrapper's two
// signals — the window coming back online, the tab becoming visible — and only
// while visible.
describe('a claim that could not reach the daemon is retried on the recovery signals', () => {
    let visibility = 'visible';
    beforeEach(() => {
        visibility = 'visible';
        Object.defineProperty(document, 'visibilityState', {
            configurable: true,
            get: () => visibility,
        });
    });
    afterEach(() => {
        Reflect.deleteProperty(document, 'visibilityState');
    });

    function harness(results: ClaimResult[]) {
        const opened: (string | undefined)[] = [];
        let handlers: Ft8EventHandlers | null = null;
        setFt8Transport((h, mode) => {
            handlers = h;
            opened.push(mode);
            return () => undefined;
        });
        const claims: string[] = [];
        setFt8Claimer((mode) => {
            claims.push(mode);
            return Promise.resolve(
                results[claims.length - 1] ?? { kind: 'ok', mode: mode.toUpperCase() }
            );
        });
        return { opened, claims, handlers: () => handlers! };
    }

    it("retries on 'online' while visible, opens on the grant, and is disarmed by a stop", async () => {
        ft8State.claimed = false;
        ft8State.connected = false;
        const h = harness([{ kind: 'network', message: 'unreachable' }]);
        await startFt8('ft4');
        expect(h.opened).toEqual([]);
        expect(ft8State.claimRefusal?.code).toBe('network');
        expect(ft8State.claimRefusal?.transport).toBe(true);
        expect(ft8State.claimRefusal?.retryAt).toBe(0);

        visibility = 'hidden';
        window.dispatchEvent(new Event('online')); // hidden: deliberately nothing
        await Promise.resolve();
        expect(h.claims).toEqual(['ft4']);

        visibility = 'visible';
        document.dispatchEvent(new Event('visibilitychange'));
        await vi.waitFor(() => expect(h.opened).toEqual(['ft4']));
        expect(h.claims).toEqual(['ft4', 'ft4']);
        expect(ft8State.claimRefusal).toBeNull();

        stopFt8();
        window.dispatchEvent(new Event('online'));
        document.dispatchEvent(new Event('visibilitychange'));
        await Promise.resolve();
        expect(h.claims).toEqual(['ft4', 'ft4']); // a stopped view claims nothing
    });

    it('a 5xx on the claim (a proxy while the daemon restarts) is a transport failure too', async () => {
        ft8State.claimed = false;
        ft8State.connected = false;
        const h = harness([{ kind: 'server', code: 'http_502', message: 'bad gateway' }]);
        await startFt8('ft4');
        expect(ft8State.claimRefusal?.transport).toBe(true);
        window.dispatchEvent(new Event('online'));
        await vi.waitFor(() => expect(h.opened).toEqual(['ft4']));
        stopFt8();
    });

    it('a daemon refusal is not retried on those signals — the hint or the operator decides', async () => {
        ft8State.claimed = false;
        ft8State.connected = false;
        // Not busy: that one refusal is claimed again on a timer (QUIET_RECLAIMS),
        // which is not these signals either.
        const h = harness([
            { kind: 'refused', code: 'ft8_tx_armed', message: 'armed', retryAfterMs: 0 },
        ]);
        await startFt8('ft4');
        expect(ft8State.claimRefusal?.transport).toBe(false);
        window.dispatchEvent(new Event('online'));
        document.dispatchEvent(new Event('visibilitychange'));
        await Promise.resolve();
        expect(h.claims).toEqual(['ft4']);
        stopFt8();
    });

    it('the full chain: terminal error → re-claim fails on the network → online → claimed and open again', async () => {
        ft8State.claimed = false;
        ft8State.connected = false;
        const h = harness([
            { kind: 'ok', mode: 'FT4' },
            { kind: 'network', message: 'unreachable' },
        ]);
        await startFt8('ft4');
        h.handlers().onOpen();
        expect(ft8State.claimed).toBe(true);

        h.handlers().onError(true); // the wrapper is closed with the stream
        await vi.waitFor(() => expect(h.claims).toEqual(['ft4', 'ft4']));
        expect(h.opened).toEqual(['ft4']);
        expect(ft8State.claimRefusal?.transport).toBe(true);

        window.dispatchEvent(new Event('online'));
        await vi.waitFor(() => expect(h.opened).toEqual(['ft4', 'ft4']));
        expect(h.claims).toEqual(['ft4', 'ft4', 'ft4']);
        h.handlers().onOpen();
        expect(ft8State.claimed).toBe(true);
        stopFt8();
    });
});

// Repeat hold (operator ruling 2026-09-13, W-0019): the ft8-qso frame's `held`
// names a station the run is holding instead of answering; absent = no hold.
describe('ft8-qso held (same-band/profile repeat hold)', () => {
    it('maps held onto the store, with the hold and the run an Ignore names, and clears it when the frame drops it', () => {
        ft8Link.onQso(
            {
                active: false,
                auto_work_armed: true,
                run_id: 'run-1',
                held: {
                    call: 'ZS6BOS',
                    grid: 'KG33',
                    snr: -6,
                    band: '20m',
                    mode: 'MFSK',
                    submode: 'FT4',
                    reason: 'worked_before',
                    hold_id: 7,
                },
            },
            TEST_ARCHIVE
        );
        expect(ft8State.qso.held).toEqual({
            call: 'ZS6BOS',
            grid: 'KG33',
            snr: -6,
            band: '20m',
            mode: 'MFSK',
            submode: 'FT4',
            reason: 'worked_before',
            holdId: 7,
            runId: 'run-1',
        });

        ft8Link.onQso({ active: false, auto_work_armed: true }, TEST_ARCHIVE);
        expect(ft8State.qso.held).toBeNull();
    });
});

// The archive-switch gate (ADR 0071, fail closed): every TX-starting intent is
// refused with the gate's message before the seam is reached; disarm passes.
describe('archive-switch admission gate', () => {
    afterEach(() => setFt8AdmissionGate(null));
    it('refuses arm and every session start while gated; disarm still reaches the seam', async () => {
        const calls: string[] = [];
        const ok = Promise.resolve({ ok: true, message: '' });
        setFt8TxActions({
            arm: (a) => (calls.push(`arm:${a}`), Promise.resolve({ kind: 'accepted' as const })),
            callCq: () => (calls.push('cq'), ok),
            answerCq: () => (calls.push('answer'), ok),
            workCaller: () => (calls.push('work'), ok),
            abandon: () => ok,
            next: () => ok,
            stopAutoWork: () => ok,
            pickAnswerer: () => ok,
            bagAnswerer: () => ok,
            unbagAnswerer: () => ok,
            resumeDrain: () => ok,
            ignoreHold: () => Promise.resolve({ ok: false as const, stale: false, message: '' }),
            skip: () => ok,
        });
        ft8State.claimed = true;
        ft8State.connected = true;
        setFt8AdmissionGate(
            () =>
                'An archive switch is unresolved — reload the page before logging or transmitting.'
        );
        const arm = await armTx(true);
        expect(arm.status).toBe('failed');
        if (arm.status === 'failed') expect(arm.message).toContain('archive switch');
        const cq = await callCq(1500, 14.074, 'odd');
        expect(cq.ok).toBe(false);
        expect(cq.message).toContain('archive switch');
        const args = {
            theirCall: 'W1ABC',
            theirGrid: 'FN42',
            slotUtc: 't',
            offsetHz: 1500,
            opFreqMHz: 14.074,
            fd: false,
            theirSnr: -12,
        };
        expect((await answerCq(args)).ok).toBe(false);
        const { fd: _fd, ...work } = args;
        expect((await workCaller(work)).ok).toBe(false);
        expect(calls).toEqual([]);
        await armTx(false);
        expect(calls).toEqual(['arm:false']);
    });
});
