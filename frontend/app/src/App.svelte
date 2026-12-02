<script lang="ts">
    import Sidebar from './lib/ui/Sidebar.svelte';
    import Header from './lib/ui/Header.svelte';
    import TxAlarmBanner from './lib/ui/TxAlarmBanner.svelte';
    import DefaultChangeBanner from './lib/ui/DefaultChangeBanner.svelte';
    import DriveAlarmBanner from './lib/ui/DriveAlarmBanner.svelte';
    import ArchiveSwitchGate from './lib/ui/ArchiveSwitchGate.svelte';
    import { archivesState } from './lib/config/archives.svelte';
    import DriveMonitorNotice from './lib/ui/DriveMonitorNotice.svelte';
    import Toasts from './lib/ui/Toasts.svelte';
    import SetupCard from './lib/ui/SetupCard.svelte';
    import { setup, setupGateOpen } from './lib/setup.svelte';
    import RecoveryCard from './lib/ui/RecoveryCard.svelte';
    import { recoveryGate } from './lib/recovery.svelte';
    import Operate from './lib/operate/Operate.svelte';
    // Logbook and Settings are lazy (ADR 0044 code-splitting, AC6): each is its
    // own chunk, fetched only when the operator opens that view, so the eager
    // Operate (Phone/CW) first load doesn't carry them. Operate stays a static
    // import — it is the default operating surface. Map is lazy too (below).
    import {
        ui,
        THEME_KEY,
        NAV_KEY,
        UTIL_KEY,
        effectiveNav,
        effectiveUtil,
    } from './lib/ui/state.svelte';
    import { router, type View, isFtMode } from './lib/router.svelte';
    import { operate } from './lib/operate/state.svelte';
    import { storageSet } from './lib/utils/storage';
    import { onMount } from 'svelte';
    import { installSettingsGuards } from './lib/config/unsaved';
    import { computeTitle } from './lib/ui/title';
    import { isDevDaemon } from './lib/ui/buildIdentity.svelte';
    import { publishBindingMarker } from './lib/config/bindingMarker.svelte';
    import { publishCloseReasons } from './lib/closeReasons';

    // Ask before unsaved Settings edits are discarded. Installed from the SHELL,
    // not from Settings: Settings unmounts the moment the operator navigates
    // away, which is precisely when the guard has to still be listening.
    // installSettingsGuards returns its uninstall, which onMount runs on destroy.
    onMount(installSettingsGuards);

    // The read-only binding marker on <html> (ADR 0099 W1-2): what this tab is
    // bound to, for passive observation by an acceptance driver. Observational
    // only — attributes written, nothing read back, no request made.
    $effect(() => publishBindingMarker(document.documentElement));

    // What a close of the app would stop or lose (W-0027 A3): read by the desktop
    // app for its one question. Attributes written, nothing read back.
    $effect(() => publishCloseReasons(document.documentElement));

    // Reflect shell state onto <html> (drives the token swap + collapse rules)
    // and persist it. Initial attributes are set pre-mount in index.html, so
    // these run in sync on the very first pass — no flash.
    $effect(() => {
        document.documentElement.dataset.theme = ui.theme;
        storageSet(THEME_KEY, ui.theme);
    });
    // Apply the EFFECTIVE collapse (preference or forced-by-width) to <html>, but
    // persist only the operator's PREFERENCE so widening restores it.
    $effect(() => {
        document.documentElement.dataset.nav = effectiveNav();
        storageSet(NAV_KEY, ui.navMode);
    });
    $effect(() => {
        document.documentElement.dataset.util = effectiveUtil();
        storageSet(UTIL_KEY, ui.utilMode);
    });
    // The right util rail (and its content offset / pile-up push) exists in
    // Operate — both Phone/CW and FT8. Reflected onto <html> so the CSS gates on it.
    $effect(() => {
        const railOn = router.view === 'operate';
        document.documentElement.dataset.rail = railOn ? 'on' : '';
        // Either workspace's pile-up drawer offsets the content: FT8's caller
        // queue or Phone/CW's callsign stack. They are never both mounted.
        const drawerOpen = isFtMode(router.mode) ? operate.pileup : operate.callStack;
        document.documentElement.dataset.drawer = railOn && drawerOpen ? 'open' : '';
    });

    const titles: Record<View, string> = {
        operate: 'Operate',
        logbook: 'Logbook',
        events: 'Station Events',
        config: 'Settings',
        map: 'Contacts Map',
    };

    // Browser-tab title: current view + build identity (W-0004 AC2). Central owner
    // for EVERY view, including the full-window Map (which no longer sets its own
    // <title>). While the first-run card owns the window the view router still
    // names a view (Operate, since the Dashboard's retirement), so the title
    // follows the card's own gate and reads "Welcome" instead (dogfood Finding
    // #8). isDevDaemon() is false until identity
    // loads and for any release or unavailable daemon, so the title stays the
    // neutral release form until proven dev.
    // While the recovery gate owns the window the router still names a view, as
    // it does under the first-run card: the title follows the gate instead.
    $effect(() => {
        let view = titles[router.view];
        if (setupGateOpen() && router.view !== 'map') view = 'Welcome';
        else if (recoveryOwnsWindow()) view = 'Session';
        document.title = computeTitle(view, isDevDaemon());
    });

    // The recovery gate (ADR 0100 §6; W-0029 part 4, E): the question, or the
    // screen for a session that could not be read, in place of the workspace.
    // The full-window map is never asked and never gated: it logs nothing.
    function recoveryOwnsWindow(): boolean {
        return router.view !== 'map' && recoveryGate() !== null && recoveryGate() !== 'loading';
    }
</script>

<!-- First-run gate: every logbook-backed surface 404s until setup seeds the
     default logbook, so the gate sits above the router. Not over the Map (W-0029
     part 7, D1): it reads only the session, whose state says setup is pending.
     'loading' renders nothing — the boot /v1/config fetch settles in tens of
     ms on localhost, and holding blank beats flashing the shell at a fresh
     install. A daemon outage resolves to 'complete' (fail-soft shell), never
     to a false first-run greeting. -->
<!-- Fail-closed gate after an archive switch whose daemon generation could not
     be proven (ADR 0071). OUTSIDE the route conditional so it covers every
     branch — the full-window Map tab included, which has no shell chrome. -->
<ArchiveSwitchGate />

<!-- Everything under the gate is INERT while it shows (review P2): no click,
     no focus, no keyboard reach into the covered controls — the window-level
     shortcuts are refused at their seams. -->
<div inert={archivesState.switchUnresolved}>
    {#if setup.status === 'loading'}
        <Toasts />
    {:else if setupGateOpen() && router.view !== 'map'}
        <!-- The setup card replaces the shell, so a default-change gate's
             recovery control must show here too (W-0024 slice 5b). -->
        <DefaultChangeBanner />
        <SetupCard />
        <Toasts />
    {:else if router.view !== 'map' && recoveryGate() === 'loading'}
        <!-- The session's state has not been read on this load: hold blank, as
             the first-run gate does, so the workspace is never shown ahead of a
             question it would have to give way to. -->
        <Toasts />
    {:else if recoveryOwnsWindow()}
        <!-- Nothing of the workspace: no rail, no header, no Settings (operator
             ruling 2026-11-23). The FT8 view is not mounted, so this page opens
             no FT8 event stream and has no presence in FT8. -->
        <RecoveryCard />
        <Toasts />
    {:else if router.view === 'map'}
        <!-- In a first run too, with no setup card and so no way into Settings and
         the shell: the Map says what the session's state says, and follows it
         when setup is finished in the main window (codex-303). -->
        <!-- Full-window, no shell chrome: the map opens in its OWN tab (second
         monitor) from the Session tile, so sidebar/header would be dead
         weight here. Lazy import = its own chunk (ADR 0044 code-splitting):
         the bundled basemap + d3-geo never load unless the map is opened. -->
        {#await import('./lib/map/MapView.svelte') then mapModule}
            <mapModule.default />
        {/await}
    {:else}
        <Sidebar />

        <!-- System messages (info/warn/error) — single mount, fixed overlay, never
         reflows the working surface. Pushed via lib/ui/toasts.svelte.ts. -->
        <Toasts />

        <div class="content-wrap flex h-screen flex-col pl-[var(--sidebar-w)]">
            <Header />
            <TxAlarmBanner />
            <DefaultChangeBanner />
            <DriveAlarmBanner />
            <DriveMonitorNotice />
            <!-- main is the horizontal (and vertical) scroll container. Its width is
             bounded by the rail offsets (content-wrap pl/pr), so a min-width card
             scrolls WITHIN it and the fixed rails can't scroll over the card. -->
            <main class="flex-1 overflow-auto bg-canvas">
                <div class="p-4 sm:p-6 lg:p-8">
                    {#if router.view === 'operate'}
                        <Operate />
                    {:else if router.view === 'logbook'}
                        {#await import('./lib/logbook/Logbook.svelte') then logbookModule}
                            <logbookModule.default />
                        {/await}
                    {:else if router.view === 'events'}
                        <!-- Station Events (W-0020): its own chunk like the Logbook; the
                         durable history the header's slide-over used to show. -->
                        {#await import('./lib/events/StationEvents.svelte') then eventsModule}
                            <eventsModule.default />
                        {/await}
                    {:else if router.view === 'config'}
                        {#await import('./lib/config/Settings.svelte') then settingsModule}
                            <settingsModule.default />
                        {/await}
                    {/if}
                </div>
            </main>
        </div>
    {/if}
</div>
