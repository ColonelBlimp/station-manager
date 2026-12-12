import { mount } from 'svelte';
import App from './App.svelte';
import { enrich, prefs, setEnricher, setMyGrid } from './lib/operate/enrich.svelte';
import { setHistory } from './lib/operate/worked.svelte';
import {
    setEntryGate,
    setSerialAllocator,
    setSubmit,
    setSubmitGate,
} from './lib/operate/qso.svelte';
import { setContestDupeCheck } from './lib/operate/contestDupe.svelte';
import { setContestHistoryLoader } from './lib/operate/contestHistory.svelte';
import { fetchContestCompletions } from './lib/api/contest-history';
import { allocateContestSerial } from './lib/api/contest-serial';
import {
    refreshSessionRows,
    sessionContactStored,
    sessionControlStands,
    sessionMayHaveChanged,
    sessionStateDrawn,
    sessionStateQuestions,
    sessionStreamLost,
    sessionStreamReopened,
    setSessionPorts,
} from './lib/operate/session.svelte';
import { fileFt8Logged } from './lib/operate/ft8Logged';
import { setMailer } from './lib/operate/mailer.svelte';
import {
    rig,
    catLink,
    setModeMappings,
    setRigCaps,
    setTuneSender,
    setCommandSender,
    setOperatingBands,
    setFt8Frequencies,
    setFt4Frequencies,
    setFt8Mode,
    setTuneGate,
} from './lib/operate/rig.svelte';
import { openRigEvents } from './lib/api/rig-sse';
import {
    loadBuildIdentity,
    noteStreamError,
    noteStreamReopen,
} from './lib/ui/buildIdentity.svelte';
import { openFt8Events } from './lib/api/ft8-sse';
import { claimFt8Profile } from './lib/api/ft8claim';
import { openLogEvents } from './lib/api/log-events';
import {
    setFt8Transport,
    setFt8OperatorCall,
    setFt8MyGrid,
    setFt8TxActions,
    setFt8SessionDefaults,
    setFt8LoggedSink,
    setFt8SessionEndedSink,
    setFt8TxDisarmedSink,
    setFt8DisplayPrefs,
    type Ft8TxResult,
    setFt8Claimer,
    setFt8AdmissionGate,
} from './lib/operate/ft8.svelte';
import { setStationInfo, setLogbookCount } from './lib/operate/station.svelte';
import { setMapStation } from './lib/map/mapStation.svelte';
import {
    loadArchives,
    archiveEntryLock,
    archiveSwitchGate,
    bootArchiveScoped,
    verifyAfterRigReconnect,
    verifyArchiveGeneration,
} from './lib/config/archives.svelte';
import {
    bootDefaultChange,
    defaultChangeGate,
    recheckDefaultChange,
} from './lib/config/defaultChange.svelte';
import { setFt8AudioWindow } from './lib/operate/audioLevel.svelte';
import { setTxDriveConfig, onRigMeters } from './lib/operate/txDrive.svelte';
import { setFt8Enricher, setFt8Dupe } from './lib/operate/ft8Enrich.svelte';
import { fetchContestDupe } from './lib/api/contest-dupe';
import { armFt8Tx } from './lib/api/ft8tx';
import {
    ft8AnswerExchange,
    startFt8Qso,
    startFt8WorkCaller,
    startFt8Cq,
    abandonFt8Qso,
    stopFt8AutoWork,
    bagFt8Answerer,
    unbagFt8Answerer,
    resumeFt8Drain,
    skipFt8Qso,
    nextFt8Answerer,
    pickFt8CqAnswerer,
    ignoreFt8Hold,
    type Ft8QsoOutcome,
} from './lib/api/ft8qso';
import { toasts } from './lib/ui/toasts.svelte';
import { setup, setSetupSave } from './lib/setup.svelte';
import {
    readSessionStateToItsEnd,
    recoveryContactDeleted,
    recoveryContactStored,
    recoveryStreamLost,
    recoveryStreamOpened,
    sendSessionControl,
    sessionArchiveProven,
    setRecoveryPorts,
} from './lib/recovery.svelte';
import { fileUnderArchive } from './lib/operate/archiveStores.svelte';
import {
    answerOperatingSession,
    fetchClosedSessions,
    fetchOperatingSession,
    fetchSessionMembers,
} from './lib/api/operating-session';
import {
    continueContactDeleted,
    continueStateDrawn,
    continueStreamReopened,
    setContinuePorts,
} from './lib/operate/continueList.svelte';
import { archiveSendable, boundArchive } from './lib/api/archive-guard';
import { setStationSaved } from './lib/config/station.svelte';
import { setFt8PrefsSaved } from './lib/config/ft8.svelte';
import { router, setModeChangeHook, setFtEnabled } from './lib/router.svelte';
import {
    onOperatingModeChange,
    setRestoreOnModeSwitch,
    noteRigReport,
} from './lib/operate/modeRestore.svelte';
import { completeSetup } from './lib/api/setup';
import { sendRigTune } from './lib/api/rig-tune';
import { sendRigCommand } from './lib/api/rig-command';
import {
    apiEnrich,
    apiHistory,
    normalizeFt8ArmSend,
    normalizeRigSend,
    fetchStationContext,
    fetchLogbookCount,
    type StationContext,
} from './lib/api/seams';
import { submitQso } from './lib/api/qso';
import { setBoundDefault } from './lib/api/archive-guard';
import { formatAdifRecord } from './lib/utils/adif';
import { resolveModeAndSubmode } from './lib/utils/mode';
import { isValidMaidenhead } from './lib/validators/maidenhead';
import { parseFrequency } from './lib/validators/frequency';
import { pathInfo } from './lib/utils/bearing';
import './styles/app.css';

// Backend seams (ADR 0045: coupling is injected here, never imported by
// components). Enrichment, worked-before history, station context, QSO submit
// and the rig SSE are all LIVE against the daemon — no stub surface remains.
setEnricher(apiEnrich);
setHistory(apiHistory);

// FT8 SSE transport (ADR 0045: the ft8 state module never imports lib/api). The
// FT8 view opens/closes it view-scoped via startFt8/stopFt8 — this only injects
// the opener.
setFt8Transport(openFt8Events);
setFt8Claimer(claimFt8Profile); // the view claims its profile before it subscribes (ADR 0080)

// FT8 TX action seam (ADR 0029/0030/0031/0033) — the first RF path from this SPA.
// The daemon owns arming + the guaranteed stop + the CQ→73 sequencing; the SPA
// sends only intent. Confirm-by-push: TX / QSO progress arrives over the ft8-tx /
// ft8-qso SSE, never these responses. The ARM seam (F-04) normalises its outcome
// via lib/api/seams normalizeFt8ArmSend (tested there) to the transport shape
// ft8.svelte's watch reconciles; the sequencer ops still adapt to the
// {ok,message} their callers expect.
const toTxResult = (o: Ft8QsoOutcome): Ft8TxResult =>
    o.kind === 'ok' ? { ok: true, message: '' } : { ok: false, message: o.message };
setFt8TxActions({
    arm: async (armed) => normalizeFt8ArmSend(await armFt8Tx(armed)),
    callCq: (offsetHz, opFreqMHz, parity, answerMode, cqModifier) =>
        startFt8Cq(offsetHz, opFreqMHz, parity, answerMode, cqModifier).then(toTxResult),
    answerCq: (a) =>
        startFt8Qso(
            a.theirCall,
            a.theirGrid,
            a.slotUtc,
            a.offsetHz,
            a.opFreqMHz,
            ft8AnswerExchange(a),
            a.theirSnr,
            a.allowDuplicate,
            a.answerMode
        ).then(toTxResult),
    workCaller: (a) =>
        startFt8WorkCaller(
            a.theirCall,
            a.theirGrid,
            a.theirSnr,
            a.slotUtc,
            a.offsetHz,
            a.opFreqMHz,
            a.fd,
            a.allowDuplicate,
            a.answerMode
        ).then(toTxResult),
    abandon: () => abandonFt8Qso().then(toTxResult),
    skip: (armed) => skipFt8Qso(armed).then(toTxResult),
    next: () => nextFt8Answerer().then(toTxResult),
    stopAutoWork: () => stopFt8AutoWork().then(toTxResult),
    bagAnswerer: (call) => bagFt8Answerer(call).then(toTxResult),
    unbagAnswerer: (call) => unbagFt8Answerer(call).then(toTxResult),
    resumeDrain: () => resumeFt8Drain().then(toTxResult),
    pickAnswerer: (call) => pickFt8CqAnswerer(call).then(toTxResult),
    ignoreHold: (h) =>
        ignoreFt8Hold(h).then((o) =>
            o.kind === 'ok'
                ? { ok: true, outcome: o.outcome, call: o.call }
                : {
                      ok: false,
                      stale: o.kind === 'validation' && o.code === 'ft8_hold_stale',
                      message: o.message,
                  }
        ),
});

// Session-ended sink (ft8-qso, terminal frame with a reason): the daemon ends a
// session when it can no longer confirm the rig is on the session's frequency. That
// is a deliberate safety stop, but on air it presented as the ladder simply
// vanishing — indistinguishable from a hang, and the first read of a WORKING guard
// was "moving the dial does not stop TX" (dogfood 2026-07-27). Say it out loud.
//
// Wording is the SPA's, from the daemon's stable code (ADR 0010). Unknown codes
// fall through to a generic line rather than showing the raw code, so an older SPA
// against a newer daemon still says something true.
const SESSION_END_TEXT: Record<string, string> = {
    dial_moved: 'the rig moved off the session frequency',
    dial_unknown: "the rig's frequency could not be confirmed",
    // The operator asked to move; saying the rig drifted would be a small lie, and
    // the notice is only worth having if it is true.
    band_change: 'you changed frequency, so SM stopped transmitting first',
    // Not frequency faults — the rig could not be KEYED. Kept distinct because the
    // operator's next action differs: re-arm, versus give up on that station.
    tx_not_armed: 'transmit was no longer armed, so the exchange could not continue',
    tx_bad_message: 'the next message could not be encoded for that station',
};

setFt8SessionEndedSink((reason, theirCall) => {
    // The fallback must stay CAUSE-AGNOSTIC. It used to say the frequency could not
    // be verified, which was safe only while every code was frequency-related; the
    // 2026-08-04 tx_* codes made that fallback state a specific and false cause for
    // anything it did not recognise — worst on the TX path, where the operator acts
    // on what it says.
    const why = SESSION_END_TEXT[reason] ?? 'SM could not safely continue the exchange';
    const who = theirCall !== '' ? ` with ${theirCall}` : '';
    // Says the PENDING message was blocked, not that the session sent nothing: the
    // guard usually fires partway through an exchange, after earlier rungs have
    // already gone out on the air. Claiming "nothing was transmitted" would be
    // false about that prior activity, and the point of this notice is to be
    // trustworthy about what did and did not reach the air (codex P2 on f1a8836d).
    toasts.warn(`FT8 session ended${who} — ${why}. The pending message was not sent.`);
});

// TX-disarmed sink (ft8-tx, disarm_cause): the arm-only sibling of the notice
// above. The morning it exists for: a 200 Hz dial nudge with NO session active
// disarmed TX, and the only visible change was the armed chip flipping — the
// cause lived in smd.log alone (dogfood 2026-08-07). The sink already filters
// out the operator's own disarm and the same-teardown duplicate of a session-end
// notice, so everything arriving here deserves to be said.
const TX_DISARM_TEXT: Record<string, string> = {
    dial_moved: 'the rig moved off the frequency TX was armed on',
    // The operator turned the knob; the notice is that TX dropped, not why they moved.
    band_change: 'you changed frequency',
    cat_lost: 'the rig connection was lost',
    // Only ever seen by a still-open second tab — the linger fires when the last
    // FT8 view closes, which is what it is telling that tab about.
    unattended: 'the FT8 view was closed past its grace period',
    shutdown: 'the daemon is stopping',
};

setFt8TxDisarmedSink((cause) => {
    // Cause-agnostic fallback, same rule as SESSION_END_TEXT's: an unknown code
    // from a newer daemon must not be dressed up as a specific false cause.
    const why = TX_DISARM_TEXT[cause] ?? 'SM could not keep transmit armed';
    toasts.warn(`FT8 TX disarmed — ${why}.`);
});

// Completed-FT8-QSO sink (ft8-logged SSE): filed by fileFt8Logged under the
// archive the frame's connection named (row, worked mark, toast); the header count
// is this shell's.
setFt8LoggedSink((p, archiveId) => {
    fileFt8Logged(p, archiveId);
    refreshLogbookCount(); // header "(n)" ticks up on each logged FT8 QSO
});

// Band Activity flag enricher (ADR 0045) — the same /v1/enrich/callsign lookup
// the logging card uses; fail-soft (a miss leaves the row undecorated). The
// worked-before dupe seam is wired below, where the default logbook id is known.
setFt8Enricher(apiEnrich);

// Station facts a submit needs (grid / callsigns / default logbook) plus the
// bridge facts the rig seam needs, fetched once at boot. Zero-values on
// failure: the submit sink refuses with a clear message instead of posting
// against the wrong logbook, and the rig surface stays fully manual.
const ctx: StationContext = {
    configOk: false,
    setupComplete: false,
    myGrid: '',
    stationCallsign: '',
    operator: '',
    logbookId: 0,
    logbookUuid: '',
    catEnabled: false,
    ft8Running: false,
    modeMappings: {},
    ops: [],
    tune: false,
    rigModes: [],
    operatingBands: [],
    mailerEnabled: false,
    mailerDefaultRecipient: '',
    ft8FeedMode: 'accumulate',
    ft8HistoryMax: 100,
    ft8CqToTop: false,
    ft8HideHashed: false,
    ft8Frequencies: {},
    ft4Frequencies: {},
    ft8Mode: '',
    ft8CallerAnswerMode: 'operator_pick',
    ft8AudioLowDbfs: -60,
    ft8AudioHighDbfs: -10,
    ft8AlcAmber: 30,
    ft8MeterPollIntervalMs: 250,
    mapBandColors: {},
    restoreRigOnModeSwitch: true,
    logbookName: '',
    rigName: '',
};

// Live logbook QSO count for the header "(n)" readout. Fire-and-forget: seeded
// once config resolves and re-fetched after every logged QSO (FT8 + Phone/CW),
// so the count ticks up as stations are worked. Closes over ctx for the current
// default-logbook id; fail-soft (a blip leaves the last good count on screen).
// Hoisted so the ft8-logged sink registered above can call it.
function refreshLogbookCount(): void {
    if (ctx.logbookId < 1) return;
    void fetchLogbookCount(ctx.logbookId).then((n) => {
        if (n !== null) setLogbookCount(n);
    });
}

// Worked-before dupe seam (/v1/contest-dupe), closing over ctx so it reads the
// resolved default-logbook id at lookup time. No logbook → unknown (skip).
setFt8Dupe((call, band, mode, submode) => {
    if (ctx.logbookId < 1) return Promise.resolve(null);
    return fetchContestDupe({ logbook: ctx.logbookId, call, band, mode, submode })
        .then((o) => (o.kind === 'ok' ? o.duplicate : null))
        .catch(() => null);
});

// Guard: applyStationContext can run more than once (boot, then again after
// first-run setup completes) — the rig event stream must not double-open.
let rigEventsOpen = false;

// The station-identity setters keyed on operator / grid / station callsign —
// the SINGLE place both the full boot-context apply and a Settings save go
// through, so the two can't drift (review round 4 #1: a hand-rolled save-path
// update missed setMyGrid, desyncing the displayed bearing from the logged one).
function applyStationIdentity(operator: string, grid: string, stationCallsign: string): void {
    ctx.operator = operator;
    ctx.myGrid = grid;
    ctx.stationCallsign = stationCallsign;
    setMyGrid(grid); // enrichment bearing/distance display ('' hides the row)
    setFt8OperatorCall(stationCallsign); // Band Activity "calling us" flags
    setFt8MyGrid(grid); // Band Activity per-CQ bearing origin
}

function applyStationContext(c: StationContext): void {
    Object.assign(ctx, c);
    // The established context owns the default (ADR 0097 §4): FT8 asserts it,
    // and the submit pair is read from ctx alongside it. Set here and only
    // here — first-run setup establishes it, a reconnect never refreshes it.
    setBoundDefault(c.logbookUuid || null);
    // FT8/FT4 not served ⇒ no FT links and no FT view; set before the shell first
    // renders (setup.status leaves 'loading' after this). An unreached config says nothing.
    if (c.configOk) setFtEnabled(c.ft8Running);
    // The operator's "CAT enabled" intent gates the stream (shipping rule):
    // when false the SPA stays manual and never opens it. Config is fetched
    // once at boot, so no enable/disable tracking here — this SPA's config
    // surface will re-wire that when it lands. The page unload closes the
    // EventSource; the browser owns transient reconnects.
    setModeMappings(c.modeMappings);
    // Bridge capabilities gate the rig-control surfaces (Tune button, and the
    // VFO/band/freq/mode ops in later slices). Set unconditionally: they're
    // valid whether or not the rig is CURRENTLY connected — a supported-but-
    // offline rig shows its Tune button disabled, not absent.
    setRigCaps({ ops: c.ops, tune: c.tune, rigModes: c.rigModes });
    // Operator's configured bands drive the band selector (+ later FT8 buttons
    // and the keyboard band-jump). Empty → the module's HF..6m default.
    setOperatingBands(c.operatingBands);
    // Per-band FT8 watering-hole freqs → the FT8 rig card's band buttons jump to the
    // configured dial freq (set_freq) instead of the rig's band-stack freq.
    setFt8Frequencies(c.ft8Frequencies);
    setFt4Frequencies(c.ft4Frequencies); // FT4's own table (ADR 0080), read through the mode
    // …and the rig's own FT8 mode literal, which those same band buttons assert
    // alongside the dial move. A Phone/CW band pick gets its mode for free from
    // the rig's band-stack recall (set_band); FT8 uses set_freq, which triggers
    // no recall, so without this the rig stays in whatever mode it was in.
    setFt8Mode(c.ft8Mode);
    // RX audio-level window (ft8.audio, served resolved) — the level meter's
    // good/low/high classification bounds, calibratable in config.json.
    setFt8AudioWindow(c.ft8AudioLowDbfs, c.ft8AudioHighDbfs);
    // Session-knob defaults (ADR 0066): config seeds the Answer selector and
    // the one-shot Auto-work toggle; the session owns both from here on.
    setFt8SessionDefaults(c.ft8CallerAnswerMode);
    // TX-drive (ALC) chip: the amber floor (the ONLY threshold — red folded
    // into amber 2026-08-08) + the meter-poll cadence its staleness window
    // derives from (ADR 0064).
    setTxDriveConfig({
        amber: c.ft8AlcAmber,
        intervalMs: c.ft8MeterPollIntervalMs,
    });
    // Whether a Phone/CW ↔ FT8 switch returns a CAT-live rig to that mode's last
    // frequency and mode. Opt-out only: the default is ON.
    setRestoreOnModeSwitch(c.restoreRigOnModeSwitch);
    // Tune-carrier write seam: normalise the rich rig-tune outcome to the
    // transport shape toggleTune reconciles (F-04 confirm-by-push). The daemon
    // owns keying + the guaranteed stop; the SPA sends only intent. A fired
    // timeout is AMBIGUOUS (reconcile via the tune-state SSE); an HTTP status is
    // a definite answer; a non-timeout network error is neither a refusal nor
    // proven done.
    setTuneSender(async (active) => normalizeRigSend(await sendRigTune(active)));
    // Rig command write seam — normalise to the same transport shape the tune
    // seam produces (F-04 confirm-by-push); the watched commands reconcile a fired
    // timeout against the rig-state SSE, the contract-only ops resolve it to
    // unknown at once.
    setCommandSender(async (op, value) => normalizeRigSend(await sendRigCommand(op, value)));
    setMailer(c.mailerEnabled, c.mailerDefaultRecipient);
    // Always-visible station identity in the header: which logbook this session
    // writes to and which rig is configured (both config, not CAT — visible before
    // the rig connects).
    setStationInfo({ logbookName: c.logbookName, rigName: c.rigName });
    // The Map draws with this configuration and reads it no more (codex-303).
    setMapStation({ configOk: c.configOk, grid: c.myGrid, bandColors: c.mapBandColors });
    // Seed the header's live logbook count now that the default-logbook id is known.
    // Not on the Map: it has no header to count in, and it reads only what it
    // shows (W-0029 part 7, criterion D).
    if (router.view !== 'map') refreshLogbookCount();
    // Station identity (operator / grid / callsign) → the setters shared with the
    // Settings save path, applied via the one helper so they can't drift.
    applyStationIdentity(c.operator, c.myGrid, c.stationCallsign);
    // FT8 Band Activity display prefs (config ft8.display): feed_mode drives the
    // decode-feed roll (accumulate vs single-slot) in the state module; cq_to_top
    // + history_max shape the Band Activity render. Injected once at boot — this
    // SPA fetches config once (no live reload yet).
    setFt8DisplayPrefs({
        feedMode: c.ft8FeedMode,
        historyMax: c.ft8HistoryMax,
        cqToTop: c.ft8CqToTop,
        hideHashedCalls: c.ft8HideHashed,
    });
    // Not on the Map: the full-window map renders no header chip, Rig panel or
    // alarm banner, so the rig stream there would hold a connection for nothing
    // (dogfood 2026-09-11/13; operator ruling 2026-09-14, W-0012). A Map page
    // boots on /map and never routes elsewhere without a reload. Since W-0029
    // part 7 that holds in a first run too: the Map shows no setup card and so
    // no way into Settings, and follows setup finished in the main window (the
    // operator's ruling of 2026-11-28, codex-303; it said so before only once
    // setup was complete, 7126ab64 review P2). Build identity
    // (W-0004 AC3) rides the rig stream by ratified placement; the Map is the
    // no-CAT case for it (review P3).
    const settledMapTab = router.view === 'map';
    if (c.catEnabled && !rigEventsOpen && !settledMapTab) {
        rigEventsOpen = true;
        // rig-meters routes to the TX-drive store here (ADR 0045: coupling in
        // main.ts); everything else is catLink's. The rig-state interpose feeds
        // modeRestore's boot-into-FT8 capture (A26) — wired here because
        // modeRestore may not import the router (it takes the mode as an
        // argument) and rig.svelte may not import modeRestore (cycle).
        openRigEvents({
            ...catLink,
            // Build identity re-fetches once per reconnection transition (W-0004 AC3):
            // the rig stream is the shell's transport, so its drop→reopen is where a
            // post-restart daemon (possibly a new build) is picked up without a reload.
            onOpen: () => {
                catLink.onOpen();
                noteStreamReopen();
                void verifyAfterRigReconnect(); // which archive now? rebind or gate
            },
            onTransportError: () => {
                catLink.onTransportError();
                noteStreamError();
            },
            onRigState: (p) => {
                catLink.onRigState(p);
                noteRigReport(router.mode);
            },
            onRigMeters: (p) => onRigMeters(p, Date.now()),
        });
    }
}

// Operating-state restore across a Phone/CW ↔ FT8 switch. Installed once, at
// boot rather than in applyStationContext — that runs again after first-run
// setup, and re-installing a single-slot hook there would be a no-op at best.
// The restore is fire-and-forget: it commands the rig and the confirming push
// arrives over the CAT stream, so nothing here waits on it.
setModeChangeHook((from, to) => void onOperatingModeChange(from, to));

// Build identity for the Sidebar footer + tab title — always-on /v1/version, fetched
// once at boot independently of station context (W-0004 AC1). Fire-and-forget: an
// outage settles to an honest unavailable state and never blocks the shell.
void loadBuildIdentity();
// Fail closed across an archive switch (ADR 0071): a QSO submit and every FT8
// TX-starting intent are refused while a switch is in flight or unresolved.
// A Set as default request and its restart gate the same way (W-0024 slice 5):
// the reload that follows discards this tab's live state.
const operateGate = (): string | null => archiveSwitchGate() ?? defaultChangeGate();
setSubmitGate(operateGate);
// Contest serials are counted in the logbook the Phone form logs to: the
// established station context's default (W-0023 weekend slice).
// The contest dupe warning asks about this logbook and contest occurrence; a
// failed check shows nothing (null), never a false alarm.
setContestDupeCheck(async (call, band, contestId, start) => {
    if (ctx.logbookId < 1) return null;
    const out = await fetchContestDupe({
        logbook: ctx.logbookId,
        call,
        band,
        contest: contestId,
        start,
    });
    return out.kind === 'ok' ? out.duplicate : null;
});
// The header's contest timers read the occurrence's contacts from this logbook.
setContestHistoryLoader((contestId, start) =>
    ctx.logbookId < 1
        ? Promise.resolve(null)
        : fetchContestCompletions(ctx.logbookId, contestId, start)
);
setSerialAllocator(async (contestId, start, draftKey) => {
    if (ctx.logbookId < 1) return { ok: false, message: 'daemon config unavailable' };
    const out = await allocateContestSerial(ctx.logbookId, contestId, start, draftKey);
    return out.kind === 'ok'
        ? { ok: true, serial: out.serial }
        : { ok: false, message: out.message };
});
setFt8AdmissionGate(operateGate);
setTuneGate(operateGate);
// Phone / CW entry is locked while the switch's reload is pending (ADR 0087, item 7).
setEntryGate(() => archiveEntryLock() ?? defaultChangeGate());

// The archive-scoped boot reads — the station context (default logbook id, name,
// count) and the archive catalogue for the header selector — run inside the
// identity bracket (ADR 0071): the daemon's identity is read before and after,
// so the archive this tab records is provably the one these stores were built
// against; every reconnect of the always-on stream compares against it and
// reloads (or gates) when the daemon serves another archive.
void bootArchiveScoped(
    async () => {
        // The default change's status is read beside the context, inside the
        // bracket (ADR 0097 §4): live work stays locked until it settles, and a
        // status arriving first is still compared with this context's default.
        const context = fetchStationContext();
        const [c] = await Promise.all([
            context,
            // The catalogue fills the header's selector; the Map has none (D).
            router.view === 'map' ? Promise.resolve(true) : loadArchives(),
            bootDefaultChange(context.then((ctx) => (ctx.configOk ? ctx.logbookUuid : null))),
        ]);
        applyStationContext(c);
        // First-run gate: only a REACHED config saying setup_complete=false shows
        // setup — a daemon outage falls through to the fail-soft shell instead of
        // greeting a configured operator with the welcome card.
        setup.status = c.configOk && !c.setupComplete ? 'needed' : 'complete';
        return c;
    },
    // The context's default must be the one the daemon names; an unreached
    // config holds no opinion.
    (c) => (c.configOk ? c.logbookUuid : null)
).then(() => void sessionArchiveProven()); // the gate opens only for the archive now proven: see below

// First-run save (injected per ADR 0045 — the setup module never imports
// lib/api): PUT the callsign, then re-fetch + re-wire the station context so
// the freshly-seeded default logbook (id, name, count) is live with no reload.
setSetupSave(async (callsign) => {
    const out = await completeSetup(callsign);
    if (out.kind !== 'ok') return { ok: false, message: out.message };
    applyStationContext(await fetchStationContext());
    // A first run has no default until this save: re-read the change's status
    // so a boot read that could not be answered does not keep live work locked.
    void recheckDefaultChange();
    return { ok: true, message: '' };
});

// Settings → Station save: push the just-saved identity into the shared station
// context so a changed operator/grid is live app-wide (Band Activity flags,
// bearings, QSO OPERATOR/MY_GRIDSQUARE) without a reload. A Station-identity
// save changes ONLY logging_station — the logbook binding is fixed (callsign is
// read-only) — so we surgically update the context's identity fields from the
// values just saved, rather than re-fetching. No GET means no refresh-failure
// window: the context can never wipe to empty (round 2 #1) nor keep stale
// operator/grid that would be logged onto subsequent QSOs (round 3 #1).
setStationSaved((station) => {
    applyStationIdentity(
        station.operator ?? '',
        station.my_gridsquare ?? '',
        station.station_callsign || ctx.stationCallsign
    );
});

// Settings → FT8 save: push the just-saved Band Activity display prefs into the
// running FT8 view, so a changed feed mode / row cap / CQ-float / hide-hashed
// takes effect at once. Without this they are read only at boot (see the
// setFt8DisplayPrefs call in applyStationContext) and a save would look like it
// had done nothing until a reload — indistinguishable from one that failed
// silently. The values come from the daemon's post-save response, so the live
// view honours what was STORED (it clamps the row cap) and not what was typed.
setFt8PrefsSaved((p) => setFt8DisplayPrefs(p));

// Submit sink: draft + rig context + displayed enrichment → one ADIF record →
// POST /v1/qso — the same composition-at-the-wiring-layer shape as the
// daemon's e4 sink (the modules never import each other). Refusals carry an
// operator-facing message (draft preserved); a duplicate is marked so the
// card can offer a force retry.
// BASELINE DEBT 2026-07-31 (complexity 39; 23 once enrichmentExtras was split
// out) — the submit seam's error fan-out: one operator message per failure.
// eslint-disable-next-line complexity
setSubmit(async (q, opts) => {
    const refuse = (message: string, duplicate = false) => ({
        ok: false as const,
        message,
        duplicate,
    });
    const call = q.callsign.trim().toUpperCase();
    if (ctx.logbookId < 1 || ctx.stationCallsign === '') {
        return refuse('Daemon config unavailable — QSO not logged. Check the daemon and reload.');
    }
    // rig.freq is the dot-grouped display form when rig-fed ("14.199.950"),
    // decimal MHz when hand-typed — parseFrequency takes both; parseFloat
    // would silently misread the grouped form.
    const freqHz = parseFrequency(rig.freq);
    if (freqHz === null) {
        return refuse('Rig frequency is not set — enter it in the Rig panel.');
    }

    // The rig state holds the operator-friendly literal (USB, PSK31); ADIF
    // wants the canonical (MODE, SUBMODE) pair — the daemon 400s on MODE=USB.
    const { mode, subMode } = resolveModeAndSubmode(rig.mode);

    const adif = formatAdifRecord({
        callsign: call,
        rstSent: q.rstSent,
        rstRcvd: q.rstRcvd,
        qsoDate: q.dateOn,
        timeOn: q.timeOn,
        timeOff: q.timeOff,
        qsoDateOff: q.dateOff || undefined,
        mode,
        subMode: subMode || undefined,
        band: rig.band,
        txFreqHz: freqHz,
        name: q.name || undefined,
        qth: q.qth || undefined,
        comment: q.comment || undefined,
        rig: q.rig || undefined,
        notes: q.notes || undefined,
        rxPwr: q.rxPwr || undefined,
        // An invalid grid is omitted, never a block: the grid can arrive via
        // enrichment, and gating Log on it would let a bad upstream value
        // stop logging (invariant). The Details panel shows the warning.
        gridsquare:
            q.gridsquare !== '' && isValidMaidenhead(q.gridsquare) === null
                ? q.gridsquare
                : undefined,
        ...enrichmentExtras(call, ctx.myGrid),
        stationCallsign: ctx.stationCallsign,
        operator: ctx.operator || undefined,
        myGridSquare: ctx.myGrid || undefined,
        contest: {
            contestId: q.contestId,
            contestStart: q.contestStart,
            stx: q.stx,
            srx: q.srx,
            srxString: q.srxString,
        },
    });

    const out = await submitQso(
        adif,
        { id: ctx.logbookId, uuid: ctx.logbookUuid },
        { force: opts?.force }
    );
    if (out.kind === 'stored') {
        // The Session shows what the daemon says is in it (W-0029 part 6, A2):
        // this window adds no row for a contact it logged. It asks for the rows
        // to be read, as the contact's own event does.
        refreshSessionRows();
        refreshLogbookCount(); // header "(n)" ticks up on each logged Phone/CW QSO
        return { ok: true };
    }
    if (out.kind === 'duplicate') {
        // Dedupe is minute-precision on call/band/mode/freq/date/time. The
        // card offers "Log anyway" (force), for the second-contact-same-
        // minute case.
        return refuse('Duplicate — this QSO is already in the log.', true);
    }
    if (out.kind === 'network') {
        // EVERY transport failure on a write is AMBIGUOUS, not just a fired
        // timeout: the daemon's own 30 s HTTP-write timeout can cut the
        // connection after committing, and the browser surfaces that as the
        // same opaque TypeError as connect-refused — the two are
        // indistinguishable here. "Not logged" would steer the operator into
        // a blind retry → the duplicate dialog → a forced double-write; say
        // unknown and point at the surface that resolves it: the LOGBOOK
        // (fetched from the daemon) — the Session list only gains a row on a
        // confirmed response, so it is guaranteed absent in exactly this case.
        return {
            ...refuse(
                'Cannot confirm the outcome — the connection to the daemon failed mid-submit; ' +
                    'the QSO may still have been logged. Check the Logbook before retrying.'
            ),
            uncertain: true, // the Activate prompt says it may already be logged (ADR 0087)
        };
    }
    return refuse(`QSO not logged: ${out.message}`);
});

// The contacted station's enrichment fields. Only trusted when the lookup is for
// this call; ANT_AZ / ANT_PATH are the bearing + path the enrichment card shows.
function enrichmentExtras(call: string, myGrid: string) {
    const e = enrich.call === call ? enrich.data : null;
    const path = e !== null && e.grid !== '' && myGrid !== '' ? pathInfo(myGrid, e.grid) : null;
    const bearing =
        path === null
            ? undefined
            : prefs.path === 'sp'
              ? path.shortPathBearing
              : path.longPathBearing;
    return {
        country: e?.country || undefined,
        // ADIF DXCC is the numeric entity; our display value may be a prefix
        // fallback (e.g. "G") — only emit real numbers.
        dxcc: e !== null && /^\d+$/.test(e.dxcc) ? e.dxcc : undefined,
        // Contacted-station zones from the country enrichment (display + log).
        cqZone: e?.cqZone || undefined,
        ituZone: e?.ituZone || undefined,
        antAz: bearing?.toFixed(1),
        antPath: path === null ? undefined : prefs.path === 'sp' ? 'S' : 'L',
    };
}

// The shell's always-on transport (ADR 0079). /v1/events is served with or without
// a rig, so it — not the CAT-gated rig stream — carries the reconnection signal the
// header "(n)" count needs after a daemon restart (`smctl import` restarts the
// daemon; dogfood Finding #16, W-0012): a reconnecting client re-fetches its
// baseline. The QSO events themselves are deliberately not consumed here, and
// build identity keeps its own transition on the rig stream (W-0004 AC3). Never
// closed: it lives as long as the page. Placed after the line-keyed
// maintainability baseline on purpose.
//
// The recovery gate rides it too (ADR 0100 §6; W-0029 part 4, E8). The stream
// replays nothing, so the session's state is read when the subscription opens
// and at every reopening (onOpen fires at both), which finds a change made
// while it was down; and again on each operating_session.changed. The load's
// own read is made when the boot's bracket has proven the archive
// (sessionArchiveProven, above): nothing is drawn before that proof, nothing read
// before it is used, and a state older than the one shown is never drawn. What
// it draws answers every question the Session had counted when it was sent, as
// every state the gate draws does (stateQuestions, below): so it answers for a
// stream that opened before the proof, whose read was refused (codex-304,
// codex-305).
//
// The Session panel's rows ride it as well (W-0029 part 6, B). Every state the
// gate draws is handed to the Session (drawn), which reads that session's rows.
// A contact event carries no row: it only asks for the rows to be read again,
// and what is drawn is the answer, which names its archive. At every opening the
// rows are read again and a read sent before is given up. The Session is told
// the moment the page knows its rows may be out of date, before anything has
// been read: when the stream drops (changes can no longer be announced) and
// when the session is said to have changed (the rows on screen may be another
// session's). It holds export and email from then until it has read again.
//
// The panel's controls (W-0029 part 6, slice 3) go by the gate as well: New
// and Continue from the workspace are sent by the one path the recovery answer
// takes, and the gate says where a control stands (control) so that everything
// acting on the rows is held until its outcome has been drawn. Continue's list
// follows each state drawn (whether there is anything to continue is asked for
// that generation), is read again when the stream reopens and when a contact
// is deleted while it is shown, and sends its choice through the gate with the
// LIST's generation. A list newer than the state shown says the session has
// moved, which is what sessionMayHaveChanged is for.
setRecoveryPorts({
    read: fetchOperatingSession,
    answer: answerOperatingSession,
    archive: boundArchive,
    drawn: (state, questionsWhenSent) => {
        sessionStateDrawn(state, questionsWhenSent);
        // Continue's list belongs to the main window's panel. The Map is a
        // window into the session and offers no control, so it does not ask
        // whether there is anything to continue (W-0029 part 7, criterion D).
        if (router.view !== 'map') continueStateDrawn(state);
    },
    // Every request the gate sends, the Session's reads and its own, notes how
    // many questions of the state the Session had counted: the state drawn
    // from it answers those (codex-305).
    stateQuestions: sessionStateQuestions,
    control: sessionControlStands,
    // A state answered for another archive than the one proven goes to the sink
    // every write from another archive goes to: it starts the archive check.
    otherArchive: (id) => fileUnderArchive(id, 'session state', () => {}),
});
setContinuePorts({
    read: fetchClosedSessions,
    archive: boundArchive,
    readState: sessionMayHaveChanged,
    send: (generation, sessionId) => sendSessionControl('continue', generation, sessionId),
    otherArchive: (id) => fileUnderArchive(id, 'closed sessions', () => {}),
    // No line of the list can be pressed while the page's archive is being
    // checked: the control would be refused before it was sent.
    sendable: archiveSendable,
});
setSessionPorts({
    readRows: fetchSessionMembers,
    readState: readSessionStateToItsEnd,
    archive: boundArchive,
});
openLogEvents({
    // The Session reads the state at every opening, through the gate's own
    // read (its readState port), and reads its rows again: it needs to know
    // when both have answered since.
    onOpen: () => {
        // The gate first: the Session's read below is then the first request
        // of this connection, and nothing sent before it is drawn after it.
        recoveryStreamOpened();
        sessionStreamReopened();
        continueStreamReopened();
    },
    onTransportError: () => {
        // The gate too: nothing sent before the loss is drawn after it.
        recoveryStreamLost();
        sessionStreamLost();
    },
    onQsoChanged: (event, p) => {
        // The recovery question states a count of contacts, and its gate is
        // told of a contact stored into a session, or deleted, BEFORE the
        // Session is: a read of the state the Session then sends is sent after
        // the contact was counted, so its answer is current. With the question
        // showing, no session is shown and a deletion reads nothing below.
        // The Map asks no question and states no count, so it counts nothing
        // and reads nothing for one (W-0029 part 7, D; codex-303).
        const counts = router.view !== 'map';
        const joined = p.operating_session_id !== undefined && p.operating_session_id !== '';
        if (counts && event === 'qso.stored' && joined) recoveryContactStored();
        if (counts && event === 'qso.deleted') recoveryContactDeleted();
        // A deleted contact may have been a closed session's: its count in
        // Continue's list is then lower, with no generation moved.
        if (event === 'qso.deleted') continueContactDeleted();
        if (event === 'qso.stored') sessionContactStored(p.operating_session_id);
        else refreshSessionRows();
    },
    // The state is read through the Session (its readState port is the gate's
    // own read), which knows from this moment that its rows may be stale.
    onSessionChanged: sessionMayHaveChanged,
    onReconnect: () => {
        if (router.view !== 'map') refreshLogbookCount(); // no header count on the Map
        void verifyArchiveGeneration();
    },
});

const target = document.getElementById('app');
if (!target) {
    throw new Error('mount target #app not found');
}

const app = mount(App, { target });

export default app;
