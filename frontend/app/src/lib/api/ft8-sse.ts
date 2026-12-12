// EventSource transport for GET /v1/ft8/events — the FT8 subsystem's SSE stream.
// Transport only: parses each named event's JSON and hands the wire payload to
// injected handlers (ADR 0045 — the ft8 state module owns the transitions and
// never imports this layer). Mirrors lib/api/rig-sse.ts.
//
// Lifecycle is VIEW-SCOPED, unlike the rig stream (which opens once at boot):
// the daemon acquires the audio-capture device on the FIRST /v1/ft8/events
// subscriber and releases it after the LAST leaves, so the FT8 view opens this
// on mount and calls the returned close fn on destroy — the daemon only holds
// the microphone while the operator is actually looking at FT8. The browser
// owns SSE auto-reconnect on transient drops; openReviving recreates a DEAD
// stream on return-to-visible or on the window 'online' event. Note the
// stakes here: this stream dying starts the daemon's 5 s capture linger and
// then disarms TX, so a network bounce longer than the linger still ends a
// run — the revive brings the SURFACE back, it cannot un-ring that bell.

/** One occupied audio-frequency range. Mirrors internal/ft8.Band (snake_case wire). */
import { openReviving } from './sse-reviving';
import {
    decodeFrame,
    makeSseWarn,
    isPlainObject,
    isArrayOf,
    optNum,
    optStr,
    optBool,
} from './sse-decode';

export interface Ft8Band {
    low_hz: number;
    high_hz: number;
    source?: string; // "decode" | "energy" | "both"
    level?: number; // 0..1 relative energy
}

/** Mirrors internal/ft8.SlotRef. */
export interface Ft8SlotRef {
    start_utc: string; // RFC3339 UTC
    period: string; // "even" | "odd"
}

/** ft8-occupancy — internal/ft8.OccupancyReport (one per RX slot; decision data,
 *  not a spectrogram; replayed to a late subscriber). */
export interface OccupancyPayload {
    slot: Ft8SlotRef;
    passband: Ft8Band;
    /** Rig dial frequency (MHz) the slot was captured on; absent when the daemon
     *  had no CAT to read it from. This is what makes the snapshot attributable to
     *  a band on its own — see ft8.svelte.ts onOccupancy. */
    dial_mhz?: number;
    signal_width_hz: number;
    occupied: Ft8Band[] | null;
    suggested: number[] | null;
}

/** One decoded message on the wire. Mirrors internal/ft8.DecodeLine. */
export interface DecodeLine {
    text: string;
    freq_hz: number;
    dt_s: number;
    snr: number;
}

/** ft8-decode — internal/ft8.DecodeReport (fires EVERY slot, incl. our own TX
 *  slots with a null decode list, so it's the slot heartbeat). */
export interface DecodeReport {
    slot: Ft8SlotRef;
    decodes: DecodeLine[] | null;
    /** The rig dial this slot's audio was CAPTURED on (MHz), absent when
     *  unknown. Attribute these decodes to a band from THIS, never from live
     *  rig state: publication lags capture by the decode, so a QSY in that gap
     *  otherwise files stations heard on band A as band B (review P1,
     *  2026-08-07; same rule as the occupancy report's dial_mhz). */
    dial_mhz?: number;
}

/** ft8-tx — internal/ft8.TxState (arm/transmit + in-flight message; hub-cached
 *  so a reconnect replays current arm state). `error` is an i18n code. */
export interface TxPayload {
    armed?: boolean;
    transmitting?: boolean;
    message?: string;
    offset_hz?: number;
    error?: string;
    /** Stable code for the disarm this frame reports (internal/ft8 disarm*
     *  constants: operator | unattended | cat_lost | shutdown | band_change |
     *  dial_moved). "" while armed, and absent from daemons predating it. */
    disarm_cause?: string;
    /** The active profile ("FT8" | "FT4", ADR 0080) on every frame, replay included. */
    mode?: string;
}

/** ft8-qso `held` — internal/ft8.HeldRepeat. */
export interface HeldRepeatPayload {
    call: string;
    grid?: string;
    snr: number;
    band: string;
    mode: string;
    submode?: string;
    /** Stable code; `worked_before` today. */
    reason: string;
    /** The hold's identity (W-0029 part 9): an Ignore names it, with the frame's run_id. */
    hold_id: number;
}

/** ft8-qso — internal/ft8.QsoStatus (the active manual-sequencer contact;
 *  hub-cached so a reconnect replays it). */
export interface QsoPayload {
    active?: boolean;
    role?: string;
    their_call?: string;
    their_grid?: string;
    state?: string;
    next_message?: string;
    /** The run's CQ text as transmitted (caller frames, both phases — W-0011). */
    cq_message?: string;
    repeats?: number;
    max_repeats?: number;
    skip_armed?: boolean;
    /** Pending Call-CQ Next: park this answerer at the next slot evaluation. */
    next_armed?: boolean;
    /** An auto-work-callers run is live (ADR 0059): the next station to call us is
     *  worked with no operator action. Carried on IDLE frames too — that is the
     *  state the operator cannot otherwise see, since an armed run between contacts
     *  looks exactly like a finished one. */
    auto_work_armed?: boolean;
    our_report?: string;
    their_report?: string;
    their_period?: string;
    /** Rig dial PINNED to the session at start (MHz) — the frequency the contact will
     *  be logged on. Use this, not live rig state, to attribute a contact to a band:
     *  the rig and FT8 status are independent streams. */
    dial_freq_mhz?: number;
    /** Why a session ended, when the operator did not cause it (carried only on the
     *  terminal active:false frame; absent for an abandon or a completed contact).
     *  A stable code — `dial_moved` | `dial_unknown` — rendered by the client. */
    end_reason?: string;
    fd?: boolean;
    /** Reduced type-4 (nonstandard/compound call) session — bare-calls→RR73→73,
     *  no grid/report rungs (ADR 0048). */
    type4?: boolean;
    our_class?: string;
    our_section?: string;
    their_class?: string;
    their_section?: string;
    /** The Call-CQ run's answerer-selection mode (caller frames only) — lets a
     *  client tell an operator_pick run from an auto one before any answerer
     *  arrives. The mode itself is config.json-only (ft8.tx.caller_answer_mode). */
    answer_mode?: string;
    /** operator_pick candidate list (ADR 0065): stations currently answering our
     *  CQ that the run can actually work, oldest first. Pop one via
     *  POST /v1/ft8/cq/pick; grid/offset/dial stay daemon-side. */
    answerers?: { call: string; snr: number }[];
    /** The pick run's BAGGED stations (ADR 0067), in bag order — the operator's
     *  explicit choices, auto-worked by the drain. */
    queue?: { call: string; snr: number }[];
    /** Stop paused the drain (queue kept); Resume continues (ADR 0067). */
    drain_paused?: boolean;
    /** A station the run is HOLDING instead of answering — already worked on this
     *  band and ADIF mode/submode (operator ruling 2026-09-13, W-0019). The
     *  operator answers anyway (cq/pick with this call) or Ignores it
     *  (cq/hold/ignore, naming this hold and run_id; W-0029 part 9). */
    held?: HeldRepeatPayload;
    /** The live run's identity, on every frame of a live run. */
    run_id?: string;
}

/** ft8-logged — internal/ft8.LoggedQso (a completed exchange the daemon stored).
 *  NOT replay-cached (re-delivery would dup a session row); dedup on uuid. */
export interface LoggedPayload {
    uuid?: string;
    callsign?: string;
    freq_hz?: number;
    band?: string;
    rst_sent?: string;
    rst_rcvd?: string;
    /** ADIF pair the contact was filed under: FT8, or MFSK/FT4 for an FT4 exchange (ADR 0080). */
    mode?: string;
    submode?: string;
    time_on?: string;
    qso_date?: string;
    gridsquare?: string;
    country?: string;
    name?: string;
}

/** Mirrors internal/ft8.AudioLevel — one 250 ms RX capture measurement
 *  window (~4 Hz while capture is live; nothing at all without capture). */
export interface AudioLevelPayload {
    peak_dbfs: number;
    rms_dbfs: number;
}

export interface Ft8EventHandlers {
    onOpen: () => void;
    /** Not carrying frames. `terminal` is true when the browser has given the
     *  stream up (readyState CLOSED — a non-200 answer such as the daemon
     *  refusing `?mode=`), false on a transient drop it retries itself. */
    onError: (terminal: boolean) => void;
    onOccupancy: (p: OccupancyPayload) => void;
    onDecode: (p: DecodeReport) => void;
    onTx: (p: TxPayload) => void;
    /** `archiveId` is the archive the frame's connection named in its identity
     *  frame — null when that connection has named none (yet, or validly): an
     *  untagged frame must not be filed under any archive (ADR 0094 update). */
    onQso: (p: QsoPayload, archiveId: string | null) => void;
    onLogged: (p: LoggedPayload, archiveId: string | null) => void;
    onAudioLevel: (p: AudioLevelPayload) => void;
}

// Per-event validators (F-03, ADR 0077). They validate the complete LOAD-BEARING structure —
// nested slot/passband/dial, array-ness AND element shapes, and the safety/control scalars —
// so a wrong-shape frame is dropped, leaving the last known good state, and no consumer throws
// while spreading a non-array. Pure display strings are not checked (over-validating them would
// drop frames needlessly); a frame carrying unknown extra fields is still accepted.
const isCallSnr = (v: unknown): v is { call: string; snr: number } =>
    isPlainObject(v) && typeof v.call === 'string' && typeof v.snr === 'number';
function isBand(v: unknown): v is Ft8Band {
    return (
        isPlainObject(v) &&
        typeof v.low_hz === 'number' &&
        typeof v.high_hz === 'number' &&
        optStr(v.source) &&
        optNum(v.level)
    );
}
const isSlot = (v: unknown): v is Ft8SlotRef =>
    isPlainObject(v) &&
    typeof v.start_utc === 'string' &&
    (v.period === 'even' || v.period === 'odd');
function isDecodeLine(v: unknown): v is DecodeLine {
    return (
        isPlainObject(v) &&
        typeof v.text === 'string' &&
        typeof v.freq_hz === 'number' &&
        typeof v.dt_s === 'number' &&
        typeof v.snr === 'number'
    );
}
function isOccupancy(v: unknown): v is OccupancyPayload {
    return (
        isPlainObject(v) &&
        isSlot(v.slot) &&
        isBand(v.passband) &&
        optNum(v.dial_mhz) &&
        typeof v.signal_width_hz === 'number' &&
        (v.occupied === null || isArrayOf(v.occupied, isBand)) &&
        (v.suggested === null || isArrayOf(v.suggested, (x): x is number => typeof x === 'number'))
    );
}
function isDecodeReport(v: unknown): v is DecodeReport {
    return (
        isPlainObject(v) &&
        isSlot(v.slot) &&
        optNum(v.dial_mhz) &&
        (v.decodes === null || isArrayOf(v.decodes, isDecodeLine))
    );
}
function isTx(v: unknown): v is TxPayload {
    // armed and transmitting are the TX safety state; the daemon always sends them (no
    // omitempty), so require them — a frame that omits them ({}) must NOT dispatch, or the
    // consumer's `?? false` would silently clear a live arm/transmit into disarmed/idle.
    return (
        isPlainObject(v) &&
        typeof v.armed === 'boolean' &&
        typeof v.transmitting === 'boolean' &&
        optNum(v.offset_hz) &&
        optStr(v.message) &&
        optStr(v.error) &&
        // mode now drives the slot clock (ADR 0080): absent is fine (an older
        // daemon), anything but the two profile names is a malformed frame.
        (v.mode === undefined || v.mode === 'FT8' || v.mode === 'FT4') &&
        optStr(v.disarm_cause)
    );
}
// Grouped by guard so isQso stays a flat conjunction (the many fields are a list, not branching
// logic). Every string field is CONSUMED by the ft8 state module — their_call and end_reason via
// .trim(), which THROWS on a non-string — so each present one must be a string.
const QSO_BOOL_FIELDS = [
    'skip_armed',
    'next_armed',
    'auto_work_armed',
    'drain_paused',
    'fd',
    'type4',
] as const;
const QSO_NUM_FIELDS = ['repeats', 'max_repeats', 'dial_freq_mhz'] as const;
// held is an object; its call is consumed via .trim() in the panel, so it must be a
// string when present (the numeric/optional members are rendered with defaults). Its
// hold_id is what an Ignore names, with the frame's run_id (W-0029 part 9). A hold
// stands only in a live run and is named by a positive whole number (codex-334): a
// frame that shows any other hold shows one no Ignore can reach.
function isHeld(v: unknown, runId: unknown): boolean {
    return (
        v === undefined ||
        (isPlainObject(v) &&
            typeof v.call === 'string' &&
            typeof v.reason === 'string' &&
            Number.isInteger(v.hold_id) &&
            (v.hold_id as number) > 0 &&
            typeof runId === 'string' &&
            runId !== '')
    );
}
const QSO_STR_FIELDS = [
    'role',
    'their_call',
    'their_grid',
    'state',
    'next_message',
    'cq_message',
    'our_report',
    'their_report',
    'their_period',
    'our_class',
    'our_section',
    'their_class',
    'their_section',
    'answer_mode',
    'end_reason',
    'run_id',
] as const;
function isQso(v: unknown): v is QsoPayload {
    // active is the session gate; the daemon always sends it (no omitempty), so require it — a
    // frame that omits it must NOT dispatch, or the consumer's `?? false` would clear a live
    // session to idle.
    return (
        isPlainObject(v) &&
        typeof v.active === 'boolean' &&
        QSO_BOOL_FIELDS.every((k) => optBool(v[k])) &&
        QSO_NUM_FIELDS.every((k) => optNum(v[k])) &&
        QSO_STR_FIELDS.every((k) => optStr(v[k])) &&
        (v.answerers === undefined || isArrayOf(v.answerers, isCallSnr)) &&
        (v.queue === undefined || isArrayOf(v.queue, isCallSnr)) &&
        isHeld(v.held, v.run_id)
    );
}
function isLogged(v: unknown): v is LoggedPayload {
    // Success boundary: a non-empty uuid AND a usable callsign are required, or the frame is
    // dropped — a malformed logged event must never create a phantom session row. Whitespace-
    // only values are not usable (a blank uuid can't dedup, a blank call can't key a row).
    return (
        isPlainObject(v) &&
        typeof v.uuid === 'string' &&
        v.uuid.trim() !== '' &&
        typeof v.callsign === 'string' &&
        v.callsign.trim() !== '' &&
        optNum(v.freq_hz) &&
        optStr(v.band) &&
        optStr(v.mode) &&
        optStr(v.submode) &&
        optStr(v.time_on) &&
        optStr(v.qso_date)
    );
}
const isAudioLevel = (v: unknown): v is AudioLevelPayload =>
    isPlainObject(v) && typeof v.peak_dbfs === 'number' && typeof v.rms_dbfs === 'number';

// The identity frame's archive: a canonical UUIDv7, or nothing at all.
const ARCHIVE_UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
function identityArchive(data: string): string | null {
    try {
        const v: unknown = JSON.parse(data);
        if (!isPlainObject(v) || typeof v.archive_id !== 'string') return null;
        return ARCHIVE_UUID.test(v.archive_id) ? v.archive_id : null;
    } catch {
        return null;
    }
}

const SSE_URL = '/v1/ft8/events';
// EventSource.CLOSED, spelled out: the constant lives on the constructor and a
// stubbed EventSource need not carry it (same as sse-reviving.ts).
const CLOSED = 2;

/**
 * Open the FT8 event stream and wire the handlers. Returns a close function;
 * calling it tears the EventSource down (the daemon then releases the capture
 * device once the last subscriber is gone). Idempotent from the caller's side —
 * each call opens one source and hands back its own closer.
 */
export function openFt8Events(handlers: Ft8EventHandlers, mode?: string): () => void {
    // One throttled warn per subscription (survives openReviving's internal revives; a fresh
    // openFt8Events after close resets it — F-03, ADR 0077).
    const warn = makeSseWarn('ft8-sse');
    // `mode` names the profile the view claimed (ADR 0080): the daemon refuses a
    // mismatch before it counts as a subscriber — the belt and braces behind the
    // claim, never the explanation (an EventSource sees only an error here).
    const url = mode ? `${SSE_URL}?mode=${encodeURIComponent(mode)}` : SSE_URL;
    return openReviving(url, (src) => {
        // The archive THIS connection named (identity frame, ft8/identity.go).
        // Cleared on every open — the browser's own reconnects included: a new
        // connection, possibly to a daemon serving another archive, must name its
        // own. (No frame arrives between a drop and the next open.)
        let archiveId: string | null = null;
        src.addEventListener('open', () => {
            archiveId = null;
            handlers.onOpen();
        });
        // CLOSED at the error means the browser will not retry (ADR 0080: the
        // daemon answered the subscription with a refusal); CONNECTING means it will.
        src.addEventListener('error', () => handlers.onError(src.readyState === CLOSED));
        src.addEventListener('identity', (ev: MessageEvent<string>) => {
            archiveId = identityArchive(ev.data);
            if (archiveId === null) warn('identity', 'no valid archive_id; frames stay untagged');
        });

        src.addEventListener('ft8-occupancy', (ev: MessageEvent<string>) => {
            const p = decodeFrame(ev.data, 'ft8-occupancy', isOccupancy, warn);
            if (p !== null) handlers.onOccupancy(p);
        });
        src.addEventListener('ft8-decode', (ev: MessageEvent<string>) => {
            const p = decodeFrame(ev.data, 'ft8-decode', isDecodeReport, warn);
            if (p !== null) handlers.onDecode(p);
        });
        src.addEventListener('ft8-tx', (ev: MessageEvent<string>) => {
            const p = decodeFrame(ev.data, 'ft8-tx', isTx, warn);
            if (p !== null) handlers.onTx(p);
        });
        src.addEventListener('ft8-qso', (ev: MessageEvent<string>) => {
            const p = decodeFrame(ev.data, 'ft8-qso', isQso, warn);
            if (p !== null) handlers.onQso(p, archiveId);
        });
        src.addEventListener('ft8-logged', (ev: MessageEvent<string>) => {
            const p = decodeFrame(ev.data, 'ft8-logged', isLogged, warn);
            if (p !== null) handlers.onLogged(p, archiveId);
        });
        src.addEventListener('ft8-audio-level', (ev: MessageEvent<string>) => {
            const p = decodeFrame(ev.data, 'ft8-audio-level', isAudioLevel, warn);
            if (p !== null) handlers.onAudioLevel(p);
        });
    });
}
