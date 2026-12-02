<!--
    MapView: the Map, in a window of its own (W-0029 part 7; ADR 0100 §7; ADR
    0102 ruling 2; the operator's rulings of 2026-11-28). It shows the open
    operating session, drawn from the Session's own rows (mapData.svelte.ts),
    and nothing else: no time window, no read of the logbook.

    It is a window INTO the session, not a control of it: it sends no control,
    never asks the recovery question, and follows a New or a Continue made in
    the main window (ruling 4). "Try again" only reads: the state, or the rows.

    Composition: mapData owns the drawing rules (which members can be drawn,
    what the Map says and why); WorldMap owns the drawing; this component owns
    the frame: the header, the counts, the band filter, the grey line, the live
    indicator, and the words in place of the arcs.
-->
<script lang="ts">
    import { onDestroy } from 'svelte';
    import WorldMap from './WorldMap.svelte';
    import {
        mapData,
        mapRows,
        mapCount,
        startMapData,
        stationOrigin,
        whatTheMapShows,
        MAP_WORDS,
    } from './mapData.svelte';
    import { mapStation } from './mapStation.svelte';
    import { bandColor, bandRank, normalizeBand } from './bandColors';
    import { fanBows } from './engine';
    import { operatingBands } from '../operate/rig.svelte';
    import { session, refreshSessionRows, sessionMayHaveChanged } from '../operate/session.svelte';
    import { recovery } from '../recovery.svelte';
    import { formatSessionStart } from '../utils/time';
    import { daemonNowMs } from '../api/daemonClock.svelte';
    import { storageGet, storageSet } from '../utils/storage';

    const teardown = startMapData();
    $effect(() => {
        return teardown;
    });

    // Grey-line overlay: operator-toggled (persisted like the theme prefs)
    // with a minute clock — the terminator moves ~0.25°/min.
    const GREYLINE_KEY = 'sm-map-greyline';
    let greyline = $state(storageGet(GREYLINE_KEY) !== 'off');
    let terminatorNow = $state(new Date());
    $effect(() => {
        storageSet(GREYLINE_KEY, greyline ? 'on' : 'off');
    });
    $effect(() => {
        if (!greyline) return;
        terminatorNow = new Date();
        const timer = setInterval(() => (terminatorNow = new Date()), 60_000);
        return () => clearInterval(timer);
    });

    // The station's grid and band colours, as the page booted with them.
    const origin = $derived(stationOrigin(mapStation));

    // Band filter (dogfood 2026-08-01). '' = All, the default. The options are
    // the station's CONFIGURED bands, so the list does not change with the
    // session's contents and offers a band the operator works but has not yet
    // worked in it. Deliberately NOT persisted: a filter that survives into the
    // next session opens the Map on an apparently empty world.
    let band = $state('');
    const bandOptions = $derived(operatingBands());

    // What the Map shows: words in place of the arcs, or the session's rows.
    const shows = $derived(
        whatTheMapShows(
            { status: recovery.status, error: recovery.error },
            {
                state: session.state,
                rows: session.rows,
                error: session.error,
                count: session.qsos.length,
                behind: session.behind,
                hold: session.hold,
                stateUnread: session.stateUnread,
                rowsUnread: session.rowsUnread,
            },
            mapStation.configOk
        )
    );

    // The session's first start, in the panel's words, while the Map shows an
    // open session it knows of: not while the state is withheld or could not
    // be read, when the session it last showed may not be the one open
    // (codex-303). Whether it is today's is judged on the daemon's clock,
    // again each half minute.
    let nowMs = $state(daemonNowMs());
    const startTicker = setInterval(() => (nowMs = daemonNowMs()), 30_000);
    onDestroy(() => clearInterval(startTicker));
    const started = $derived(
        (shows.kind === 'rows' || shows.open) && session.openedAt !== null
            ? formatSessionStart(session.openedAt, new Date(nowMs))
            : ''
    );

    // Only an open session's rows are drawn, and only while the Map shows them.
    const drawable = $derived(shows.kind === 'rows' ? mapRows(session.qsos, origin) : []);
    const visible = $derived(
        band === '' ? drawable : drawable.filter((q) => normalizeBand(q.band) === band)
    );
    // What is drawn: with no station grid, nothing (the arcs start there).
    const drawn = $derived(origin === null ? [] : visible);

    const arcs = $derived.by(() => {
        if (origin === null) return [];
        const from = origin;
        // Several contacts with ONE station resolve to the SAME point, so their
        // arcs would be byte-identical and painted on top of each other; fan
        // them apart. Keyed on the RESOLVED point, not the callsign.
        const bows = fanBows(drawn.map((q) => `${q.point.lat},${q.point.lon}`));
        // Oldest first, so the NEWEST contact's arc paints last (SVG paint order
        // is document order). The rows are newest first.
        return drawn
            .map((q, i) => ({
                key: q.key,
                from,
                to: q.point,
                label: q.label,
                color: bandColor(q.band, mapStation.bandColors),
                bow: bows[i],
            }))
            .reverse();
    });

    const count = $derived(
        mapCount(session.qsos.length, drawable.length, visible.length, band, origin !== null)
    );

    // Legend: the bands of the arcs drawn (wavelength order, unknown last).
    const legend = $derived.by(() => {
        const counts: Record<string, number> = {};
        for (const q of drawn) counts[q.band] = (counts[q.band] ?? 0) + 1;
        return Object.entries(counts)
            .sort(([a], [b]) => bandRank(a) - bandRank(b) || a.localeCompare(b))
            .map(([b, n]) => ({
                band: b,
                count: n,
                label: b === '' ? '?' : b,
                color: bandColor(b, mapStation.bandColors),
            }));
    });

    // "Try again" only ever reads: the state (and, for a session shown, its
    // rows after it), or the rows (and a state left unread with them). Both go
    // through the Session, which then knows a read is on its way; while one
    // is, whether or not the event stream is up, the button waits (codex-304).
    const retrying = $derived(session.reading);
    function tryAgain(what: 'state' | 'rows'): void {
        if (retrying) return;
        if (what === 'state') sessionMayHaveChanged();
        else refreshSessionRows();
    }

    // A line beside the drawn rows: the session has none yet, or they may be
    // out of date.
    const rowsNote = $derived(
        shows.kind !== 'rows'
            ? ''
            : shows.empty
              ? MAP_WORDS.empty
              : shows.stale
                ? MAP_WORDS.stale
                : ''
    );
</script>

<!-- The tab title is owned centrally by App.svelte (computeTitle). -->
<div class="flex h-screen flex-col bg-canvas">
    <header class="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-line px-4 py-2">
        <h1 class="text-sm font-semibold text-ink" data-testid="map-title">
            Session
            {#if started !== ''}
                <span class="font-normal text-muted">· Started {started}</span>
            {/if}
        </h1>

        <label class="flex items-center gap-x-2 text-xs text-muted">
            Band
            <select
                class="rounded-md bg-surface px-2 py-1 text-xs font-medium text-ink outline-1
                       -outline-offset-1 outline-line focus:outline-2 focus:-outline-offset-2
                       focus:outline-focus"
                bind:value={band}
            >
                <option value="">All</option>
                {#each bandOptions as b (b)}
                    <option value={b}>{b}</option>
                {/each}
            </select>
        </label>

        <label class="flex items-center gap-x-1.5 text-xs text-muted select-none">
            <input type="checkbox" class="accent-focus" bind:checked={greyline} />
            Grey line
        </label>

        <span class="hidden text-[0.65rem] text-muted xl:inline">
            scroll to zoom · drag to pan · double-click to reset
        </span>

        {#if legend.length > 0}
            <div class="flex flex-wrap items-center gap-x-3 gap-y-1" data-testid="legend">
                {#each legend as l (l.band)}
                    <span class="flex items-center gap-x-1 text-xs text-muted">
                        <span
                            class="inline-block size-2 rounded-full"
                            style="background-color: {l.color}"
                        ></span>
                        {l.label}
                        <span class="text-[0.65rem]">({l.count})</span>
                    </span>
                {/each}
            </div>
        {/if}

        <div class="ml-auto flex items-center gap-x-3 text-xs text-muted">
            {#if shows.kind === 'rows' && !shows.empty}
                <span data-testid="map-count">{count}</span>
            {/if}
            {#if rowsNote !== ''}
                <span class={shows.kind === 'rows' && shows.stale ? 'text-warning' : ''}
                    ><span data-testid="map-state">{rowsNote}</span
                    >{#if shows.kind === 'rows' && shows.stale}
                        <button
                            type="button"
                            class="ml-1 cursor-pointer underline disabled:cursor-not-allowed disabled:opacity-50"
                            disabled={retrying}
                            onclick={() => tryAgain('rows')}>Try again</button
                        >{/if}</span
                >
            {/if}
            <span class="flex items-center gap-x-1" title="Live updates from the daemon">
                <span
                    class="inline-block size-2 rounded-full {mapData.live
                        ? 'bg-logged'
                        : 'bg-line'}"
                    data-testid="live-dot"
                ></span>
                {mapData.live ? 'live' : 'offline'}
            </span>
        </div>
    </header>

    {#if shows.kind === 'message'}
        <div class="flex flex-1 flex-col items-center justify-center gap-y-2">
            <p class="text-sm text-muted" data-testid="map-state">{shows.text}</p>
            {#if shows.retry !== null}
                {@const retry = shows.retry}
                <button
                    type="button"
                    class="btn text-xs"
                    disabled={retrying}
                    onclick={() => tryAgain(retry)}>Try again</button
                >
            {/if}
        </div>
    {:else}
        <div class="min-h-0 flex-1 p-4">
            <div class="mx-auto h-full max-w-[1600px]">
                <WorldMap {origin} {arcs} terminator={greyline ? terminatorNow : null} />
            </div>
        </div>
    {/if}
</div>
