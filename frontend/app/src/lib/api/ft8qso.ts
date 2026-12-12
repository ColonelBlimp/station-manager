/*
    Thin daemon-side wrapper for the FT8 manual-sequencer endpoints (ADR 0031
    step e3; ADR 0033 caller side):
      - POST /v1/ft8/qso/start    {their_call, their_grid, slot_utc, offset_hz, operating_freq_mhz}
      - POST /v1/ft8/qso/work     {their_call, their_grid, their_snr, slot_utc, offset_hz, operating_freq_mhz}
      - POST /v1/ft8/cq/start     {offset_hz, operating_freq_mhz}
      - POST /v1/ft8/qso/abandon  (drops any session)

    qso/start begins answering a CQ; qso/work begins working a station calling us;
    cq/start begins calling CQ and working the stations that answer. Either way the
    daemon auto-advances the CQ→73 ladder and confirms progress out-of-band via
    `ft8-qso` SSE events. Our own callsign/grid are resolved server-side from the
    station config, not sent here. All return 202 with no body on success. Errors
    carry the daemon's {code, message} envelope — e.g. `ft8_tx_not_armed` /
    `ft8_qso_in_progress` (409), `ft8_no_offset` / `no_station_callsign` (400),
    `db_unavailable` (503). Mirrors lib/api/ft8tx.ts.

    `no_station_callsign` and `db_unavailable` are deliberately DIFFERENT outcomes
    and must stay that way in any wording: the first means the operator has not set
    their callsign and can fix it in Settings, the second means the daemon cannot
    read its logbook datastore and Settings is the wrong place to send them. They
    were one 400 until 2026-08-01 (api audit finding A7).

    The operating-freq convention matters: the logged QSO frequency IS the rig dial
    frequency (FT8 places the signal at dial + audio-offset, but logs the dial), so
    the SPA passes operating_freq_mhz; offset_hz is audio placement only, never
    folded into the logged FREQ.
*/

import { isPlainObject, readJsonBody, safeFetch } from './_helpers';
import { boundDefault, liveFetch } from './archive-guard';

export type Ft8QsoOutcome =
    | { kind: 'ok' }
    | { kind: 'validation'; code: string; message: string }
    | { kind: 'server'; code: string; message: string }
    | { kind: 'aborted'; message: string }
    | { kind: 'network'; message: string };

interface DaemonError {
    code: string;
    message: string;
    op?: string;
}

// `guarded` routes admit or initiate transmission, so they name the proven
// archive and the bound default logbook (ADR 0097 §4) and are held back without
// either. Stop and reduce controls pass false: a stale tab must always be able
// to stop.
async function postFt8Qso(
    path: string,
    body: unknown,
    guarded: boolean,
    signal?: AbortSignal
): Promise<Ft8QsoOutcome> {
    const init: RequestInit = {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
        signal,
    };
    const fetched = guarded
        ? await liveFetch(path, init, boundDefault())
        : await safeFetch(path, init);
    if (!fetched.ok) {
        return { kind: fetched.kind, message: fetched.message };
    }
    const { response } = fetched;
    if (response.ok) {
        return { kind: 'ok' };
    }
    return refusalOf(response);
}

/** A daemon refusal as an outcome: its code and message, server-side for a 5xx. */
async function refusalOf(response: Response): Promise<Exclude<Ft8QsoOutcome, { kind: 'ok' }>> {
    const errBody = await readJsonBody(response);
    const err = isPlainObject(errBody) ? (errBody as unknown as DaemonError) : null;
    const code = err?.code ?? 'unknown_error';
    const message = err?.message ?? `HTTP ${response.status}`;
    return response.status >= 500
        ? { kind: 'server', code, message }
        : { kind: 'validation', code, message };
}

/** The hold an Ignore names (W-0029 part 9): the run and the hold, and the held
 *  station's call, band, mode and submode, as the ft8-qso frame carried them. */
export interface Ft8HoldName {
    runId: string;
    holdId: number;
    call: string;
    band: string;
    mode: string;
    submode: string;
}

/** What the daemon answered an Ignore: what it did, or why it did nothing. */
export type Ft8IgnoreOutcome =
    | { kind: 'ok'; outcome: 'bypassed' | 'declined'; call: string }
    | Exclude<Ft8QsoOutcome, { kind: 'ok' }>;

/** Ignore a repeat hold (W-0029 part 9; ADR 0100 §7). The daemon decides from the
 *  open session: `declined` — the session holds a contact with the station, ignored
 *  for the rest of the run; `bypassed` — it does not, and the station is answered
 *  directly if it calls again. A hold that is no longer the one standing is 409
 *  `ft8_hold_stale`, and nothing changes. The hold's end comes back by push. */
export async function ignoreFt8Hold(
    h: Ft8HoldName,
    signal?: AbortSignal
): Promise<Ft8IgnoreOutcome> {
    const fetched = await liveFetch(
        '/v1/ft8/cq/hold/ignore',
        {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                run_id: h.runId,
                hold_id: h.holdId,
                call: h.call,
                band: h.band,
                mode: h.mode,
                submode: h.submode,
            }),
            signal,
        },
        boundDefault()
    );
    if (!fetched.ok) {
        return { kind: fetched.kind, message: fetched.message };
    }
    const { response } = fetched;
    if (!response.ok) {
        return refusalOf(response);
    }
    const body = await readJsonBody(response);
    if (
        isPlainObject(body) &&
        (body.outcome === 'bypassed' || body.outcome === 'declined') &&
        typeof body.call === 'string'
    ) {
        return { kind: 'ok', outcome: body.outcome, call: body.call };
    }
    return {
        kind: 'server',
        code: 'unreadable_answer',
        message: 'The daemon answered the Ignore in a form this page cannot read.',
    };
}

/** Start answering a CQ. slotUtc is the RFC3339 start of the slot the CQ was heard
 *  in (it fixes the worked station's parity); offsetHz is the picked TX audio offset;
 *  operatingFreqMHz is the rig dial frequency. A 'fd' mode answers a CQ FD with the
 *  operator's Field Day class+section (daemon config) — theirSnr is our SNR of the CQ,
 *  logged as RST_SENT since FD exchanges no report. A 'type4' mode answers a
 *  NONSTANDARD/compound-call CQ with the reduced bare-calls→RR73→73 ladder (ADR 0048),
 *  also logging theirSnr as RST_SENT (no report on the wire). Omit for a standard answer. */
/** The exchange an answer uses, from what the operator acted on. The addressee of a heard
 *  line comes first: it is a standard answer and excludes the other two. Kept here, and
 *  tested, because the app's entry file only passes it through. */
export function ft8AnswerExchange(a: {
    addressee?: boolean;
    type4?: boolean;
    fd: boolean;
}): 'standard' | 'fd' | 'type4' | 'addressee' {
    return a.addressee ? 'addressee' : a.type4 ? 'type4' : a.fd ? 'fd' : 'standard';
}

export function startFt8Qso(
    theirCall: string,
    theirGrid: string,
    slotUtc: string,
    offsetHz: number,
    operatingFreqMHz: number,
    mode: 'standard' | 'fd' | 'type4' | 'addressee' = 'standard',
    theirSnr?: number,
    allowDuplicate?: boolean,
    answerMode = '',
    signal?: AbortSignal
): Promise<Ft8QsoOutcome> {
    return postFt8Qso(
        '/v1/ft8/qso/start',
        {
            their_call: theirCall,
            // 'addressee' calls the station a heard line was ADDRESSED TO (2026-11-17):
            // slot_utc stays the slot that line was heard in, so the daemon judges its age
            // and listens in the opposite slots; and no grid goes, because the line's grid
            // is its sender's.
            their_grid: mode === 'addressee' ? '' : theirGrid,
            ...(mode === 'addressee' ? { addressee: true } : {}),
            slot_utc: slotUtc,
            offset_hz: offsetHz,
            operating_freq_mhz: operatingFreqMHz,
            // 'fd' and 'type4' both carry the measured SNR (logged RST_SENT); 'standard'
            // derives its report from the exchange, so it sends neither.
            ...(mode === 'fd' || mode === 'type4' ? { mode, their_snr: theirSnr ?? 0 } : {}),
            ...(allowDuplicate ? { allow_duplicate: true } : {}),
            // The session's answer mode (ADR 0067): it ALONE decides whether a
            // run follows this start and how it selects.
            ...(answerMode ? { answer_mode: answerMode } : {}),
        },
        true,
        signal
    );
}

/** Start working a station that is calling us (ADR 0033 "work a caller"): a
 *  directed-at-me decode the operator clicked. theirCall/theirGrid come from that
 *  decode (`<myCall> <theirCall> <grid>`); theirSnr is our SNR of it — the report we
 *  send back (RST_SENT). slotUtc fixes the caller's parity; offsetHz is the TX offset;
 *  operatingFreqMHz is the rig dial frequency. An fd exchange routes to the FD work
 *  path with the caller's class+section (ours from daemon config). */
export function startFt8WorkCaller(
    theirCall: string,
    theirGrid: string,
    theirSnr: number,
    slotUtc: string,
    offsetHz: number,
    operatingFreqMHz: number,
    fd?: { class: string; section: string },
    allowDuplicate?: boolean,
    answerMode = '',
    signal?: AbortSignal
): Promise<Ft8QsoOutcome> {
    return postFt8Qso(
        '/v1/ft8/qso/work',
        {
            their_call: theirCall,
            their_grid: theirGrid,
            their_snr: theirSnr,
            slot_utc: slotUtc,
            offset_hz: offsetHz,
            operating_freq_mhz: operatingFreqMHz,
            ...(fd ? { mode: 'fd', their_class: fd.class, their_section: fd.section } : {}),
            ...(allowDuplicate ? { allow_duplicate: true } : {}),
            ...(answerMode ? { answer_mode: answerMode } : {}),
        },
        true,
        signal
    );
}

/** Start calling CQ (ADR 0033): the daemon calls CQ on offsetHz and works the
 *  stations that answer, one at a time, until abandoned. txParity picks the CQ slot
 *  parity (WSJT-X "Tx even/1st"); 'next' fires on the next slot (the daemon default).
 *  Our callsign/grid resolve server-side. operatingFreqMHz is the rig dial frequency.
 *  cqModifier is the optional CQ token between CQ and our call ("AF" → "CQ AF …",
 *  W-0011); empty = the standard CQ. */
export function startFt8Cq(
    offsetHz: number,
    operatingFreqMHz: number,
    txParity: 'next' | 'even' | 'odd' = 'next',
    answerMode = '',
    cqModifier = '',
    signal?: AbortSignal
): Promise<Ft8QsoOutcome> {
    return postFt8Qso(
        '/v1/ft8/cq/start',
        {
            offset_hz: offsetHz,
            operating_freq_mhz: operatingFreqMHz,
            ...(txParity === 'next' ? {} : { tx_parity: txParity }),
            // The SESSION's answerer-selection mode (ADR 0066) — the run obeys
            // this, not config. Empty = let the daemon apply the config default.
            ...(answerMode ? { answer_mode: answerMode } : {}),
            ...(cqModifier ? { cq_modifier: cqModifier } : {}),
        },
        true,
        signal
    );
}

/** Abandon any active sequenced session — answer-a-CQ, work-a-caller, or Call-CQ. */
export function abandonFt8Qso(signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    return postFt8Qso('/v1/ft8/qso/abandon', {}, false, signal);
}

/** Bag a listed pick-run caller into the queue (ADR 0067). */
export function bagFt8Answerer(call: string, signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    return postFt8Qso('/v1/ft8/cq/bag', { call }, true, signal);
}

/** Return a bagged station to the listed set (ADR 0067). */
export function unbagFt8Answerer(call: string, signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    return postFt8Qso('/v1/ft8/cq/unbag', { call }, false, signal);
}

/** Continue a paused pick-queue drain (ADR 0067 — the drawer's Resume). */
export function resumeFt8Drain(signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    return postFt8Qso('/v1/ft8/cq/resume', {}, true, signal);
}

/** Stop the auto-work run WITHOUT ending any active contact (ADR 0065) — the
 *  Auto-work pill's click action. Idempotent daemon-side; the cleared state rides
 *  the ft8-qso SSE. */
export function stopFt8AutoWork(signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    return postFt8Qso('/v1/ft8/autowork/stop', {}, false, signal);
}

/** Commit a listed answerer into an operator_pick Call-CQ run (ADR 0065): the run's
 *  next slot evaluation transmits our report to that station instead of the CQ. The
 *  candidate list rides the ft8-qso SSE (answerers); the commit comes back by push
 *  (the frame the pop publishes). Distinct refusals: 409 no pick run / 404 not
 *  listed (the station left) / 409 contact in flight (finish or Next first). */
export function pickFt8CqAnswerer(call: string, signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    return postFt8Qso('/v1/ft8/cq/pick', { call }, true, signal);
}

/** Short-circuit the repeat cap on a stuck Call-CQ contact: park this answerer at
 *  the next slot evaluation, then work another live answerer or resume calling CQ.
 *  The run CONTINUES — ending it is abandon's job. Not the same control as skip:
 *  skip fires on a SILENT cycle, this one on a station that keeps transmitting the
 *  same rung and never advances. Pending state rides ft8-qso as next_armed. */
export function nextFt8Answerer(signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    return postFt8Qso('/v1/ft8/qso/next', {}, true, signal);
}

/** Arm/disarm skip-if-silent on the active session (the deferred Next,
 *  daemon-side): armed, a silent cycle ends the session INSTEAD of keying the
 *  repeat — no RF at a station the operator decided to drop. The armed state
 *  comes back via the ft8-qso SSE (skip_armed). */
export function skipFt8Qso(armed: boolean, signal?: AbortSignal): Promise<Ft8QsoOutcome> {
    // Skip-on only withholds RF; skip-off re-permits a repeat transmission.
    return postFt8Qso('/v1/ft8/qso/skip', { armed }, !armed, signal);
}
