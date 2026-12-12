// ADR 0080 (W-0019 slice 4): a refused profile claim keeps the STOP paths
// reachable. stopFt8 cleared the old tx/qso frames, so the Operate anchor's own
// Disable/Abandon controls cannot act — the banner offers Disable TX for an
// armed or in-flight refusal, and Abandon (which disarms too) for an active
// session; each acts on the daemon and the view re-claims at once.
//
// The fake daemon below has the claim's REAL precedence and the real stop
// semantics (internal/ft8 ClaimProfile, AbandonQso, disarmTx): busy → in flight
// → session active → armed; an abandon ends the session but leaves TX ARMED and
// the cancelled rung still returning; a disarm cancels, waits for the rung,
// ends the session and closes the device. A fixture that granted the second
// claim unconditionally would hide that an abandon alone can never open the
// stream (operator review, 2026-09-11).
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, fireEvent, within, cleanup } from '@testing-library/svelte';
import Ft8View from './Ft8View.svelte';
import type { Ft8EventHandlers } from '../api/ft8-sse';
import { router, setMode } from '../router.svelte';
import { rig, catLink, resetCatLink, setModeMappings } from './rig.svelte';
import {
    ft8State,
    resetFt8ForTests,
    setFt8Transport,
    setFt8Claimer,
    setFt8TxActions,
    QUIET_RECLAIMS,
    QUIET_RECLAIM_STEP_MS,
    type ClaimResult,
} from './ft8.svelte';

const ABANDON_LABEL = 'Abandon session and disable TX';

type Daemon = { busy: boolean; inFlight: boolean; session: boolean; armed: boolean };

// What the banner says for each refusal: the page's own words (claimRefusal.ts), for a claim
// of FT4 while FT8 is the profile in the way. The daemon's wording is below, in MESSAGES, and
// is what the banner must NOT show.
const SHOWN: Record<string, string> = {
    ft8_profile_busy: 'FT8 is still open, and only one of FT8 and FT4 can be open at a time.',
    ft8_tx_in_flight: 'FT8 is still busy with a transmission. Disable TX to change to FT4.',
    ft8_session_active: 'A contact or run is in progress on FT8. End it to change to FT4.',
    ft8_tx_armed: 'Transmit is enabled on FT8. Disable TX to change to FT4.',
};

const MESSAGES: Record<string, string> = {
    ft8_profile_busy: 'another subscriber holds a capture on the other profile',
    ft8_tx_in_flight: 'a transmission is in flight; the profile changes only between sessions',
    ft8_session_active: 'a sequenced session is active; the profile changes only between sessions',
    ft8_tx_armed: 'FT8 transmit is armed; disarm before changing profile',
};

/** Wire the fake daemon: TX actions mutate it the way the real ones do, and the
 *  claimer refuses in the real precedence. `log` records every call in order;
 *  `afterDisarm` lets a case change the daemon between the disarm and the
 *  re-claim (another subscriber arriving, say). */
function wireDaemon(d: Daemon, log: string[], afterDisarm?: (d: Daemon) => void): void {
    const ok = () => Promise.resolve({ ok: true, message: '' });
    setFt8TxActions({
        arm: (armed) => {
            log.push(`arm:${armed}`);
            if (armed) {
                d.armed = true;
            } else {
                // disarmTx: cancel the rung, WAIT for it, abandon, close the device —
                // all before the 202.
                d.inFlight = false;
                d.session = false;
                d.armed = false;
                afterDisarm?.(d);
            }
            return Promise.resolve({ kind: 'accepted' });
        },
        callCq: ok,
        answerCq: ok,
        workCaller: ok,
        stopAutoWork: ok,
        bagAnswerer: ok,
        unbagAnswerer: ok,
        resumeDrain: ok,
        ignoreHold: () => Promise.resolve({ ok: false as const, stale: false, message: '' }),
        pickAnswerer: ok,
        abandon: () => {
            log.push('abandon');
            // AbandonQso: the session ends and the rung on the air is cancelled,
            // but TX stays ARMED, and the cancelled goroutine clears in-flight on
            // its own time — a rung that started after the refusal is still
            // returning here (the daemon answers the abandon before it does).
            d.session = false;
            d.inFlight = d.armed;
            return ok();
        },
        skip: ok,
        next: ok,
    });
    setFt8Claimer((mode): Promise<ClaimResult> => {
        log.push(`claim:${mode}`);
        const code = d.busy
            ? 'ft8_profile_busy'
            : d.inFlight
              ? 'ft8_tx_in_flight'
              : d.session
                ? 'ft8_session_active'
                : d.armed
                  ? 'ft8_tx_armed'
                  : '';
        return Promise.resolve(
            code === ''
                ? { kind: 'ok', mode: mode.toUpperCase() }
                : { kind: 'refused', code, message: MESSAGES[code], retryAfterMs: 0 }
        );
    });
}

describe('Ft8View — stop paths through a refused claim', () => {
    let log: string[] = [];
    let opened: (string | undefined)[] = [];

    beforeEach(() => {
        resetFt8ForTests();
        log = [];
        opened = [];
        setFt8Transport((h, mode) => {
            opened.push(mode);
            h.onOpen();
            return () => undefined;
        });
        rig.cat = 'connected';
        router.view = 'operate';
        setMode('ft4');
    });

    afterEach(() => {
        cleanup();
        setMode('phone');
        vi.useRealTimers();
    });

    // A busy refusal with no time to retry is claimed again quietly before its banner
    // shows (ft8.svelte.ts QUIET_RECLAIMS). A test that wants that banner runs the clock
    // past those claims; shouldAdvanceTime keeps findBy and waitFor working meanwhile.
    function fakeClock(): void {
        vi.useFakeTimers({ shouldAdvanceTime: true });
    }
    async function pastTheQuietClaims(): Promise<void> {
        await vi.advanceTimersByTimeAsync(QUIET_RECLAIM_STEP_MS * QUIET_RECLAIMS);
    }
    const claimsOf = (entries: string[], mode: string): number =>
        entries.filter((e) => e === `claim:${mode}`).length;

    it('ft8_tx_armed: Disable TX disarms the daemon and re-claims', async () => {
        wireDaemon({ busy: false, inFlight: false, session: false, armed: true }, log);
        render(Ft8View);

        const banner = await screen.findByTestId('ft8-claim-banner');
        expect(within(banner).getByText(SHOWN.ft8_tx_armed)).toBeTruthy();
        expect(within(banner).queryByText(MESSAGES.ft8_tx_armed)).toBeNull();
        expect(within(banner).queryByRole('button', { name: ABANDON_LABEL })).toBeNull();
        await fireEvent.click(within(banner).getByRole('button', { name: 'Disable TX' }));

        await vi.waitFor(() => expect(opened).toEqual(['ft4']));
        expect(log).toEqual(['claim:ft4', 'arm:false', 'claim:ft4']);
        expect(ft8State.claimRefusal).toBeNull();
        expect(ft8State.claimed).toBe(true);
    });

    it('ft8_tx_in_flight: Disable TX cancels the rung, waits for it and re-claims', async () => {
        wireDaemon({ busy: false, inFlight: true, session: false, armed: true }, log);
        render(Ft8View);

        const banner = await screen.findByTestId('ft8-claim-banner');
        expect(within(banner).getByText(SHOWN.ft8_tx_in_flight)).toBeTruthy();
        expect(within(banner).queryByRole('button', { name: ABANDON_LABEL })).toBeNull();
        await fireEvent.click(within(banner).getByRole('button', { name: 'Disable TX' }));

        await vi.waitFor(() => expect(opened).toEqual(['ft4']));
        expect(log).toEqual(['claim:ft4', 'arm:false', 'claim:ft4']);
        expect(ft8State.claimed).toBe(true);
    });

    it('ft8_session_active: Abandon drops the contact, then disarms, then re-claims', async () => {
        // The daemon leaves TX armed after an abandon, and the rung it cancelled
        // is still returning, so an abandon alone would be refused again
        // (ft8_tx_in_flight, then ft8_tx_armed) — the action disarms before the
        // re-claim, in that order.
        const d: Daemon = { busy: false, inFlight: false, session: true, armed: true };
        wireDaemon(d, log);
        render(Ft8View);

        const banner = await screen.findByTestId('ft8-claim-banner');
        expect(within(banner).getByText(SHOWN.ft8_session_active)).toBeTruthy();
        expect(within(banner).getByRole('button', { name: 'Disable TX' })).toBeEnabled();
        await fireEvent.click(within(banner).getByRole('button', { name: ABANDON_LABEL }));

        await vi.waitFor(() => expect(opened).toEqual(['ft4']));
        expect(log).toEqual(['claim:ft4', 'abandon', 'arm:false', 'claim:ft4']);
        expect(d).toEqual({ busy: false, inFlight: false, session: false, armed: false });
        expect(ft8State.claimRefusal).toBeNull();
        expect(ft8State.claimed).toBe(true);
    });

    it('ft8_session_active: Disable TX alone ends the session too (the daemon disarm abandons)', async () => {
        wireDaemon({ busy: false, inFlight: false, session: true, armed: true }, log);
        render(Ft8View);

        const banner = await screen.findByTestId('ft8-claim-banner');
        await fireEvent.click(within(banner).getByRole('button', { name: 'Disable TX' }));

        await vi.waitFor(() => expect(opened).toEqual(['ft4']));
        expect(log).toEqual(['claim:ft4', 'arm:false', 'claim:ft4']);
    });

    it('a re-claim refused after the stop action shows the new reason, and opens nothing', async () => {
        // The stop cleared TX, but another subscriber took a capture meanwhile:
        // the banner tells the truth about the second refusal instead of opening.
        fakeClock();
        const d: Daemon = { busy: false, inFlight: false, session: false, armed: true };
        wireDaemon(d, log, (daemon) => (daemon.busy = true));
        render(Ft8View);

        const banner = await screen.findByTestId('ft8-claim-banner');
        await fireEvent.click(within(banner).getByRole('button', { name: 'Disable TX' }));

        await vi.waitFor(() =>
            expect(log.slice(0, 3)).toEqual(['claim:ft4', 'arm:false', 'claim:ft4'])
        );
        // Busy is first claimed again quietly: no banner while that lasts.
        await vi.waitFor(() => expect(screen.queryByTestId('ft8-claim-banner')).toBeNull());
        await pastTheQuietClaims();
        expect(claimsOf(log, 'ft4')).toBe(2 + QUIET_RECLAIMS);
        const again = await screen.findByTestId('ft8-claim-banner');
        await vi.waitFor(() =>
            expect(
                within(again).getByText(
                    `${SHOWN.ft8_profile_busy} If you have just switched, try again in a few seconds.`
                )
            ).toBeTruthy()
        );
        expect(within(again).queryByRole('button', { name: 'Disable TX' })).toBeNull();
        expect(within(again).queryByRole('button', { name: ABANDON_LABEL })).toBeNull();
        expect(opened).toEqual([]);
        expect(ft8State.claimed).toBe(false);
    });

    it('a stop action resolving after the view is gone re-claims nothing (codex 67cc1b96 P2)', async () => {
        const d: Daemon = { busy: false, inFlight: false, session: false, armed: true };
        wireDaemon(d, log);
        let release: (() => void) | null = null;
        setFt8TxActions({
            arm: (armed) => {
                log.push(`arm:${armed}`);
                return new Promise((resolve) => {
                    release = () => {
                        d.armed = armed;
                        resolve({ kind: 'accepted' });
                    };
                });
            },
            callCq: () => Promise.resolve({ ok: true, message: '' }),
            answerCq: () => Promise.resolve({ ok: true, message: '' }),
            workCaller: () => Promise.resolve({ ok: true, message: '' }),
            stopAutoWork: () => Promise.resolve({ ok: true, message: '' }),
            bagAnswerer: () => Promise.resolve({ ok: true, message: '' }),
            unbagAnswerer: () => Promise.resolve({ ok: true, message: '' }),
            resumeDrain: () => Promise.resolve({ ok: true, message: '' }),
            ignoreHold: () => Promise.resolve({ ok: false as const, stale: false, message: '' }),
            pickAnswerer: () => Promise.resolve({ ok: true, message: '' }),
            abandon: () => Promise.resolve({ ok: true, message: '' }),
            skip: () => Promise.resolve({ ok: true, message: '' }),
            next: () => Promise.resolve({ ok: true, message: '' }),
        });
        const view = render(Ft8View);

        const banner = await screen.findByTestId('ft8-claim-banner');
        await fireEvent.click(within(banner).getByRole('button', { name: 'Disable TX' }));
        await vi.waitFor(() => expect(release).not.toBeNull());

        view.unmount(); // the operator left for Phone/CW while the daemon was disarming
        release!();
        await Promise.resolve();
        await Promise.resolve();
        await new Promise((r) => setTimeout(r, 0));
        expect(log).toEqual(['claim:ft4', 'arm:false']);
        expect(opened).toEqual([]);
        expect(ft8State.claimed).toBe(false);
    });

    // Operator ruling 2026-09-11: the rig chip names the data literal by the
    // LAST PROFILE WHOSE STREAM OPENED — kept across a trip to the Logbook
    // (the view unmounts, the daemon's claim lingers out; the rig is still in
    // DATA-U), cleared by a refused claim, replaced when the other profile's
    // stream opens.
    it('keeps FT4 across a Logbook round trip, drops it on a refused FT8 claim, and takes FT8 once FT8 opens', async () => {
        resetCatLink();
        setModeMappings({ 'DATA-U': { mode: 'FT8', submode: '' } });
        rig.cat = 'connected';
        catLink.onRigState({ vfoA: 14_080_000, mode: 'DATA-U' });
        expect(rig.mode).toBe('FT8');

        wireDaemon({ busy: false, inFlight: false, session: false, armed: false }, log);
        let view = render(Ft8View);
        await vi.waitFor(() => expect(opened).toEqual(['ft4']));
        await vi.waitFor(() => expect(rig.mode).toBe('FT4'));
        expect(screen.getByRole('heading', { name: 'Operate · FT4' })).toBeTruthy();

        view.unmount(); // Logbook
        expect(rig.mode).toBe('FT4'); // the rig is still in its data mode, last opened as FT4
        cleanup();
        view = render(Ft8View); // back to Operate → FT4
        await vi.waitFor(() => expect(opened).toEqual(['ft4', 'ft4']));
        expect(rig.mode).toBe('FT4');
        view.unmount();
        cleanup();

        // Enter FT8 and have its claim REFUSED: what the daemon runs is unknown.
        fakeClock();
        setMode('ft8');
        wireDaemon({ busy: true, inFlight: false, session: false, armed: false }, log);
        view = render(Ft8View);
        await vi.waitFor(() => expect(claimsOf(log, 'ft8')).toBe(1));
        await pastTheQuietClaims();
        await screen.findByTestId('ft8-claim-banner');
        expect(ft8State.profile).toBe('FT4'); // the remembered grant …
        expect(rig.mode).toBe('FT8'); // … is not the label any more
        expect(screen.getByRole('heading', { name: 'Operate · FT8' })).toBeTruthy();
        view.unmount();
        cleanup();

        // FT4 opens again, then FT8's stream opens: replaced, not cleared.
        setMode('ft4');
        wireDaemon({ busy: false, inFlight: false, session: false, armed: false }, log);
        view = render(Ft8View);
        await vi.waitFor(() => expect(rig.mode).toBe('FT4'));
        view.unmount();
        cleanup();
        setMode('ft8');
        wireDaemon({ busy: false, inFlight: false, session: false, armed: false }, log);
        render(Ft8View);
        await vi.waitFor(() => expect(opened.at(-1)).toBe('ft8'));
        await vi.waitFor(() => expect(rig.mode).toBe('FT8'));
        expect(ft8State.claimed).toBe(true);
    });

    it('a granted claim whose stream has not opened yet leaves the label as it was', async () => {
        resetCatLink();
        setModeMappings({ 'DATA-U': { mode: 'FT8', submode: '' } });
        rig.cat = 'connected';
        catLink.onRigState({ vfoA: 14_080_000, mode: 'DATA-U' });

        // FT4 opened earlier; the operator now enters FT8.
        wireDaemon({ busy: false, inFlight: false, session: false, armed: false }, log);
        const earlier = render(Ft8View);
        await vi.waitFor(() => expect(rig.mode).toBe('FT4'));
        earlier.unmount();
        cleanup();

        setMode('ft8');
        let handlers: Ft8EventHandlers | null = null;
        setFt8Transport((h, mode) => {
            handlers = h; // opens LATER, like a real EventSource
            opened.push(mode);
            return () => undefined;
        });
        render(Ft8View);
        await vi.waitFor(() => expect(opened.at(-1)).toBe('ft8'));
        expect(ft8State.profile).toBe('FT8'); // granted …
        expect(rig.mode).toBe('FT4'); // … but not open: the last OPENED profile stands
        handlers!.onOpen();
        await vi.waitFor(() => expect(rig.mode).toBe('FT8'));
    });

    it('ft8_profile_busy with a time to retry: the page counts down, and does not tell the operator to try again', async () => {
        // The daemon's linger gives the page a time to retry, so there is no button, and
        // an instruction with nothing to press would be an instruction nobody can follow.
        setFt8Claimer((mode): Promise<ClaimResult> => {
            log.push(`claim:${mode}`);
            return Promise.resolve({
                kind: 'refused',
                code: 'ft8_profile_busy',
                message: MESSAGES.ft8_profile_busy,
                retryAfterMs: 60_000,
            });
        });
        render(Ft8View);

        const banner = await screen.findByTestId('ft8-claim-banner');
        expect(within(banner).getByText(SHOWN.ft8_profile_busy)).toBeTruthy();
        expect(within(banner).getByText(/^Retrying in \d+s\.$/)).toBeTruthy();
        expect(banner.textContent).not.toMatch(/try again/i);
        expect(within(banner).queryByRole('button', { name: 'Try again' })).toBeNull();
        expect(banner.textContent).not.toContain('subscriber');
    });

    it('ft8_profile_busy: no stop path — another subscriber holds the capture; Try again re-claims', async () => {
        fakeClock();
        const d: Daemon = { busy: true, inFlight: false, session: false, armed: false };
        wireDaemon(d, log);
        render(Ft8View);

        // Quietly at first: no banner until the mode has stayed busy through every claim.
        await vi.waitFor(() => expect(claimsOf(log, 'ft4')).toBe(1));
        expect(screen.queryByTestId('ft8-claim-banner')).toBeNull();
        await pastTheQuietClaims();
        const banner = await screen.findByTestId('ft8-claim-banner');
        // In the operator's words, and with "try again" said only because the button is there.
        expect(
            within(banner).getByText(
                `${SHOWN.ft8_profile_busy} If you have just switched, try again in a few seconds.`
            )
        ).toBeTruthy();
        expect(banner.textContent).not.toContain('subscriber');
        expect(within(banner).queryByRole('button', { name: 'Disable TX' })).toBeNull();
        expect(within(banner).queryByRole('button', { name: ABANDON_LABEL })).toBeNull();
        expect(opened).toEqual([]);
        expect(claimsOf(log, 'ft4')).toBe(1 + QUIET_RECLAIMS);
        expect(log.every((e) => e === 'claim:ft4')).toBe(true);

        // The other subscriber left; the operator asks again rather than leaving
        // and re-entering the view (codex aa31b612 P2).
        d.busy = false;
        await fireEvent.click(within(banner).getByRole('button', { name: 'Try again' }));
        await vi.waitFor(() => expect(opened).toEqual(['ft4']));
        expect(claimsOf(log, 'ft4')).toBe(2 + QUIET_RECLAIMS);
        expect(ft8State.claimRefusal).toBeNull();
    });
});
