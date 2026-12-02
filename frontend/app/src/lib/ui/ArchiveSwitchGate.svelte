<script lang="ts">
    // The unproven-binding gate (ADR 0071, review P1: fail closed). Whenever the
    // SPA cannot prove which archive its stores belong to — after an activation
    // whose new generation was not seen, after a reconnect whose identity could
    // not be read, or after a boot whose identity bracket was incomplete — this
    // overlay blocks every operation until the page reloads: by the operator, or
    // by the store as soon as it can prove the daemon again. Above every route.
    import { archivesState, reloadNow } from '../config/archives.svelte';
    import { armTx, ft8State } from '../operate/ft8.svelte';
    import { rig, toggleTune } from '../operate/rig.svelte';
    import { toasts } from '../ui/toasts.svelte';
    import { router } from '../router.svelte';
    import { MAP_WORDS } from '../map/mapWords';

    // The Map is a window into the session and offers no control (W-0029 part
    // 7, D2; the operator's ruling 4 of 2026-11-28). Each window checks the
    // archive for itself, so the Map can be gated while the main window is not;
    // there the gate offers "Reload now" and nothing else. The stops stay in the
    // main window's gate, offered when that window is itself gated and knows of
    // an armed run or a tune. By role, not by the flags: a Map page opens
    // neither the rig stream nor FT8's, but that is not what keeps them out.
    const offersStops = $derived(router.view !== 'map');

    // The STOP paths stay reachable through the gate (review P1): an unproven
    // binding does not mean the daemon stopped — an FT8 run or a tune carrier can
    // still be keyed on the daemon — and the covered app is inert. Both stops
    // deliberately bypass the admission gates (a disarm or a tune stop is never
    // refused), and each is offered only while it can be acted on.
    let stopping = $state(false);
    // A stop that FAILED, or whose confirmation never came (the request timed
    // out and no push matched within the grace, so the transmission may still
    // be up), is said on the gate surface itself, not only as a toast: this is
    // the one place the operator can still act, and a window with no toast
    // renderer (the full-window Map) would show nothing (review P2; codex
    // 55178b58 P2).
    let stopNote = $state('');
    function noteStop(r: { status: string; message?: string }): void {
        if (r.status === 'failed') {
            stopNote = r.message ?? 'The stop request failed.';
            toasts.error(stopNote);
        } else if (r.status === 'unknown') {
            stopNote = r.message ?? 'The stop could not be confirmed — check the rig.';
            toasts.warn(stopNote);
        } else {
            stopNote = '';
        }
    }
    async function disableTx(): Promise<void> {
        stopping = true;
        try {
            noteStop(await armTx(false));
        } finally {
            stopping = false;
        }
    }
    async function stopTune(): Promise<void> {
        stopping = true;
        try {
            noteStop(await toggleTune());
        } finally {
            stopping = false;
        }
    }

    // Focus lands on the one control as the gate appears: with the rest of the
    // app inert, keyboard users are not left on a control they can no longer see.
    let reloadButton = $state<HTMLButtonElement | null>(null);
    $effect(() => {
        if (archivesState.switchUnresolved) reloadButton?.focus();
    });
</script>

{#if archivesState.switchUnresolved}
    <div
        class="fixed inset-0 z-50 flex items-center justify-center bg-canvas/80 p-6"
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="archive-gate-title"
    >
        <div class="card max-w-md">
            <h2 id="archive-gate-title" class="text-base font-semibold text-ink">
                Archive binding unproven
            </h2>
            <p class="mt-2 text-sm text-ink">
                Station Manager cannot tell which archive the daemon serves this page’s data from.
                {archivesState.switchDetail}
            </p>
            <p class="mt-2 text-sm text-muted">
                {#if offersStops}
                    Logging and transmitting are paused so nothing lands in the wrong archive.
                    Reload to continue on the archive the daemon is serving.
                {:else}
                    <!-- Only this Map's check failed: the main window may be logging
                         and transmitting as it should (codex-303). -->
                    {MAP_WORDS.archiveGate}
                {/if}
            </p>
            {#if stopNote}
                <p class="mt-2 text-sm text-ink" role="status" data-testid="stop-note">
                    {stopNote}
                </p>
            {/if}
            <div class="mt-4 flex flex-wrap gap-2">
                <button
                    type="button"
                    class="btn btn-primary"
                    data-archive-gate-reload
                    bind:this={reloadButton}
                    onclick={reloadNow}>Reload now</button
                >
                {#if offersStops && ft8State.tx.armed}
                    <button
                        type="button"
                        class="btn"
                        disabled={stopping}
                        onclick={() => void disableTx()}>Disable FT8 TX</button
                    >
                {/if}
                {#if offersStops && rig.tuneActive}
                    <button
                        type="button"
                        class="btn"
                        disabled={stopping}
                        onclick={() => void stopTune()}>Stop tune</button
                    >
                {/if}
            </div>
        </div>
    </div>
{/if}
