<script lang="ts">
    // Export-session dialog — the deliberate end-of-session actions moved off
    // the Session card (operator decision 2026-07-08): download the session as
    // an ADIF file (offline, client-side) and/or email it to a QSL manager
    // (daemon SMTP, marks rows). Same modal+backdrop pattern as
    // DuplicateDialog. Opened from the InfoPanel header's Export button when
    // the Session panel is active; driven by operate.exportOpen.
    //
    // Cabrillo is deliberately absent (no daemon support + needs contest
    // metadata) — a real option lands when the format does, not a greyed tease.
    import { untrack } from 'svelte';
    import { fade } from 'svelte/transition';
    import { operate, closeExport } from './state.svelte';
    import { session, refreshSessionRows, sessionMayHaveChanged } from './session.svelte';
    import { sessionActionBlock } from './archiveStores.svelte';
    import { mailer } from './mailer.svelte';
    import { sendOperatingSessionEmail } from '../api/session-email';
    import { exportSessionAdif, downloadTextFile } from '../api/session-export';
    import { recordExportFailed } from '../api/notifications';
    import { OUTCOME_UNKNOWN_LEAD } from '../api/_helpers';
    import { toasts } from '../ui/toasts.svelte';
    import { emailReport, exportReport, snapshotSelection, type Report } from './sessionAccounting';

    let recipient = $state('');
    let recipientSeeded = false;
    // Seed once from config when it first lands non-empty, then operator-owned
    // (a later config change won't clobber a typed value; the guard stops the
    // seed re-firing after a manual clear).
    $effect(() => {
        if (!recipientSeeded && mailer.defaultRecipient !== '') {
            recipient = mailer.defaultRecipient;
            recipientSeeded = true;
        }
    });

    let sending = $state(false);
    let downloading = $state(false);
    // Held while the tab's archive is unproven (ADR 0094 update): the list may name
    // rows of an archive the daemon no longer serves. Null = free.
    const blocked = $derived(sessionActionBlock());

    // The download is always the whole session (re-downloading a file is
    // harmless). Each action snapshots its rows at the click and is accounted
    // against that snapshot alone (sessionAccounting.ts, W-0021 slice 5).
    const count = $derived(session.qsos.length);
    // Email is different: a duplicate in a real inbox is NOT harmless, so a resend
    // defaults to only the not-yet-emailed delta. onlyUnsent is meaningful once
    // something has been emailed this session.
    const emailedCount = $derived(session.qsos.filter((q) => q.emailed).length);
    const unsentRows = $derived(session.qsos.filter((q) => !q.emailed));
    let onlyUnsent = $state(true);
    // Reset the resend-all override every time the dialog OPENS. The component
    // stays mounted (Operate.svelte renders it unconditionally; only the inner
    // {#if} toggles), so without this an operator who unchecked "only unsent" to
    // resend all would leave it stuck off — and a later send after logging more
    // QSOs would re-mail everything already sent, the duplicate this prevents.
    // It's a per-send choice, not a sticky preference.
    $effect(() => {
        if (operate.exportOpen) onlyUnsent = true;
    });
    // The rows on screen can be older than something the page knows has
    // happened (session.behind): a contact logged a moment ago whose row has not
    // been read yet, an email just sent whose stamps have not, a session that
    // may have changed, anything missed while the event stream is down. A
    // download from them would leave a contact out or export another session's;
    // a send would mail the same contacts again. So both are held until the
    // Session has been read again, and the dialog says which of three things is
    // so: a read is on its way; the read failed (with a way to try again); or the
    // stream is down (which mends itself).
    const HOLDS = {
        reading:
            'The Session is being read again from the daemon. Download and Send are available once it has been.',
        failed: 'The Session could not be read again from the daemon, so Download and Send are held.',
        stream: "The page has lost its connection to the daemon's events, so the Session may be out of date. Download and Send are held until it is back.",
    } as const;
    const behindHold = $derived(session.hold === '' ? null : HOLDS[session.hold]);
    // Opening the dialog on a Session whose read has failed tries again, once:
    // the operator coming back here is the retry. An event that arrives while
    // the dialog is open has already asked for its own read, so this watches
    // the opening and nothing else.
    $effect(() => {
        if (!operate.exportOpen) return;
        untrack(() => {
            if (session.hold === 'failed') refreshSessionRows();
        });
    });
    const sendRows = $derived(onlyUnsent ? unsentRows : session.qsos);
    // What the send is accounted against (distinct UUIDs + rows without one), so
    // the label matches the denominator of its report.
    const sendSel = $derived(snapshotSelection(sendRows));
    const canSend = $derived(
        mailer.enabled &&
            session.sessionId !== null &&
            sendRows.length > 0 &&
            recipient.trim() !== '' &&
            recipient.includes('@') &&
            !sending &&
            blocked === null &&
            behindHold === null
    );

    // The daemon rebuilds the ADIF from the DB (enriched record + a backup in
    // exports/sent-adif/) and returns it as an attachment — the SPA never
    // composes ADIF itself. Fail-soft: an error toasts, the dialog stays open.
    function show(r: Report): void {
        if (r.level === 'info') toasts.info(r.text);
        else toasts.warn(r.text);
    }

    // Both actions name the open session, and the daemon refuses the whole
    // request, before doing anything, when that session is not the one open for
    // this app or a contact is not its member (W-0029 part 8). Either way what
    // the page shows of the Session is out of date. Nothing was sent or written,
    // so it is not a failure and none is recorded: the Session is read again,
    // which holds both actions (behindHold) until it has been, and the dialog
    // stays open for the operator to choose again. The words are the operator's
    // (ruling 3).
    function sessionRefused(text: string): void {
        toasts.warn(text);
        sessionMayHaveChanged();
    }

    async function downloadAdif(): Promise<void> {
        if (count === 0 || downloading || blocked !== null || behindHold !== null) return;
        const sessionId = session.sessionId;
        if (sessionId === null) return;
        const sel = snapshotSelection(session.qsos);
        if (sel.uuids.length === 0) {
            toasts.warn('None of these QSOs can be exported: they have no QSO ID.');
            return;
        }
        downloading = true;
        try {
            const outcome = await exportSessionAdif(sessionId, sel.uuids);
            if (outcome.kind === 'ok') {
                downloadTextFile(outcome.filename, outcome.body);
                show(exportReport(sel, outcome.counts));
                closeExport();
            } else if (outcome.kind === 'session_changed') {
                sessionRefused(
                    'The session changed before this could be downloaded. Nothing was downloaded.'
                );
            } else if (outcome.kind === 'network' && outcome.timedOut === true) {
                // A timed-out export is AMBIGUOUS about its server-side backup —
                // not a definite failure. Warn "outcome unknown; export again", and
                // record NO failure notification (F-04b, ADR 0078).
                toasts.warn(
                    `${OUTCOME_UNKNOWN_LEAD} Export again if you still need the file; another backup may be archived.`
                );
            } else if (outcome.kind !== 'aborted') {
                toasts.error(`Export failed: ${outcome.message}`);
                // Durably record the failure so it survives the toast (W-0001).
                // Fire-and-forget: recordExportFailed is best-effort and never
                // throws, so a post failure cannot suppress the toast above. The
                // count is the UUIDs actually submitted for export. A cancel
                // ('aborted') is excluded — it is not a failure.
                void recordExportFailed(sel.uuids.length, outcome.kind);
            }
        } finally {
            downloading = false;
        }
    }

    async function send(): Promise<void> {
        const sessionId = session.sessionId;
        if (!canSend || sessionId === null) return;
        const sel = snapshotSelection(sendRows);
        const to = recipient.trim();
        if (sel.uuids.length === 0) {
            toasts.warn('None of these QSOs can be sent: they have no QSO ID.');
            return;
        }
        sending = true;
        const pending = toasts.info('Sending email…', 0);
        try {
            const outcome = await sendOperatingSessionEmail(sessionId, { to, uuids: sel.uuids });
            toasts.dismiss(pending);
            switch (outcome.kind) {
                case 'sent': {
                    // The "already emailed" mark is the contact's own record
                    // (W-0029 part 6, ruling 6): the daemon stamped it, and the
                    // rows are read again to show exactly the contacts it stamped.
                    // The window marks nothing itself, so a partial send cannot
                    // be shown as a whole one.
                    const report = emailReport(sel, to, outcome.lists);
                    refreshSessionRows();
                    show(report);
                    closeExport();
                    break;
                }
                case 'session_changed':
                    sessionRefused(
                        'The session changed before this could be sent. Nothing was sent.'
                    );
                    break;
                case 'mailer_disabled':
                    toasts.error('Email not configured (SMTP block missing)');
                    break;
                case 'invalid':
                    toasts.error(outcome.message);
                    break;
                case 'smtp_failure':
                    toasts.error('Email send failed; check daemon logs');
                    break;
                case 'server':
                    toasts.error(`Email send failed: ${outcome.message}`);
                    break;
                case 'aborted':
                    break;
                case 'network':
                    // EVERY transport failure on a send is ambiguous, not
                    // just a timeout — the daemon's 30 s SMTP/HTTP timeouts
                    // can drop the connection after SMTP accepted, and the
                    // browser can't tell that from connect-refused. A blind
                    // re-send risks a duplicate email in a real inbox. A FIRED
                    // timeout gets the shared "outcome unknown" lead; a generic
                    // network failure keeps the existing cautious wording (F-04b).
                    //
                    // The stamps may have been made too, so the rows are held
                    // as after a send: no resend from them until the daemon's
                    // records have been read.
                    refreshSessionRows();
                    if (outcome.timedOut === true) {
                        toasts.warn(
                            `${OUTCOME_UNKNOWN_LEAD} The email may already have been sent; check before retrying.`
                        );
                    } else {
                        toasts.error(
                            'Cannot confirm the send — the connection to the daemon failed. The email may still have gone out; check the inbox (or the Emailed markers) before re-sending.'
                        );
                    }
                    break;
            }
        } finally {
            sending = false;
        }
    }
</script>

{#if operate.exportOpen}
    <div
        class="fixed inset-0 z-50"
        role="dialog"
        aria-modal="true"
        aria-labelledby="export-title"
        transition:fade={{ duration: 150 }}
    >
        <button
            type="button"
            class="absolute inset-0 cursor-default bg-gray-500/75 dark:bg-gray-900/50"
            aria-label="Close"
            onclick={closeExport}
        ></button>

        <div class="pointer-events-none relative flex min-h-full items-center justify-center p-4">
            <div
                class="pointer-events-auto w-full max-w-md rounded-lg bg-surface p-6 shadow-xl outline-1 outline-line"
            >
                <div class="flex items-start justify-between">
                    <h3 id="export-title" class="text-base font-semibold text-ink">
                        Export session
                    </h3>
                    <button
                        class="cursor-pointer rounded-md text-muted hover:text-ink"
                        aria-label="Close"
                        onclick={closeExport}
                    >
                        <svg
                            viewBox="0 0 24 24"
                            fill="none"
                            stroke="currentColor"
                            stroke-width="1.5"
                            aria-hidden="true"
                            class="size-5"
                        >
                            <path
                                d="M6 18 18 6M6 6l12 12"
                                stroke-linecap="round"
                                stroke-linejoin="round"
                            />
                        </svg>
                    </button>
                </div>
                <p class="mt-1 text-sm text-muted">
                    {count} QSO{count === 1 ? '' : 's'} logged this session.
                </p>
                {#if blocked !== null}
                    <p class="mt-2 text-sm text-warning" role="status">{blocked}</p>
                {:else if behindHold !== null}
                    <p class="mt-2 text-sm text-warning" role="status">
                        {behindHold}
                        {#if session.hold === 'failed'}
                            <button
                                type="button"
                                class="ml-1 cursor-pointer underline"
                                onclick={refreshSessionRows}>Read again</button
                            >
                        {/if}
                    </p>
                {/if}

                <!-- Download ADIF (offline, no daemon) -->
                <div class="mt-4 border-t border-line pt-4">
                    <h4 class="text-sm font-medium text-ink">Download</h4>
                    <div class="mt-2 flex items-center justify-between gap-x-4">
                        <p class="text-xs text-muted">Save this session as an ADIF file.</p>
                        <button
                            class="btn shrink-0"
                            disabled={count === 0 ||
                                downloading ||
                                blocked !== null ||
                                behindHold !== null}
                            onclick={downloadAdif}
                        >
                            {downloading ? 'Exporting…' : 'ADIF'}
                        </button>
                    </div>
                </div>

                <!-- Email to QSL manager (daemon SMTP, marks rows sent) -->
                <div class="mt-4 border-t border-line pt-4">
                    <h4 class="text-sm font-medium text-ink">Send to QSL manager</h4>
                    {#if mailer.enabled}
                        <div class="mt-2 flex items-end gap-x-2">
                            <div class="flex-1">
                                <label for="export-to" class="block text-xs text-muted"
                                    >Recipient</label
                                >
                                <input
                                    id="export-to"
                                    class="input"
                                    type="email"
                                    autocomplete="off"
                                    placeholder="qsl@example.com"
                                    bind:value={recipient}
                                />
                            </div>
                            <button
                                class="btn btn-primary shrink-0"
                                disabled={!canSend}
                                title={emailedCount > 0 && onlyUnsent && unsentRows.length === 0
                                    ? 'Everything this session is already emailed — uncheck to resend all'
                                    : undefined}
                                onclick={send}
                            >
                                {sending
                                    ? 'Sending…'
                                    : emailedCount > 0
                                      ? `Send ${sendSel.uuids.length + sendSel.noId}`
                                      : 'Send'}
                            </button>
                        </div>
                        {#if emailedCount > 0}
                            <label class="mt-2 flex items-center gap-2 text-xs text-muted">
                                <input
                                    type="checkbox"
                                    class="cursor-pointer"
                                    bind:checked={onlyUnsent}
                                />
                                Send only not-yet-emailed ({emailedCount} already sent this session)
                            </label>
                        {/if}
                    {:else}
                        <p class="mt-2 text-xs text-muted">
                            Email isn't configured — add an SMTP block in Settings.
                        </p>
                    {/if}
                </div>
            </div>
        </div>
    </div>
{/if}
