// FT8 operating state — the reactive mirror of the daemon's FT8 subsystem, fed
// by the injected SSE transport (lib/api/ft8-sse.ts, wired in main.ts per ADR
// 0045 so this module tests without an EventSource). This is the presentation-
// free half of the shipping logging SPA's ft8.svelte.ts monolith: the couplings
// that module reached for directly (config display prefs, the session log, the
// worked-before cache, toasts) become INJECTED seams here.
//
// Lifecycle is VIEW-SCOPED: the FT8 view calls startFt8() on mount and stopFt8()
// on destroy, so the stream — and the daemon's demand-driven audio device — is
// live only while the operator is looking at FT8.

import type {
    Ft8SlotRef,
    Ft8Band,
    DecodeReport,
    OccupancyPayload,
    TxPayload,
    QsoPayload,
    HeldRepeatPayload,
    LoggedPayload,
    AudioLevelPayload,
    Ft8EventHandlers,
} from '../api/ft8-sse';
import { onAudioLevel as audioLevelReceive } from './audioLevel.svelte';
import {
    sessionGet,
    sessionSet,
    sessionRemove,
    storageGet,
    storageSet,
    storageRemove,
} from '../utils/storage';
import { frequencyToBand } from '../utils/frequency';
import { rig } from './rig.svelte';
import { fileUnderArchive, registerArchiveStore } from './archiveStores.svelte';

export type { Ft8SlotRef, Ft8Band } from '../api/ft8-sse';

/** One row in the accumulating Band Activity list. `id` is a stable monotonic
 *  key for the keyed {#each} so rows aren't re-created on every update. */
export interface DecodeEntry {
    id: number;
    startUtc: string;
    freqHz: number;
    dtSec: number;
    snr: number;
    text: string;
}

/** FT8 transmit status (ft8-tx). */
export interface Ft8TxStatus {
    armed: boolean;
    transmitting: boolean;
    message: string;
    offsetHz: number;
    error: string;
    /** Stable cause code for the disarm the frame reports ("" while armed). */
    disarmCause: string;
    /** The daemon's active profile ("FT8" | "FT4"; '' until a frame arrives) — ADR 0080. */
    mode: string;
}

const emptyTxStatus = (): Ft8TxStatus => ({
    armed: false,
    transmitting: false,
    message: '',
    offsetHz: 0,
    error: '',
    disarmCause: '',
    mode: '',
});

/** A refused profile claim, shown as a banner in place of Band Activity until the
 *  re-claim succeeds (ADR 0080). `retryAt` is the wall-clock time of the next
 *  attempt (0 = none scheduled: the daemon gave no hint, the operator must act). */
export interface Ft8ClaimRefusal {
    code: string;
    message: string;
    retryAt: number;
    /** The daemon could not be reached (or answered 5xx — a proxy while it
     *  restarts): the claim is retried when the window comes back online or the
     *  tab is shown, the same signals the stream's own revival uses. */
    transport: boolean;
}

/** Manual sequencer status (ft8-qso) — the active contact the Operate ladder renders. */
export interface Ft8QsoStatus {
    active: boolean;
    role: string; // 'answerer' | 'caller' | 'worker'; '' when idle
    theirCall: string;
    theirGrid: string;
    state: string;
    nextMessage: string;
    /** The run's CQ text as the daemon transmits it (caller frames, both phases —
     *  W-0011): the ladder's CQ rung source while a run is live, whichever tab
     *  started it. '' from an older daemon. */
    cqMessage: string;
    repeats: number;
    maxRepeats: number;
    /** Daemon-armed skip-if-silent (deferred Next): a silent cycle ends the
     *  session instead of keying the repeat. Confirm-by-push via ft8-qso. */
    skipArmed: boolean;
    /** Daemon-pending Next on a Call-CQ contact: park this answerer at the next slot
     *  evaluation and carry on with the run. Confirm-by-push via ft8-qso. Distinct
     *  from skipArmed — that one ends the session on a SILENT cycle; this one fires
     *  on a station that transmits but never advances. */
    nextArmed: boolean;
    /** An auto-work-callers run is live: the next station calling us is worked with
     *  no click. True on IDLE frames too, which is the point — armed-and-waiting and
     *  stopped are otherwise the same "no active contact" view (ADR 0059). */
    autoWorkArmed: boolean;
    ourReport: string;
    theirReport: string;
    theirPeriod: string;
    fd: boolean;
    /** Reduced type-4 (nonstandard/compound call) session — the SPA renders the
     *  bare-calls→RR73→73 ladder (no grid/report rungs, ADR 0048). */
    type4: boolean;
    ourClass: string;
    ourSection: string;
    theirClass: string;
    theirSection: string;
    /** The Call-CQ run's answerer-selection mode ('' outside caller frames) — how
     *  the drawer tells an operator_pick run from an auto one before any answerer
     *  arrives (ADR 0065; the knob itself is config.json-only). */
    answerMode: string;
    /** operator_pick candidates (ADR 0065): stations currently answering our CQ
     *  that the run can actually work, oldest first — the pile-up drawer's content
     *  during a pick run. Empty outside one; a terminal frame clears it. */
    answerers: Ft8CqAnswerer[];
    /** Bagged stations (ADR 0067) — the drain works these in order. */
    queue: Ft8CqAnswerer[];
    /** Stop paused the drain; Resume continues (ADR 0067). */
    drainPaused: boolean;
    /** A station the run is HOLDING instead of answering: already worked on this
     *  band and mode (operator ruling 2026-09-13). null = no hold. */
    held: Ft8HeldRepeat | null;
}

/** The held station off the ft8-qso frame (internal/ft8.HeldRepeat). */
export interface Ft8HeldRepeat {
    call: string;
    grid: string;
    snr: number;
    band: string;
    mode: string;
    submode: string;
    reason: string;
    /** The hold's identity, and the run it stands in (W-0029 part 9): an Ignore
     *  names both, so a hold that has since changed is not the one Ignored. */
    holdId: number;
    runId: string;
}

/** One operator_pick candidate off the ft8-qso frame — snr is our measurement of
 *  their signal, the report a pop would send them. */
export interface Ft8CqAnswerer {
    call: string;
    snr: number;
}

// The wire's `held` as store state; kept out of onQso so its defaults do not
// add to that handler's branch count (observatory baseline).
function heldFromWire(
    h: HeldRepeatPayload | undefined,
    runId: string | undefined
): Ft8HeldRepeat | null {
    if (!h) return null;
    return {
        call: h.call,
        grid: h.grid ?? '',
        snr: h.snr ?? 0,
        band: h.band ?? '',
        mode: h.mode ?? '',
        submode: h.submode ?? '',
        reason: h.reason,
        holdId: h.hold_id,
        runId: runId ?? '',
    };
}

const emptyQsoStatus = (): Ft8QsoStatus => ({
    active: false,
    role: '',
    theirCall: '',
    theirGrid: '',
    state: '',
    nextMessage: '',
    cqMessage: '',
    repeats: 0,
    maxRepeats: 0,
    skipArmed: false,
    nextArmed: false,
    autoWorkArmed: false,
    ourReport: '',
    theirReport: '',
    theirPeriod: '',
    fd: false,
    type4: false,
    ourClass: '',
    ourSection: '',
    theirClass: '',
    theirSection: '',
    answerMode: '',
    answerers: [],
    queue: [],
    drainPaused: false,
    held: null,
});

// Monotonic key source for decode rows. Never reset — uniqueness is all that
// matters and 2^53 ids outlast any session.
let decodeSeq = 0;

// The operator's TX-offset pick persists across a page reload (localStorage) so a
// daemon redeploy — which reloads the page to pick up the new build — doesn't silently
// drop the chosen channel. Best-effort: private-mode / disabled storage falls back
// to session-only. It's an audio offset within the FT8 passband (band-independent),
// so a saved value stays valid across bands.
const OFFSET_KEY = 'sm.ft8.selectedOffset';

function loadSelectedOffset(): number | null {
    try {
        const raw = localStorage.getItem(OFFSET_KEY);
        if (raw === null) return null;
        const n = Number(raw);
        return Number.isFinite(n) ? n : null;
    } catch {
        return null;
    }
}

function saveSelectedOffset(hz: number | null): void {
    try {
        if (hz === null) localStorage.removeItem(OFFSET_KEY);
        else localStorage.setItem(OFFSET_KEY, String(hz));
    } catch {
        // storage unavailable — the pick becomes session-only, which is fine
    }
}

// The CQ token the operator types into the ladder's CQ rung ("CQ AF 7Q5MLV KH78",
// W-0011). The TOKEN is remembered per browser (localStorage) so re-enabling restores
// it; whether it is IN USE is the per-session `cqCustom` enable on the state below —
// plain state by ruling (operator, 2026-09-12), so a reload or a new tab returns the
// rung to the standard CQ and a contest-day "CQ AF" never leaks into an ordinary
// session unnoticed.
const CQ_MODIFIER_KEY = 'sm.ft8.cqModifier';

/** The CQ-token grammar the protocol packs after CQ (go-ft8 pack28): one to four
 *  letters or exactly three digits, after trim + upper-case. Mirrors the daemon's
 *  wire check; the daemon stays the authority through its encoder round trip. */
export const CQ_MODIFIER_RE = /^([A-Z]{1,4}|[0-9]{3})$/;

export function normalizeCqModifier(raw: string): string {
    return raw.trim().toUpperCase();
}

export function cqModifierValid(raw: string): boolean {
    return CQ_MODIFIER_RE.test(normalizeCqModifier(raw));
}

function loadCqModifier(): string {
    return normalizeCqModifier(storageGet(CQ_MODIFIER_KEY) ?? '');
}

/** An optional wire string as the store's '' default — kept out of onQso's own
 *  branch count (that mapper sits at its complexity baseline). */
function strField(v: string | undefined): string {
    return v === undefined ? '' : v;
}

class Ft8State {
    /** Transport OPEN — says nothing about whether slots are flowing. */
    connected = $state(false);
    /** The profile this view claimed and runs on ('FT8' | 'FT4', ADR 0080): set by
     *  the claim, confirmed by every ft8-tx frame. Drives the slot clock. */
    profile: string = $state('FT8');
    /** The pending profile refusal, or null while the claim stands. */
    claimRefusal: Ft8ClaimRefusal | null = $state(null);
    /** The profile claim stands and the stream was opened on it (ADR 0080). Every
     *  TX-STARTING intent is refused until then — an FT4-labelled view must not arm
     *  the still-active FT8 profile. It survives a transient SSE loss (only a stop
     *  or a refusal clears it), so DISARM stays available while the daemon's
     *  stream is reconnecting. */
    claimed = $state(false);
    /** Latest slot any event covered, or null before the first / after leaving. */
    slot: Ft8SlotRef | null = $state(null);
    /** Rolling decode history for Band Activity — newest slot on top, freq-ascending within a slot. */
    decodes: DecodeEntry[] = $state([]);
    /** Per-parity occupancy snapshots (Occupancy panel). The daemon emits one report
     *  per RX slot and slots alternate parity, so we keep the last EVEN and last ODD
     *  and show the one matching the TX slot (opposite the worked station) during a
     *  QSO, or the operator's manual pick when idle — see shownParity. null = that
     *  parity not seen yet. The daemon also skips occupancy on our own TX slots, so
     *  the TX-parity snapshot is the last one seen before keying, which is exactly the
     *  state to pick a clear offset from (you can't measure a slot you transmit in). */
    occupiedByParity: { even: Ft8Band[] | null; odd: Ft8Band[] | null } = $state({
        even: null,
        odd: null,
    });
    suggestedByParity: { even: number[] | null; odd: number[] | null } = $state({
        even: null,
        odd: null,
    });
    /** The parity the operator is VIEWING when idle (manual Even/Odd toggle); during a
     *  QSO the shown parity is forced to the TX parity. */
    occupancyParity: 'even' | 'odd' = $state('even');
    /** Band each parity's snapshot was MEASURED on ('' = not yet known), taken from
     *  the report's own dial_mhz — not from where the rig happens to be when the
     *  report lands. Occupancy is band-specific, so this is what lets a band change
     *  invalidate it — see occupancyStale. Without it, changing band kept the previous
     *  band's picture on screen as though it were current.
     *  PER PARITY, not one shared tag: the two parities are INDEPENDENT snapshots
     *  that arrive in separate slots, so a single tag meant the first report on the
     *  new band re-validated the other parity's OLD-band data — and since
     *  effectiveOffset falls back to suggested[0], that stale cross-band pick could
     *  become the transmit offset with no operator action (codex P1 on 6088b931).
     *  The exposure is not hypothetical: during a CQ run the TX parity never fills
     *  (the daemon skips our own TX slots), so it is exactly the parity that would
     *  keep serving pre-QSY data. */
    occupancyBandByParity: { even: string; odd: string } = $state({ even: '', odd: '' });
    /** Slot start (RFC3339 UTC) each parity's snapshot was captured in ('' = none),
     *  and the latest slot start SEEN per parity on any event — the ft8-decode
     *  heartbeat fires for every slot, including the ones we keyed, which carry no
     *  occupancy. Together they tell whether a parity's reading is BEHIND its slot
     *  clock: a later slot of that parity arrived with no reading (a Call-CQ run keys
     *  every slot of its parity, so its snapshot stays the pre-run one). Ruling
     *  2026-09-16 (a): keep that last reading on show, labelled with its age. */
    occupancySlotByParity: { even: string; odd: string } = $state({ even: '', odd: '' });
    slotSeenByParity: { even: string; odd: string } = $state({ even: '', odd: '' });
    /** Audio passband the picker spans (Hz); daemon standard 200–3000 until the first report. */
    passbandLow = $state(200);
    passbandHigh = $state(3000);
    /** Nominal signal width (Hz) — the footprint a TX offset occupies. */
    signalWidth = $state(50);
    /** Band Activity typed filter (funnel popover); session-scoped, empty = no filter. */
    bandFilter = $state('');
    /** Operator-picked TX audio offset (Hz), or null before a pick. Set by the
     *  Occupancy picker (selectOffset); until then TX falls back to the daemon's
     *  top-ranked clear offset via effectiveOffset. Seeded from localStorage so a
     *  page reload (e.g. a daemon redeploy) keeps the chosen channel. */
    selectedOffset: number | null = $state(loadSelectedOffset());
    /** Call-CQ slot parity (WSJT-X "Tx even/1st"). 'next' = fire next slot regardless. */
    txParity: 'next' | 'even' | 'odd' = $state('next');
    /** Custom-CQ enable (W-0011) — per SESSION by ruling (2026-09-12): plain state,
     *  never persisted, so a reload or a new tab returns to the standard CQ. */
    cqCustom = $state(false);
    /** The CQ token ("AF", "DX", "590"), remembered per browser; it rides the CQ
     *  only while cqCustom is on. Always normalised (trimmed, upper-case). */
    cqModifier = $state(loadCqModifier());
    /** The SESSION's answerer-selection mode (ADR 0066) — the Answer selector
     *  in the TX control bar. Seeded from the config default at boot
     *  (setFt8SessionDefaults); plain state, so a reload reasserts the
     *  default. The run about to start obeys THIS, never config directly. */
    answerMode: 'auto_first' | 'auto_strongest' | 'operator_pick' = $state('operator_pick');
    /** Which Occupancy presentation the operator prefers — 'spectrum' (continuous
     *  click-anywhere bar, the default — operator 2026-07-13) or 'channels'
     *  (discrete ~50 Hz strip). Both render the same snapshot and write the same
     *  selectedOffset; this is just the view. In-memory (survives a view toggle;
     *  resets on a full refresh). */
    occupancyView: 'channels' | 'spectrum' = $state('spectrum');
    /** Transmit status (ft8-tx). */
    tx: Ft8TxStatus = $state(emptyTxStatus());
    /** Manual sequencer status (ft8-qso). */
    qso: Ft8QsoStatus = $state(emptyQsoStatus());

    /** The offset TX will actually use: the operator's explicit pick, else the
     *  daemon's best-ranked clear offset, else null (no clear channel known yet —
     *  the TX surface gates off). Both the Operate readout and the click-to-answer
     *  handlers read this, so "where will I transmit" is answered in one place. */
    get effectiveOffset(): number | null {
        return this.selectedOffset ?? this.suggested[0] ?? null;
    }

    /** Parity of the slot the operator will TRANSMIT in — the occupancy that actually
     *  matters. During a QSO it's the OPPOSITE of the worked station's parity (you TX
     *  on the alternate slot); idle, it's the manual Even/Odd pick. */
    get shownParity(): 'even' | 'odd' {
        const tp = this.qso.active ? this.qso.theirPeriod : '';
        if (tp === 'even') return 'odd';
        if (tp === 'odd') return 'even';
        return this.occupancyParity;
    }

    /** True while a QSO forces the shown parity (the Even/Odd toggle is locked to TX). */
    get occupancyParityLocked(): boolean {
        const tp = this.qso.active ? this.qso.theirPeriod : '';
        return tp === 'even' || tp === 'odd';
    }

    /** True when the held snapshots were captured on a DIFFERENT band than the rig is
     *  on now. Occupancy is band-specific — who is using which audio offset on 15 m
     *  says nothing about 12 m — so a carried-over snapshot must never render as
     *  current. Only invalidates when both bands are known: with CAT off the band can
     *  be blank, and blanking the panel then would be worse than showing what we have. */
    get occupancyStale(): boolean {
        const captured = this.occupancyBandByParity[this.shownParity];
        return rig.band !== '' && captured !== '' && captured !== rig.band;
    }

    /** Busy bands for the SHOWN parity — the Occupancy components read this. */
    get occupied(): Ft8Band[] {
        if (this.occupancyStale) return [];
        return this.occupiedByParity[this.shownParity] ?? [];
    }

    /** Daemon-ranked clear offsets for the SHOWN parity, best first. Feeds effectiveOffset. */
    get suggested(): number[] {
        if (this.occupancyStale) return [];
        return this.suggestedByParity[this.shownParity] ?? [];
    }

    /** Whether the shown parity has a usable snapshot (gates the empty state). */
    get hasOccupancy(): boolean {
        if (this.occupancyStale) return false;
        return this.occupiedByParity[this.shownParity] !== null;
    }

    /** WHY the panel is empty, so it can say something true instead of implying that
     *  data is imminent. 'tx-parity' is the trap: during a session the panel is locked
     *  to the parity we TRANSMIT in, and the daemon deliberately skips occupancy for a
     *  slot we transmitted in (the captured audio is our own signal) — so while a CQ
     *  run continues that parity can NEVER fill, and "Waiting for slot…" waits forever
     *  (dogfood 2026-07-26, on a band change straight into a run). */
    get occupancyEmptyReason(): '' | 'waiting' | 'tx-parity' {
        if (this.hasOccupancy) return '';
        return this.occupancyParityLocked ? 'tx-parity' : 'waiting';
    }

    /** Slot start (RFC3339 UTC) of the reading on show, '' when there is none. */
    get occupancyReadingAt(): string {
        if (!this.hasOccupancy) return '';
        return this.occupancySlotByParity[this.shownParity];
    }

    /** True when the reading on show is older than the latest slot of its parity —
     *  a slot of that parity has passed with no reading (we keyed it, or the daemon
     *  could not place it). The panel then labels the reading with its age instead
     *  of presenting it as current. Never true without a usable reading: a
     *  cross-band snapshot is discarded (occupancyStale), not aged. */
    get occupancyBehind(): boolean {
        const at = this.occupancyReadingAt;
        if (at === '') return false;
        const seen = this.slotSeenByParity[this.shownParity];
        return seen !== '' && Date.parse(seen) > Date.parse(at);
    }

    /** Commit the operator's TX-offset pick (Hz). One mutation point so both
     *  Occupancy views funnel through here; picking pins effectiveOffset, ending the
     *  daemon-suggested auto fallback (which otherwise moves each slot). */
    selectOffset(hz: number): void {
        this.selectedOffset = hz;
        saveSelectedOffset(hz);
    }

    /** Switch the Occupancy presentation (persists only in memory). */
    setOccupancyView(v: 'channels' | 'spectrum'): void {
        this.occupancyView = v;
    }

    /** Switch the manually-viewed occupancy parity (idle only; a QSO overrides it). */
    setOccupancyParity(p: 'even' | 'odd'): void {
        this.occupancyParity = p;
    }

    /** Drop the accumulated feed — a band change makes prior rows misleading. */
    clearDecodes(): void {
        this.decodes = [];
    }

    /** Last operating band seen by noteOperatingBand — transition bookkeeping,
     *  plain (non-reactive) and deliberately NOT reset on view close: a band
     *  change made while the FT8 view is closed must still clear the
     *  (module-singleton) decode feed on reopen. */
    lastSeenBand = '';

    /** Band-change watcher for Band Activity (ported from the logging SPA's
     *  Ft8Panel, dogfood niggle 2026-07-19): the FT8 view feeds it the rig's
     *  operating band each render. Crossing a band boundary clears the decode
     *  feed — accumulated rows are the previous band's watering hole and would
     *  be misleading mixed with the new band's traffic. Intra-band dial nudges
     *  don't wipe the list, and an empty band ('' — no/invalid dial freq) is
     *  ignored so a transient unknown doesn't clear it. The pick queue is
     *  daemon state (ADR 0067) with no SPA copy to clear: a dial move ends
     *  the session AND the run daemon-side (the dial guard abandons, and
     *  abandon stops the run — ADR 0059 W6), and the published status only
     *  carries the queue inside a pick context (`pickContextLocked`). */
    noteOperatingBand(band: string): void {
        if (band === '' || band === this.lastSeenBand) return;
        this.lastSeenBand = band;
        this.clearDecodes();
    }
}

export const ft8State = new Ft8State();

/*
    Injected seams (ADR 0045). The shipping module read these from configState /
    sessionQsosState / toasts directly; here main.ts wires them.
*/

/** Notified when a session ends for a reason the operator did NOT cause, with the
 *  daemon's stable code (`dial_moved` | `dial_unknown`) and the call we were
 *  working, if any. Null until wired; main.ts turns it into a toast.
 *
 *  Exists because a safety stop the operator cannot SEE is indistinguishable from a
 *  hang: the ladder simply vanished, and the first on-air read of a working dial
 *  guard was "moving the dial does not stop TX" (dogfood 2026-07-27). */
let sessionEndedSink: ((reason: string, theirCall: string) => void) | null = null;

export function setFt8SessionEndedSink(fn: (reason: string, theirCall: string) => void): void {
    sessionEndedSink = fn;
}

/** Notified when TX disarms underneath the operator, with the daemon's stable
 *  cause code — the arm-only sibling of the session-ended sink. The morning it
 *  exists for: a 200 Hz dial nudge with no session active disarmed TX, and the
 *  only visible change was the armed chip flipping (dogfood 2026-08-07). Fires
 *  only on an OBSERVED armed→disarmed edge with a non-operator cause, and not
 *  when the same event already produced a session-ended notice. */
let txDisarmedSink: ((cause: string) => void) | null = null;

export function setFt8TxDisarmedSink(fn: (cause: string) => void): void {
    txDisarmedSink = fn;
}

/** One-shot suppression: a session end sets it, the disarm edge of the same
 *  teardown consumes it (the daemon publishes the terminal ft8-qso frame first,
 *  from inside the disarm). Cleared on any arm/disarm edge so it cannot
 *  suppress a LATER unrelated disarm. */
let suppressDisarmNoticeFor = '';

/** A disarm notice held while the session still shows locally active: the hub
 *  replays cached events tx-BEFORE-qso, so after a reconnect the disarm edge
 *  arrives ahead of the terminal frame that explains it (codex P2 on a11079b8).
 *  The next qso frame decides — a reasoned session end drops it (one notice per
 *  event), a reasonless frame flushes it (a safety stop is never lost). */
let heldDisarmNotice = '';

/** Band Activity display prefs (config.json ft8.display). Defaults until /v1/config
 *  loads: accumulate the feed, cap at 100 rows, don't float CQ rows to the top.
 *  `$state` because /v1/config is fetched async — on a hard reload it lands AFTER
 *  first paint, and readers (cq-to-top ordering, hide-hashed filter) must re-derive
 *  when it does. (A plain `let` self-heals only on the next decode; empty until then.) */
let displayPrefs = $state<{
    feedMode: 'accumulate' | 'single';
    historyMax: number;
    cqToTop: boolean;
    hideHashedCalls: boolean;
}>({
    feedMode: 'accumulate',
    historyMax: 100,
    cqToTop: false,
    hideHashedCalls: false,
});

export function setFt8DisplayPrefs(p: Partial<typeof displayPrefs>): void {
    displayPrefs = { ...displayPrefs, ...p };
}

/** Whether Band Activity floats CQ rows above the rest (config ft8.display.cq_to_top).
 *  Read by the Band Activity renderer; reactive so a late /v1/config re-orders the feed. */
export function ft8CqToTop(): boolean {
    return displayPrefs.cqToTop;
}

/** Whether Band Activity hides decodes with an unresolved hashed call ("<...>")
 *  (config ft8.display.hide_hashed_calls). Config-read like the feed prefs; the
 *  live toggle UI arrives with the app's config-editing surface. */
export function ft8HideHashed(): boolean {
    return displayPrefs.hideHashedCalls;
}

/** The operator's station callsign (config), so Band Activity can flag decodes
 *  that are calling US (`<me> <them> <grid>`). Injected from `/v1/config`, which is
 *  fetched async — so a hard reload (cache bypassed) sets this AFTER first paint.
 *  `$state` so late-arriving config re-derives readers (e.g. the Operate ladder's
 *  CQ rung); a plain `let` left the ladder showing a bare `CQ` with no callsign.
 *  '' matches nothing. An injected seam, not a prop drilled through the view. */
let operatorCall = $state('');

export function setFt8OperatorCall(c: string): void {
    operatorCall = c;
}

export function ft8OperatorCall(): string {
    return operatorCall;
}

/** The operator's Maidenhead grid (config), the near end of Band Activity's
 *  per-CQ short-path bearing + the ladder's CQ-rung grid. Injected async from
 *  `/v1/config` (see operatorCall) — `$state` so a late set re-derives readers.
 *  '' → no bearing shown. */
let myGrid = $state('');

export function setFt8MyGrid(g: string): void {
    myGrid = g;
}

export function ft8MyGrid(): string {
    return myGrid;
}

/** Sink for a completed FT8 QSO (ft8-logged) — main.ts routes it to the shared
 *  session log + enrich cache + toast. Null until wired; the event is one-shot
 *  (not replayed), so a dropped early event just isn't shown. */
let loggedSink: ((p: LoggedPayload, archiveId: string | null) => void) | null = null;

export function setFt8LoggedSink(fn: (p: LoggedPayload, archiveId: string | null) => void): void {
    loggedSink = fn;
}

/*
    TX action seam (ADR 0045 + ADR 0029/0030/0031/0033). This is the first path
    from this SPA that keys the rig, so it goes through the daemon exactly like the
    tune carrier: the SPA sends an INTENT (arm, call CQ, answer, work, abandon); the
    daemon owns arming, the guaranteed stop, and the CQ→73 sequencing, then confirms
    by push (ft8-tx / ft8-qso SSE). No optimistic local state — the buttons reflect
    ft8State.tx / ft8State.qso. main.ts injects the actions (adapting lib/api
    ft8tx/ft8qso), so this module never imports the api layer.

    Result is {ok,message}: the caller (control bar / Band Activity click) toasts on
    failure; the daemon single-flights competing starts and 409s the loser, so the
    per-component in-flight latches are a nicety over the daemon's own guarantee.
*/
export type Ft8TxResult = { ok: boolean; message: string };

/*
    FT8 ARM confirm-by-push (F-04, ADR 0078; operator-ratified 2026-09-05). Arming
    grants permission to key and transmits nothing: internal/ft8 ArmTx opens the
    playback device and pins the dial, and PTT is asserted only by a later
    CQ/answer/work send. The POST is a bare 202; the authoritative armed state
    arrives on the ft8-tx SSE. A FIRED timeout is therefore outcome-UNKNOWN —
    reconciled against the next VALID ft8-tx frame matching the requested state,
    else unknown — never a definite failure and never a claim of success.

    The result is FT8-SPECIFIC on purpose (the rig family's RigWriteResult stays
    scoped to rig/tune): there is no `alreadySatisfied` — the daemon 202s the
    already-in-state no-op and the control only ever requests the OPPOSITE of
    pushed state — and nothing optimistic to roll back, because the control renders
    pushed state alone (so a timed-out disarm can never show TX as down). The
    sequencer's other actions keep Ft8TxResult until their own slice.
*/
export type Ft8ArmSendOutcome =
    | { kind: 'accepted' } // 202 seen
    | { kind: 'refused'; message: string } // HTTP 4xx/5xx — the daemon answered
    | { kind: 'transport'; message: string } // non-timeout network failure
    | { kind: 'timedOut'; message: string }; // fired timeout — no response; may or may not have reached the daemon

export type Ft8ArmResult =
    | { status: 'accepted' } // the 202 — never a claim about the resulting state
    | { status: 'observed' } // timed out, then a matching ft8-tx frame inside the grace
    | { status: 'superseded' } // a newer opposite request took over (silent)
    | { status: 'unknown'; message: string } // timed out, grace exhausted, no match
    | { status: 'failed'; kind: 'refused' | 'transport'; message: string };

/** Grace after a fired timeout in which a matching ft8-tx frame still confirms
 *  the request (operator-chosen 2 s; FT8-local, not shared with the rig lane). */
export const FT8_ARM_GRACE_MS = 2000;

// Target-specific unknown wording (operator-ratified): the DAEMON reports the FT8
// arm state, not the radio — so only the disable case asks for a look at the rig.
export const FT8_ARM_UNKNOWN_ENABLE_MSG =
    "Couldn't confirm that TX was enabled. The control will update when Station Manager reports its state.";
export const FT8_ARM_UNKNOWN_DISABLE_MSG =
    "Couldn't confirm that TX was disabled. Check the radio; the control will update when Station Manager reports its state.";

// Stations the sequencer has engaged since this tab loaded. Deliberately keyed on
// ENGAGEMENT, not on a completed QSO: an abandoned contact ends up in here too, and
// that is the safe direction. The only consumer is the deliberate-repeat decision,
// where the flag merely bypasses duplicate protection — so over-marking stores a
// genuinely new contact (correct), while under-marking silently loses a real on-air
// exchange. In-memory like the pile-up stack: live operating state, not durable.
// Deliberately a plain Set, not SvelteSet: nothing RENDERS from it. It is read
// imperatively by the click handlers, and by the pile-up drain's $effect — which
// already re-runs on `ft8State.qso.active`, the very signal that also updates this
// set, so the effect always sees a current value without the set itself being a
// reactive dependency. Reactivity here would buy nothing and cost a proxy on a
// hot path.
// Survives a RELOAD, dies with the tab — sessionStorage matches the set's semantics
// exactly. Without it, a reload inside the async-logging window drops the engagement
// before `session.qsos` has learned it, which is precisely the data-loss case this
// set exists to prevent (codex a5667b00 P1).
// One set per QSO archive within the tab, like the Session list (ADR 0094 update):
// it decides allow_duplicate, so an engagement in one archive must never bypass
// duplicate protection in another. Selected by the proven archive and written only
// for frames labelled with it (archiveStores.svelte.ts).
const ENGAGED_PREFIX = 'sm.ft8.engaged.';
let engagedArchive: string | null = null;

// eslint-disable-next-line svelte/prefer-svelte-reactivity
const engagedThisSession = new Set<string>();

/** Keyed by CALL|BAND, matching how both consumers define a same-session duplicate.
 *  Callsign alone would classify the FIRST contact on a NEW band as a repeat, sending
 *  allow_duplicate:true — and `force` makes Submit use a RANDOM dedupe key, so that
 *  contact loses its duplicate protection entirely (codex a5667b00 P2). */
function engagedKey(call: string, band: string): string {
    return `${call.trim().toUpperCase()}|${band.trim().toUpperCase()}`;
}

function loadEngaged(archiveId: string): string[] {
    const raw = sessionGet(ENGAGED_PREFIX + archiveId);
    if (raw === null) return [];
    try {
        const v: unknown = JSON.parse(raw);
        return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [];
    } catch {
        return []; // corrupt payload — start clean rather than throw on boot
    }
}

function saveEngaged(): void {
    if (engagedArchive === null) return;
    sessionSet(ENGAGED_PREFIX + engagedArchive, JSON.stringify([...engagedThisSession]));
}

/** True when this session has already engaged `call` — used to decide whether an
 *  operator action is a DELIBERATE repeat. Complements `session.qsos`, which only
 *  learns about a contact once the daemon has finished logging it asynchronously. */
export function ft8EngagedThisSession(call: string, band: string): boolean {
    return engagedThisSession.has(engagedKey(call, band));
}

/** Restore the engaged set for the bound archive from session storage. The store
 *  hook below calls it when the page proves its archive; tests call it to model a
 *  page reload on the same archive — deliberately the same function, so the boot
 *  path is the one the tests exercise. The reset seam further down models a fresh
 *  TAB by clearing storage as well. */
export function reloadFt8EngagedFromStorage(): void {
    engagedThisSession.clear();
    if (engagedArchive === null) return;
    for (const k of loadEngaged(engagedArchive)) engagedThisSession.add(k);
}

registerArchiveStore({
    load(archiveId) {
        engagedArchive = archiveId;
        reloadFt8EngagedFromStorage();
    },
    clear() {
        engagedArchive = null;
        engagedThisSession.clear();
    },
});

/** Test seam: forget the engaged-call set (a fresh tab starts empty). */
export function resetFt8EngagedThisSession(): void {
    engagedThisSession.clear();
    if (engagedArchive !== null) sessionRemove(ENGAGED_PREFIX + engagedArchive);
}

export interface Ft8AnswerArgs {
    theirCall: string;
    theirGrid: string;
    slotUtc: string;
    offsetHz: number;
    opFreqMHz: number;
    fd: boolean;
    /** Reduced type-4 (nonstandard/compound call) answer — bare-calls→RR73→73, no
     *  grid/report (ADR 0048). Mutually exclusive with fd. */
    type4?: boolean;
    /** The station to call is the one the heard line was ADDRESSED TO, not its sender
     *  (2026-11-17). slotUtc is still the slot the line was heard in. A standard answer
     *  only: mutually exclusive with fd and type4, and theirGrid is ''. */
    addressee?: boolean;
    /** Our SNR of their CQ — logged as RST_SENT for an FD or type-4 answer (neither
     *  exchanges a report). */
    theirSnr: number;
    /** The session's answerer-selection mode (ADR 0066) — filled by the answerCq
     *  wrapper from ft8State; callers never set it. */
    answerMode?: string;
    /** True when the operator is deliberately working a station ALREADY logged this
     *  session — a repair (they never copied our RR73), a sked, a second report. SM
     *  deduplicates on call+band+mode+freq+date+HH:MM, so without this a second contact
     *  inside one minute is folded into the first and never stored: the operator
     *  transmits a full exchange and sees no row. Only set from an explicit operator
     *  action on a station the UI already shows as worked. */
    allowDuplicate?: boolean;
}

export interface Ft8WorkArgs {
    theirCall: string;
    theirGrid: string;
    /** Our SNR of their call to us — the report we send back (RST_SENT). */
    theirSnr: number;
    /** The session's answerer-selection mode (ADR 0066) — filled by the workCaller
     *  wrapper from ft8State; callers never set it. */
    answerMode?: string;
    slotUtc: string;
    offsetHz: number;
    opFreqMHz: number;
    /** Present when the caller sent an FD exchange — work them Field Day style. */
    fd?: { class: string; section: string };
    /** True when the operator is deliberately working a station ALREADY logged this
     *  session — a repair (they never copied our RR73), a sked, a second report. SM
     *  deduplicates on call+band+mode+freq+date+HH:MM, so without this a second contact
     *  inside one minute is folded into the first and never stored: the operator
     *  transmits a full exchange and sees no row. Only set from an explicit operator
     *  action on a station the UI already shows as worked. */
    allowDuplicate?: boolean;
}

/** Set the CQ token from the ladder's field: normalised, and remembered per browser
 *  (empty forgets it). Validity is the caller's question (cqModifierValid). */
export function setCqModifier(raw: string): void {
    const token = normalizeCqModifier(raw);
    ft8State.cqModifier = token;
    if (token === '') storageRemove(CQ_MODIFIER_KEY);
    else storageSet(CQ_MODIFIER_KEY, token);
}

export interface Ft8TxActions {
    /** The arm seam reports the TRANSPORT outcome; armTx below turns it into the
     *  confirm-by-push Ft8ArmResult (the watch lives here, not in main.ts). */
    arm(armed: boolean): Promise<Ft8ArmSendOutcome>;
    callCq(
        offsetHz: number,
        opFreqMHz: number,
        parity: 'next' | 'even' | 'odd',
        answerMode: string,
        cqModifier: string
    ): Promise<Ft8TxResult>;
    answerCq(a: Ft8AnswerArgs): Promise<Ft8TxResult>;
    workCaller(a: Ft8WorkArgs): Promise<Ft8TxResult>;
    abandon(): Promise<Ft8TxResult>;
    skip(armed: boolean): Promise<Ft8TxResult>;
    next(): Promise<Ft8TxResult>;
    /** Stop the auto-work run WITHOUT ending any active contact (ADR 0065 — the
     *  Auto-work pill's click action; abandon stops both). */
    stopAutoWork(): Promise<Ft8TxResult>;
    bagAnswerer(call: string): Promise<Ft8TxResult>;
    unbagAnswerer(call: string): Promise<Ft8TxResult>;
    resumeDrain(): Promise<Ft8TxResult>;
    /** Commit a listed answerer into an operator_pick Call-CQ run (ADR 0065) —
     *  the pile-up drawer's per-candidate Work action. */
    pickAnswerer(call: string): Promise<Ft8TxResult>;
    /** Ignore the hold named (W-0029 part 9). The daemon answers what it did. */
    ignoreHold(h: Ft8HeldRepeat): Promise<Ft8IgnoreResult>;
}

/** What an Ignore did (W-0029 part 9): `bypassed` — the station is not held on
 *  its next call in this run; `declined` — the session holds a contact with it,
 *  ignored for the rest of the run. `stale` marks a refusal because the hold
 *  named is no longer the one standing: nothing was changed. */
export type Ft8IgnoreResult =
    | { ok: true; outcome: 'bypassed' | 'declined'; call: string }
    | { ok: false; stale: boolean; message: string };

let txActions: Ft8TxActions | null = null;

export function setFt8TxActions(a: Ft8TxActions): void {
    txActions = a;
}

/** Boot seed for the session knobs (ADR 0066): config.json holds only the
 *  DEFAULTS — the answer mode seeds the session selector, and the auto-work
 *  knob seeds the one-shot toggle's initial state. Called once from main.ts
 *  with the /v1/config GET; the session then owns both. */
export function setFt8SessionDefaults(answerMode: string): void {
    if (
        answerMode === 'auto_first' ||
        answerMode === 'auto_strongest' ||
        answerMode === 'operator_pick'
    ) {
        ft8State.answerMode = answerMode;
    }
}

const txUnavailable: Ft8TxResult = { ok: false, message: 'FT transmit is unavailable.' };

// The archive-switch gate (ADR 0071): every TX-starting intent — arm, Call CQ,
// answer, work a caller — is refused while an archive switch is in flight or
// unresolved, because the session's logbook binding may belong to the OLD
// archive. Injected by main.ts; null when no gate is wired.
let admissionGate: (() => string | null) | null = null;
export function setFt8AdmissionGate(fn: (() => string | null) | null): void {
    admissionGate = fn;
}

/** The refusal a TX-starting intent gets until the claimed profile's stream is
 *  OPEN, or null when it may proceed: before the claim, and again while the
 *  stream is down. The daemon knows one profile and arms whichever it is on;
 *  a restart puts it back on FT8, and only a stream it admitted on our
 *  `?mode=` proves it has not moved (a claim is refused busy while that
 *  stream is subscribed). Disarm and abandon never wait (codex 67cc1b96 P1). */
function txStartRefusal(): Ft8TxResult | null {
    const gated = admissionGate?.() ?? null;
    if (gated !== null) return { ok: false, message: gated };
    if (!ft8State.claimed) {
        return {
            ok: false,
            message: `${ft8State.profile} is not claimed yet — wait for the view to connect.`,
        };
    }
    if (!ft8State.connected) {
        return {
            ok: false,
            message: `${ft8State.profile} stream is reconnecting — wait for it before transmitting.`,
        };
    }
    return null;
}

/*
    The single-flight arm WATCH (F-04). Armed BEFORE the POST so a frame landing
    while the request is in flight is not missed; resolved by onTx only on a NEW
    frame whose `armed` equals the requested value — a hub-replayed pre-request
    frame carries the old value and cannot satisfy it. A newer request supersedes
    the older one at once. Every terminal path — a prompt 202, a refusal, a
    transport failure, a match, the grace expiring, or supersession — clears the
    watch and cancels its timer, so nothing lingers past the result.
*/
interface ArmWatch {
    target: boolean;
    superseded: boolean;
    resolveMatch: () => void;
    matched: Promise<void>;
    /** Installed while the grace runs: cancels the timer and settles the wait. */
    cancelGrace: (() => void) | null;
}
let armWatch: ArmWatch | null = null;

function armArmWatch(target: boolean): ArmWatch {
    const prev = armWatch;
    if (prev !== null) {
        prev.superseded = true;
        prev.cancelGrace?.(); // the newer request wins now — no lingering grace timer
    }
    let resolveMatch!: () => void;
    const matched = new Promise<void>((res) => (resolveMatch = res));
    const w: ArmWatch = { target, superseded: false, resolveMatch, matched, cancelGrace: null };
    armWatch = w;
    return w;
}

function clearArmWatch(w: ArmWatch): void {
    if (armWatch === w) armWatch = null;
}

/** Called by onTx: resolve the pending watch only on the evidence THIS frame carries. */
function matchArmWatch(p: TxPayload): void {
    const w = armWatch;
    if (w !== null && !w.superseded && p.armed === w.target) w.resolveMatch();
}

// Race a matching frame against the grace window; true = observed.
function awaitArmMatch(w: ArmWatch): Promise<boolean> {
    return new Promise<boolean>((resolve) => {
        let done = false;
        let timer: ReturnType<typeof setTimeout> | null = null;
        const finish = (observed: boolean): void => {
            if (done) return;
            done = true;
            if (timer !== null) clearTimeout(timer);
            w.cancelGrace = null;
            clearArmWatch(w);
            resolve(observed);
        };
        timer = setTimeout(() => finish(false), FT8_ARM_GRACE_MS);
        w.cancelGrace = () => finish(false);
        void w.matched.then(() => finish(true));
    });
}

/** Arm (true) or disarm (false) the TX path — the operator's consent to key.
 *  Confirm-by-push (F-04): 202 → accepted; refusal / transport → failed; a fired
 *  timeout → observed on a matching ft8-tx frame inside the grace, else unknown
 *  (wording names the requested direction); a newer request → superseded. */
export async function armTx(armed: boolean): Promise<Ft8ArmResult> {
    if (!txActions) {
        return { status: 'failed', kind: 'transport', message: txUnavailable.message };
    }
    // Arming starts TX; disarming never does, and must stay available after an
    // established claim even while the stream is down (ADR 0080).
    if (armed) {
        const refusal = txStartRefusal();
        if (refusal !== null)
            return { status: 'failed', kind: 'refused', message: refusal.message };
    }
    const watch = armArmWatch(armed);
    const out = await txActions.arm(armed);
    if (watch.superseded) return { status: 'superseded' };
    switch (out.kind) {
        case 'accepted':
            clearArmWatch(watch);
            return { status: 'accepted' };
        case 'refused':
            clearArmWatch(watch);
            return { status: 'failed', kind: 'refused', message: out.message };
        case 'transport':
            clearArmWatch(watch);
            return { status: 'failed', kind: 'transport', message: out.message };
        case 'timedOut': {
            const observed = await awaitArmMatch(watch);
            if (watch.superseded) return { status: 'superseded' };
            if (observed) return { status: 'observed' };
            return {
                status: 'unknown',
                message: armed ? FT8_ARM_UNKNOWN_ENABLE_MSG : FT8_ARM_UNKNOWN_DISABLE_MSG,
            };
        }
    }
}

/** Start a Call-CQ session on the given offset + dial frequency and slot parity. */
export function callCq(
    offsetHz: number,
    opFreqMHz: number,
    parity: 'next' | 'even' | 'odd'
): Promise<Ft8TxResult> {
    const refusal = txStartRefusal();
    if (refusal !== null) return Promise.resolve(refusal);
    // The token rides only while the per-session enable is on; an unpackable one is
    // refused here as well as at the button, so no client path can start a CQ the
    // daemon would reject (the daemon re-checks regardless).
    const cqModifier = ft8State.cqCustom ? ft8State.cqModifier : '';
    if (cqModifier !== '' && !cqModifierValid(cqModifier)) {
        return Promise.resolve({
            ok: false,
            message: 'CQ token must be one to four letters or three digits.',
        });
    }
    return txActions
        ? txActions.callCq(offsetHz, opFreqMHz, parity, ft8State.answerMode, cqModifier)
        : Promise.resolve(txUnavailable);
}

// ADR 0067 retired the per-click auto-work intent grammar (toggle, chord,
// wire flag, refusal verdict): the session's Answer mode alone decides run
// behaviour, and the run surface renders it.
/** Start answering a CQ (standard or FD) from a clicked Band Activity decode.
 *  The session's Answer mode rides every start (ADR 0067) — it alone decides
 *  whether a run follows and how it selects. */
export function answerCq(a: Ft8AnswerArgs): Promise<Ft8TxResult> {
    if (!txActions) return Promise.resolve(txUnavailable);
    const refusal = txStartRefusal();
    if (refusal !== null) return Promise.resolve(refusal);
    return txActions.answerCq({ ...a, answerMode: ft8State.answerMode });
}

/** Start working a station calling us from a clicked directed-at-me decode. */
export function workCaller(a: Ft8WorkArgs): Promise<Ft8TxResult> {
    if (!txActions) return Promise.resolve(txUnavailable);
    const refusal = txStartRefusal();
    if (refusal !== null) return Promise.resolve(refusal);
    return txActions.workCaller({ ...a, answerMode: ft8State.answerMode });
}

/** Stop the run — the run surface's Stop (ADR 0067): an auto run stops
 *  outright; a pick run's drain PAUSES (queue kept; resumeDrain continues). */
export function stopAutoWork(): Promise<Ft8TxResult> {
    return txActions ? txActions.stopAutoWork() : Promise.resolve(txUnavailable);
}

/** Bag a listed caller into the pick queue (ADR 0067). */
export function bagAnswerer(call: string): Promise<Ft8TxResult> {
    return txActions ? txActions.bagAnswerer(call) : Promise.resolve(txUnavailable);
}

/** Return a bagged station to the listed set (ADR 0067). */
export function unbagAnswerer(call: string): Promise<Ft8TxResult> {
    return txActions ? txActions.unbagAnswerer(call) : Promise.resolve(txUnavailable);
}

/** Continue a paused pick-queue drain (ADR 0067). */
export function resumeDrain(): Promise<Ft8TxResult> {
    return txActions ? txActions.resumeDrain() : Promise.resolve(txUnavailable);
}

/** Pop a listed operator_pick answerer into the Call-CQ run (ADR 0065). The commit
 *  is confirmed by push — the ft8-qso frame the pop publishes. */
export function pickAnswerer(call: string): Promise<Ft8TxResult> {
    return txActions ? txActions.pickAnswerer(call) : Promise.resolve(txUnavailable);
}

/** Ignore a repeat hold, naming it (W-0029 part 9). The hold's end comes back
 *  by push, the verdict in the answer. */
export function ignoreHold(h: Ft8HeldRepeat): Promise<Ft8IgnoreResult> {
    return txActions
        ? txActions.ignoreHold(h)
        : Promise.resolve({ ok: false, stale: false, message: txUnavailable.message });
}

/** Abandon any active sequenced session. */
export function abandonQso(): Promise<Ft8TxResult> {
    return txActions ? txActions.abandon() : Promise.resolve(txUnavailable);
}

/** Arm/disarm skip-if-silent on the active session (deferred Next, daemon-side):
 *  armed, a silent cycle ends the session instead of keying the repeat. The armed
 *  state renders from qso.skipArmed (confirm-by-push via ft8-qso). */
export function skipQso(armed: boolean): Promise<Ft8TxResult> {
    return txActions ? txActions.skip(armed) : Promise.resolve(txUnavailable);
}

/** Move on from a stuck Call-CQ contact without ending the run (see nextFt8Answerer).
 *  The pending state renders from qso.nextArmed (confirm-by-push via ft8-qso). */
export function nextAnswerer(): Promise<Ft8TxResult> {
    return txActions ? txActions.next() : Promise.resolve(txUnavailable);
}

/*
    Transport handlers — the object handed to the injected opener (openFt8Events).
    Pure state transitions; the transport does the EventSource + JSON parse.
*/
/** Advance a parity's latest-seen slot (occupancy age bookkeeping). Monotonic: a
 *  replayed or late event never moves it backwards. */
function noteSlotSeen(period: string, startUtc: string): void {
    if ((period !== 'even' && period !== 'odd') || startUtc === '') return;
    const prev = ft8State.slotSeenByParity[period];
    if (prev !== '' && Date.parse(prev) >= Date.parse(startUtc)) return;
    ft8State.slotSeenByParity[period] = startUtc;
}

export const ft8Link: Ft8EventHandlers = {
    onOpen(): void {
        ft8State.connected = true;
        // The claim stands only once THIS stream has opened (ADR 0080): between
        // the subscription and its open event another claim can still win and
        // the daemon refuses the stream, so a claim marked at construction could
        // arm the wrong profile. From this open onward a transient error keeps it.
        if (claimAwaitingOpen) {
            claimAwaitingOpen = false;
            ft8State.claimed = true;
        }
    },

    // EventSource fires `error` on transient drops (browser auto-retries) and on
    // terminal failure; either way frames aren't flowing. The latest data stays
    // on screen — stale beats blank, and the next slot refreshes on reconnect.
    // A TERMINAL error is different (codex 67cc1b96 P1): the browser will not
    // retry, and the one non-200 this stream can meet is the daemon refusing
    // `?mode=` — it is on the other profile now (a restart puts it back on FT8;
    // another claim won while we were down). Repeating the URL cannot recover
    // that; the claim can. So the stream is closed, the claim dropped, and the
    // profile claimed again: a grant reopens the stream, a refusal shows the
    // banner. Two tabs contending for different profiles converge through the
    // busy refusal (the first subscription to land holds the capture).
    onError(terminal: boolean): void {
        ft8State.connected = false;
        if (!terminal || closeFn === null) return;
        closeFn();
        closeFn = null;
        claimAwaitingOpen = false;
        ft8State.claimed = false;
        void startFt8(activeMode);
    },

    onOccupancy(p: OccupancyPayload): void {
        ft8State.slot = p.slot ?? null;
        // Route the snapshot into its parity slot (daemon-provided slot.period) so the
        // even and odd views stay distinct. A period-less payload (shouldn't happen)
        // fills both so it still shows.
        const occ = p.occupied ?? [];
        const sug = p.suggested ?? [];
        const period = p.slot?.period;
        const at = p.slot?.start_utc ?? '';
        if (period === 'even' || period === 'odd') {
            ft8State.occupiedByParity[period] = occ;
            ft8State.suggestedByParity[period] = sug;
            ft8State.occupancySlotByParity[period] = at;
            noteSlotSeen(period, at);
        } else {
            ft8State.occupiedByParity = { even: occ, odd: occ };
            ft8State.suggestedByParity = { even: sug, odd: sug };
            ft8State.occupancySlotByParity = { even: at, odd: at };
        }
        if (p.passband) {
            ft8State.passbandLow = p.passband.low_hz;
            ft8State.passbandHigh = p.passband.high_hz;
        }
        if (p.signal_width_hz > 0) ft8State.signalWidth = p.signal_width_hz;
        // Attribute the snapshot to the band it was MEASURED on, from the dial the
        // daemon read while capturing the slot (dial_mhz). Reading rig.band here
        // instead would label the report with wherever the rig is NOW, which is wrong
        // for every report in flight across a QSY — and unfixable downstream, since a
        // report's publication lags its capture by the decode, so neither its age nor
        // its distance from the last report can show the capture happened after the
        // band change (codex P1 on 0462eb7b and again on f6ea7ce2).
        // No dial reaching us means the daemon has no CAT at all: a CAT-attached
        // daemon SKIPS any slot it cannot place rather than sending it unattributed
        // (internal/ft8 decodeLoop), so this fallback is only ever the audio-only
        // deployment. There it keeps the pre-existing one-slot ambiguity after a
        // manual band change, and that is display-only — FT8 transmit is refused
        // without a writable rig, so a mislabelled panel cannot steer anything.
        const band =
            p.dial_mhz && p.dial_mhz > 0 ? frequencyToBand(p.dial_mhz * 1_000_000) : rig.band;
        // Stamp the band on the parity that actually arrived — never both; see
        // occupancyBandByParity.
        if (period === 'even' || period === 'odd') {
            ft8State.occupancyBandByParity[period] = band;
        } else {
            ft8State.occupancyBandByParity = { even: band, odd: band };
        }
    },

    onDecode(p: DecodeReport): void {
        // Slot heartbeat: ft8-decode fires EVERY slot (the daemon skips
        // ft8-occupancy on our own TX slots), so advance the slot clock here too —
        // before the empty-slot return, so a silent / own-TX slot still ticks.
        if (p.slot) {
            ft8State.slot = p.slot;
            noteSlotSeen(p.slot.period, p.slot.start_utc);
        }

        const lines = p.decodes ?? [];
        if (lines.length === 0) return; // silent slot — nothing to add

        // Attribution guard (review P1, 2026-08-07): rows join the feed only
        // when the dial their slot was CAPTURED on maps to the band this view
        // is on. Publication lags capture by the decode (~0.7–1.6 s), so a
        // pre-QSY slot can arrive AFTER the band-change watcher cleared the
        // feed and would repopulate the new band's view with the old band's
        // stations. The slot heartbeat above already ticked — only the rows
        // are withheld. No stamp (older daemon, no CAT) or no band bookkeeping
        // yet → keep the fail-open display behaviour.
        if (typeof p.dial_mhz === 'number' && p.dial_mhz > 0 && ft8State.lastSeenBand !== '') {
            const reportBand = frequencyToBand(p.dial_mhz * 1e6);
            if (reportBand !== '' && reportBand !== ft8State.lastSeenBand) return;
        }

        const startUtc = p.slot?.start_utc ?? '';
        // Frequency-ascending within the slot so the new block reads like a band.
        const fresh: DecodeEntry[] = [...lines]
            .sort((a, b) => a.freq_hz - b.freq_hz)
            .map((d) => ({
                id: decodeSeq++,
                startUtc,
                freqHz: d.freq_hz,
                dtSec: d.dt_s,
                snr: d.snr,
                text: d.text,
            }));
        // `single` shows only this slot; `accumulate` prepends onto prior slots.
        // Either way cap to the row limit (also a safety bound for a busy slot).
        const next = displayPrefs.feedMode === 'single' ? fresh : [...fresh, ...ft8State.decodes];
        ft8State.decodes = next.slice(0, displayPrefs.historyMax);
    },

    onTx(p: TxPayload): void {
        const wasArmed = ft8State.tx.armed;
        ft8State.tx = {
            armed: p.armed ?? false,
            transmitting: p.transmitting ?? false,
            message: p.message ?? '',
            offsetHz: p.offset_hz ?? 0,
            error: p.error ?? '',
            disarmCause: p.disarm_cause ?? '',
            mode: p.mode ?? '',
        };
        if (p.mode === 'FT8' || p.mode === 'FT4') ft8State.profile = p.mode;
        // Announce a disarm only on an OBSERVED armed→disarmed edge: a replayed
        // frame after a reconnect starts from armed=false and is not a disarm
        // happening now. "operator" is silent (they pressed the button), and so
        // is a missing cause (an older daemon — nothing truthful to say). The
        // session-end suppression mutes only its own teardown's disarm frame:
        // any LATER disarm edge requires an observed armed frame first, and
        // every armed frame clears the staged suppression below — that clear is
        // what makes the suppression one-shot.
        if (wasArmed && !ft8State.tx.armed) {
            const cause = ft8State.tx.disarmCause;
            const suppressed = cause !== '' && cause === suppressDisarmNoticeFor;
            if (!suppressed && cause !== '' && cause !== 'operator') {
                if (ft8State.qso.active) {
                    // A session is (locally) live, so a qso frame is in flight
                    // behind this one — replay order, or a teardown mid-stream.
                    // Hold the notice and let that frame decide.
                    heldDisarmNotice = cause;
                } else {
                    txDisarmedSink?.(cause);
                }
            }
        } else if (ft8State.tx.armed) {
            suppressDisarmNoticeFor = '';
            heldDisarmNotice = '';
        }
        matchArmWatch(p); // F-04: a pending arm request confirms only on THIS frame's evidence
    },

    // BASELINE DEBT 2026-07-31 (complexity 32) — dispatch over the FT8 QSO status
    // payload; one arm per session state the daemon can publish.
    // eslint-disable-next-line complexity
    onQso(p: QsoPayload, archiveId: string | null): void {
        // Remember every station the sequencer has actually engaged this session.
        // `session.qsos` cannot answer "did we just work them?" in time: the daemon
        // publishes the terminal idle BEFORE its enrich+submit goroutine runs, so
        // there is a window (up to the 30 s submit timeout) where a contact is over
        // on the air but absent from the session list — and on the single-rung type-4
        // path the operator can re-click well inside it (codex 0f08d2b2 P1). The
        // ft8-logged event that feeds session.qsos is also one-shot and not replayed,
        // so a missed event or a fresh tab never learns it at all.
        const engaged = (p.their_call ?? '').trim();
        // Band comes from the SESSION-PINNED dial the daemon reports, never from live
        // rig state: the two are independent streams, so a band change mid-contact —
        // or a skew between them — would file a 20 m contact under 40 m, or under
        // both, and persistence would make that survive a reload (codex 18008c10 P1).
        // No dial (older daemon) → record nothing rather than guess wrong.
        const mhz = p.dial_freq_mhz ?? 0;
        if (engaged !== '' && mhz > 0) {
            const band = frequencyToBand(Math.round(mhz * 1_000_000));
            if (band !== '') {
                // Filed under the archive this frame's connection named — never
                // under the page's archive by default (ADR 0094 update).
                fileUnderArchive(archiveId, 'ft8 engagement', () => {
                    const before = engagedThisSession.size;
                    engagedThisSession.add(engagedKey(engaged, band));
                    if (engagedThisSession.size !== before) saveEngaged();
                });
            }
        }
        // A session ending with a reason is announced BEFORE the state is replaced:
        // the terminal frame carries no callsign, so the station we were working has
        // to come from the state we are about to overwrite.
        const endReason = (p.end_reason ?? '').trim();
        if (endReason !== '' && p.active !== true && ft8State.qso.active) {
            sessionEndedSink?.(endReason, ft8State.qso.theirCall);
            // The guard that ended this session also disarms TX. One knob turn
            // deserves one notice, whichever frame lands first: stage a one-shot
            // suppression for the disarm frame that FOLLOWS (live order), and
            // drop a notice held from a disarm frame that PRECEDED (replay
            // order) — this frame is the explanation either way.
            suppressDisarmNoticeFor = endReason;
            if (heldDisarmNotice === endReason) {
                heldDisarmNotice = '';
            } else if (heldDisarmNotice !== '') {
                // A different cause than this session end: the tx and qso replay
                // caches are independent, so this is a SECOND event from the same
                // outage (re-arm, then another safety disarm) — say both, in
                // event order (the held disarm postdates the session end).
                const cause = heldDisarmNotice;
                heldDisarmNotice = '';
                txDisarmedSink?.(cause);
            }
        } else if (heldDisarmNotice !== '') {
            // The frame the hold was waiting on explains nothing (no reason —
            // an abandon or a completed contact), so the disarm speaks for
            // itself after all.
            const cause = heldDisarmNotice;
            heldDisarmNotice = '';
            txDisarmedSink?.(cause);
        }
        ft8State.qso = {
            active: p.active ?? false,
            role: p.role ?? '',
            theirCall: p.their_call ?? '',
            theirGrid: p.their_grid ?? '',
            state: p.state ?? '',
            nextMessage: p.next_message ?? '',
            cqMessage: strField(p.cq_message),
            repeats: p.repeats ?? 0,
            skipArmed: p.skip_armed ?? false,
            nextArmed: p.next_armed ?? false,
            autoWorkArmed: p.auto_work_armed ?? false,
            maxRepeats: p.max_repeats ?? 0,
            ourReport: p.our_report ?? '',
            theirReport: p.their_report ?? '',
            theirPeriod: p.their_period ?? '',
            fd: p.fd ?? false,
            type4: p.type4 ?? false,
            ourClass: p.our_class ?? '',
            ourSection: p.our_section ?? '',
            theirClass: p.their_class ?? '',
            theirSection: p.their_section ?? '',
            answerMode: p.answer_mode ?? '',
            answerers: p.answerers ?? [],
            queue: p.queue ?? [],
            drainPaused: p.drain_paused ?? false,
            held: heldFromWire(p.held, p.run_id),
        };
    },

    onLogged(p: LoggedPayload, archiveId: string | null): void {
        if (loggedSink) loggedSink(p, archiveId);
    },

    // RX level meter (audioLevel.svelte) — a pure hand-off: classification,
    // staleness and presentation all live there and in AudioLevelCard.
    onAudioLevel(p: AudioLevelPayload): void {
        audioLevelReceive(p);
    },
};

/*
    View-scoped lifecycle. The transport opener is injected (setFt8Transport) so
    this module never imports lib/api — startFt8() opens via it and keeps the
    close fn; stopFt8() closes and clears the volatile per-session state.
*/
type Opener = (handlers: Ft8EventHandlers, mode?: string) => () => void;
let opener: Opener | null = null;
let closeFn: (() => void) | null = null;

export function setFt8Transport(fn: Opener): void {
    opener = fn;
}

/*
    Profile claim (ADR 0080). The claimer is injected like the transport; the
    view claims its profile BEFORE the stream opens because a native EventSource
    cannot surface a refusal code. A refusal becomes ft8State.claimRefusal (the
    banner) and, when the daemon gave a retry hint, a re-claim on that timer; a
    stop in the meantime cancels both. `startGen` guards the async gap: a stop
    that lands while a claim is in flight must not be followed by an open.
*/
export type FtProfileName = 'ft8' | 'ft4';
export type ClaimResult =
    | { kind: 'ok'; mode: string }
    | { kind: 'refused'; code: string; message: string; retryAfterMs: number }
    | { kind: 'validation' | 'server'; code: string; message: string }
    | { kind: 'aborted' | 'network'; message: string };
type Claimer = (mode: FtProfileName) => Promise<ClaimResult>;
let claimer: Claimer | null = null;
let startGen = 0;
let reclaimTimer: ReturnType<typeof setTimeout> | null = null;
// A stream was just opened on a claim; its first open event establishes the claim.
let claimAwaitingOpen = false;
// The profile the view last asked for — what a terminal stream error re-claims.
let activeMode: FtProfileName = 'ft8';

// A plain change between FT8 and FT4 must not show a warning (operator, 2026-11-24: "If
// the User is simply switching between FT4 and FT8 or visa versa - then this warning
// should not be there. Only if either mode has been 'TX Enabled' should this then be
// seen", and "If time is needed, this time is available while the slots are first
// decoded"). On a change the view closes its own stream and claims the other mode at
// once. The daemon refuses a claim while a stream of the other mode is still counted
// (ClaimProfile, internal/ft8/profile_claim.go), and from the desktop app it hears the
// claim before the close: in smd.log of 2026-11-24 the close is logged 1 to 2 ms after
// each of three refused claims, where the 12 changes timed from a browser tab had it 2
// to 5 ms before the claim. That refusal names no time to retry, because the capture's
// linger has not begun.
//
// So a busy refusal with no time to retry is claimed again without a banner: up to
// QUIET_RECLAIMS more claims, QUIET_RECLAIM_STEP_MS apart (about three seconds, well
// inside the 7.5 s of an FT4 slot in which the view has nothing to show anyway). A mode
// still busy after that is held by another client, and the banner says so. Any other
// reason (TX enabled, a contact, a transmission) is shown at once, quiet claim or not.
// The two numbers are chosen, not measured limits: the operator's to change.
export const QUIET_RECLAIM_STEP_MS = 250;
export const QUIET_RECLAIMS = 12;
let quietReclaimsLeft = 0;

export function setFt8Claimer(fn: Claimer | null): void {
    claimer = fn;
}

function clearReclaim(): void {
    if (reclaimTimer !== null) {
        clearTimeout(reclaimTimer);
        reclaimTimer = null;
    }
    disarmRecovery();
}

// A claim that failed because the daemon could not be reached is retried on
// the two signals the reviving transport uses for a dead stream
// (sse-reviving.ts): the window coming back online, and the tab becoming
// visible — only while visible, for the same reason (a hidden FT tab must not
// re-grab the capture in the background). No schedule: this restores the
// recovery the stream had before a terminal error closed its wrapper, and
// adds none (codex aa31b612 P2). One-shot: the re-claim re-arms it if it
// fails the same way again.
let recoveryOff: (() => void) | null = null;
function armRecovery(mode: FtProfileName): void {
    disarmRecovery();
    const fire = (): void => {
        if (document.visibilityState !== 'visible') return;
        disarmRecovery();
        void reclaimFt8(mode);
    };
    document.addEventListener('visibilitychange', fire);
    window.addEventListener('online', fire);
    recoveryOff = () => {
        document.removeEventListener('visibilitychange', fire);
        window.removeEventListener('online', fire);
    };
}
function disarmRecovery(): void {
    recoveryOff?.();
    recoveryOff = null;
}

/** Open the FT stream for a profile (idempotent). Called on FT-view mount with
 *  the router's mode. No-op until the transport is injected (main.ts) or if
 *  already open. With a claimer injected the profile is claimed first; without
 *  one (tests, older wiring) the stream opens directly on the FT8 profile. */
export async function startFt8(mode: FtProfileName = 'ft8'): Promise<void> {
    if (closeFn !== null || opener === null) return;
    quietReclaimsLeft = QUIET_RECLAIMS; // a fresh start; a quiet re-claim does not renew it
    return claimThenOpen(mode);
}

/** One claim, and the stream on its grant. startFt8 is the entry; the quiet re-claim
 *  comes back here so that it spends the allowance instead of renewing it. */
async function claimThenOpen(mode: FtProfileName): Promise<void> {
    if (closeFn !== null || opener === null) return;
    activeMode = mode;
    const gen = ++startGen;
    if (claimer === null) {
        // No claim seam wired (tests, older wiring): the stream opens directly and
        // the FT8 profile stands once it opens.
        claimAwaitingOpen = true; // before the opener: a transport may open synchronously
        closeFn = opener(ft8Link);
        return;
    }
    const result = await claimer(mode);
    if (gen !== startGen || closeFn !== null) return; // stopped (or re-started) meanwhile
    if (result.kind === 'ok' && result.mode === mode.toUpperCase()) {
        ft8State.claimRefusal = null;
        ft8State.profile = result.mode === 'FT4' ? 'FT4' : 'FT8';
        claimAwaitingOpen = true; // established by this stream's first open, not here
        closeFn = opener(ft8Link, mode);
        return;
    }
    noteClaimFailure(result, mode, gen);
}

/** A claim that did not grant `mode`: record the refusal for the banner and
 *  arrange the retry it deserves — the daemon's hint on a timer, the recovery
 *  signals for a transport failure, the quiet re-claims for a busy refusal that
 *  names no time (no banner while they last), and nothing for a contradiction or
 *  any other hint-less refusal (the operator acts: a stop path, Try again, or
 *  leaving the view). */
function noteClaimFailure(result: ClaimResult, mode: FtProfileName, gen: number): void {
    if (result.kind === 'ok') {
        // A 200 naming another profile is a contradiction, not a grant: opening
        // ?mode= on it would be exactly the EventSource error loop the claim
        // exists to prevent. Refused, no retry — the operator acts.
        ft8State.claimRefusal = {
            code: 'ft8_claim_malformed',
            message: `Station Manager reported ${result.mode || 'no profile'} for a ${mode.toUpperCase()} claim.`,
            retryAt: 0,
            transport: false,
        };
        return;
    }
    const message = result.message || 'The profile could not be claimed.';
    let code: string = result.kind;
    if (result.kind === 'refused' || result.kind === 'validation' || result.kind === 'server')
        code = result.code;
    const retryMs = result.kind === 'refused' ? result.retryAfterMs : 0;
    if (code === 'ft8_profile_busy' && retryMs <= 0 && quietReclaimsLeft > 0) {
        // No banner: see QUIET_RECLAIMS. The same generation guard as the hinted
        // re-claim below, so a stop or another start ends it.
        quietReclaimsLeft--;
        clearReclaim();
        // A banner still up from an earlier refusal (a hinted "TX enabled", say) is no
        // longer the daemon's reason: left showing, its stop button would act on a
        // refusal that has been replaced (the clean-room review of 3c517e28).
        ft8State.claimRefusal = null;
        reclaimTimer = setTimeout(() => {
            reclaimTimer = null;
            if (gen !== startGen) return;
            startGen--; // let the retry take the same generation slot
            void claimThenOpen(mode);
        }, QUIET_RECLAIM_STEP_MS);
        return;
    }
    const transport = result.kind === 'network' || result.kind === 'server';
    ft8State.claimRefusal = {
        code,
        message,
        retryAt: retryMs > 0 ? Date.now() + retryMs : 0,
        transport,
    };
    clearReclaim();
    if (transport) armRecovery(mode);
    if (retryMs > 0) {
        reclaimTimer = setTimeout(() => {
            reclaimTimer = null;
            if (gen !== startGen) return;
            startGen--; // let the retry take the same generation slot
            void startFt8(mode);
        }, retryMs);
    }
}

/** Re-claim now — after the operator acted on a refusal (disarmed the other
 *  profile's TX, abandoned its session) rather than waiting for the hint. */
export function reclaimFt8(mode: FtProfileName): Promise<void> {
    clearReclaim();
    ft8State.claimRefusal = null;
    return startFt8(mode);
}

/** Close the FT8 stream + clear volatile state (idempotent). Called on FT8-view
 *  destroy — this is what lets the daemon release the capture device. */
export function stopFt8(): void {
    startGen++; // a claim in flight must not open after this
    clearReclaim();
    claimAwaitingOpen = false;
    ft8State.claimRefusal = null;
    ft8State.claimed = false;
    if (closeFn !== null) {
        closeFn();
        closeFn = null;
    }
    // Forget per-session data so re-entering the view starts clean, not flashing
    // stale occupancy/decodes from a previous visit. The daemon is authoritative
    // for tx/qso and the hub replays them on the next connect.
    ft8State.connected = false;
    ft8State.slot = null;
    ft8State.occupiedByParity = { even: null, odd: null };
    ft8State.suggestedByParity = { even: null, odd: null };
    ft8State.occupancyBandByParity = { even: '', odd: '' };
    ft8State.occupancySlotByParity = { even: '', odd: '' };
    ft8State.slotSeenByParity = { even: '', odd: '' };
    ft8State.decodes = [];
    // Keep selectedOffset across a re-open — it's an operator pick, not stream data;
    // clearing it would silently drop the chosen TX channel on a view toggle.
    ft8State.tx = emptyTxStatus();
    ft8State.qso = emptyQsoStatus();
}

/** Test seam — restore module singletons between cases. */
export function resetFt8ForTests(): void {
    admissionGate = null;
    // A fresh tab starts with no engaged stations; clearing here (rather than only
    // via the dedicated reset) keeps the set from leaking across tests.
    resetFt8EngagedThisSession();
    opener = null;
    closeFn = null;
    claimer = null;
    startGen++;
    clearReclaim();
    claimAwaitingOpen = false;
    activeMode = 'ft8';
    quietReclaimsLeft = 0;
    ft8State.claimRefusal = null;
    ft8State.claimed = false;
    ft8State.connected = false;
    ft8State.profile = 'FT8';
    ft8State.cqCustom = false;
    ft8State.cqModifier = '';
    storageRemove(CQ_MODIFIER_KEY);
    loggedSink = null;
    sessionEndedSink = null;
    txDisarmedSink = null;
    suppressDisarmNoticeFor = '';
    heldDisarmNotice = '';
    txActions = null;
    armWatch?.cancelGrace?.(); // settle a pending grace so no timer leaks across cases
    armWatch = null;
    operatorCall = '';
    myGrid = '';
    displayPrefs = {
        feedMode: 'accumulate',
        historyMax: 100,
        cqToTop: false,
        hideHashedCalls: false,
    };
    ft8State.connected = false;
    ft8State.slot = null;
    ft8State.occupiedByParity = { even: null, odd: null };
    ft8State.suggestedByParity = { even: null, odd: null };
    ft8State.occupancyBandByParity = { even: '', odd: '' };
    ft8State.occupancySlotByParity = { even: '', odd: '' };
    ft8State.slotSeenByParity = { even: '', odd: '' };
    ft8State.occupancyParity = 'even';
    ft8State.decodes = [];
    ft8State.bandFilter = '';
    ft8State.selectedOffset = null;
    saveSelectedOffset(null);
    ft8State.txParity = 'next';
    ft8State.answerMode = 'operator_pick';
    ft8State.occupancyView = 'spectrum';
    ft8State.tx = emptyTxStatus();
    ft8State.qso = emptyQsoStatus();
    ft8State.lastSeenBand = '';
}
