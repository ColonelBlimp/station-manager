import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import { flushSync } from 'svelte';

vi.mock('../api/qso-archives', () => ({
    fetchQsoArchives: vi.fn(),
    createQsoArchive: vi.fn(),
    activateQsoArchive: vi.fn(),
    fetchDaemonIdentity: vi.fn(),
}));
vi.mock('../api/restart', () => ({
    fetchDaemonInstance: vi.fn(),
    waitForDaemonBack: vi.fn(),
}));

import ArchiveSwitchGate from './ArchiveSwitchGate.svelte';
import { ft8State, setFt8TxActions, resetFt8ForTests } from '../operate/ft8.svelte';
import { rig, setTuneSender } from '../operate/rig.svelte';
import {
    archivesState,
    _resetArchivesForTests,
    _setReloadForTests,
} from '../config/archives.svelte';
import { navigate } from '../router.svelte';

// The unresolved-switch gate covers every view and offers exactly one way out.
beforeEach(() => _resetArchivesForTests());
afterEach(() => {
    vi.restoreAllMocks();
    resetFt8ForTests();
    rig.tuneActive = false;
});

describe('ArchiveSwitchGate', () => {
    it('is absent while no switch is unresolved', () => {
        render(ArchiveSwitchGate);
        expect(screen.queryByRole('alertdialog')).toBeNull();
    });

    it('blocks with the detail and reloads on its one control', async () => {
        let reloads = 0;
        _setReloadForTests(() => reloads++);
        archivesState.switchUnresolved = true;
        archivesState.switchDetail = 'The daemon did not answer as a new instance within the wait.';
        render(ArchiveSwitchGate);
        flushSync();
        const dialog = screen.getByRole('alertdialog');
        expect(dialog).toHaveTextContent('Archive binding unproven');
        expect(dialog).toHaveTextContent('did not answer as a new instance');
        await fireEvent.click(screen.getByRole('button', { name: 'Reload now' }));
        expect(reloads).toBe(1);
    });
});

// The stop paths stay reachable through the gate (review P1): each is offered
// only while it can be acted on, and reaches its seam although the rest of the
// app is inert.
describe('ArchiveSwitchGate stop controls', () => {
    it('offers no stop control while nothing is keyed', () => {
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        expect(screen.queryByRole('button', { name: 'Disable FT8 TX' })).toBeNull();
        expect(screen.queryByRole('button', { name: 'Stop tune' })).toBeNull();
    });

    it('Disable FT8 TX reaches the disarm seam while FT8 is armed', async () => {
        const armed: boolean[] = [];
        const ok = Promise.resolve({ ok: true, message: '' });
        setFt8TxActions({
            arm: (a) => (armed.push(a), Promise.resolve({ kind: 'accepted' as const })),
            callCq: () => ok,
            answerCq: () => ok,
            workCaller: () => ok,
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
        ft8State.tx.armed = true;
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Disable FT8 TX' }));
        await new Promise((r) => setTimeout(r, 0));
        expect(armed).toEqual([false]);
    });

    it('Stop tune reaches the tune seam while the carrier is keyed', async () => {
        const sent: boolean[] = [];
        setTuneSender((active) => {
            sent.push(active);
            return Promise.resolve({ kind: 'accepted' });
        });
        rig.tuneActive = true;
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Stop tune' }));
        await new Promise((r) => setTimeout(r, 0));
        expect(sent).toEqual([false]);
    });
});

// W-0029 part 7, D2 (codex-302): each window checks the archive for itself, and
// the Map is a window into the session that offers no control. In the Map the
// gate shows its words and "Reload now", and never a stop: by the window's
// role, not because its flags happen to be false (a Map page opens neither the
// rig stream nor FT8's). So the flags are set here, and still no stop appears.
describe('ArchiveSwitchGate in the Map window', () => {
    afterEach(() => navigate('operate'));

    it('offers "Reload now" and no stop, even with FT8 armed and a tune keyed', async () => {
        let reloads = 0;
        _setReloadForTests(() => reloads++);
        navigate('map');
        ft8State.tx.armed = true;
        rig.tuneActive = true;
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        expect(screen.getByRole('alertdialog')).toHaveTextContent('Archive binding unproven');
        expect(screen.getAllByRole('button').map((b) => b.textContent.trim())).toEqual([
            'Reload now',
        ]);
        await fireEvent.click(screen.getByRole('button', { name: 'Reload now' }));
        expect(reloads).toBe(1);
    });

    // codex-303: only this window failed its check, and the main window may be
    // logging and transmitting as it should. The Map says what it knows.
    it('says what this Map knows, and not that logging and transmitting are paused', () => {
        navigate('map');
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        const gate = screen.getByRole('alertdialog');
        expect(gate).toHaveTextContent('Reload this Map to confirm which archive it shows.');
        expect(gate).not.toHaveTextContent(/paused|transmitting|Logging/);
    });
});

// An unconfirmed stop (timed out, no confirming push within the grace) is said
// on the gate surface: the transmission may still be up (review P2).
describe('ArchiveSwitchGate unconfirmed stops', () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it('an unconfirmed FT8 disable is reported on the gate and the control stays usable', async () => {
        const ok = Promise.resolve({ ok: true, message: '' });
        setFt8TxActions({
            arm: () => Promise.resolve({ kind: 'timedOut' as const, message: 'request timed out' }),
            callCq: () => ok,
            answerCq: () => ok,
            workCaller: () => ok,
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
        ft8State.tx.armed = true;
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Disable FT8 TX' }));
        await vi.advanceTimersByTimeAsync(2000); // the confirm grace, no matching push
        flushSync();
        expect(screen.getByTestId('stop-note')).toHaveTextContent(/confirm|unknown|still/i);
        expect(screen.getByRole('button', { name: 'Disable FT8 TX' })).toBeEnabled();
    });

    it('an unconfirmed tune stop is reported on the gate', async () => {
        setTuneSender(() => Promise.resolve({ kind: 'timedOut', message: 'request timed out' }));
        rig.tuneActive = true;
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Stop tune' }));
        await vi.advanceTimersByTimeAsync(2000);
        flushSync();
        expect(screen.getByTestId('stop-note').textContent).not.toBe('');
    });
});

// A FAILED stop is said on the gate too (codex 55178b58 P2): a window with no
// toast renderer (the full-window Map) would otherwise show nothing, and the
// gate is the one place the operator can act. Rendered without <Toasts />.
describe('ArchiveSwitchGate failed stops', () => {
    it('a refused tune stop shows its error on the gate, with no toast renderer', async () => {
        setTuneSender(() =>
            Promise.resolve({ kind: 'refused', message: 'bridge refused the tune stop (HTTP 503)' })
        );
        rig.tuneActive = true;
        archivesState.switchUnresolved = true;
        render(ArchiveSwitchGate);
        flushSync();
        await fireEvent.click(screen.getByRole('button', { name: 'Stop tune' }));
        await new Promise((r) => setTimeout(r, 0));
        flushSync();
        const note = screen.getByTestId('stop-note');
        expect(note).toBeVisible();
        expect(note).toHaveTextContent('bridge refused the tune stop (HTTP 503)');
        expect(screen.getByRole('alertdialog')).toContainElement(note);
        expect(screen.getByRole('button', { name: 'Stop tune' })).toBeEnabled();
    });
});
