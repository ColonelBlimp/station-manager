// The Map window (W-0029 part 7, E; ADR 0102 ruling 2; W-0027 A2's first piece).
//
// The page asks for the Map with an ordinary link to /map that would open a new window
// (Sidebar.svelte). The shell owns windows: the main window's new-window handler refuses
// every request as a window, and for the Map opens the shell's one Map window, or brings it
// forward. What the Map window loads is always its own address on the pinned origin, never
// the address asked for. It is made in the launch's own session, so the pin, the request
// filter, the credential with the app lifetime and the marker watch hold for it unchanged
// (launch.mjs). Its own guards are the main window's, with one more: it stays the Map.
//
// Electron is not loaded here: the window is made by `create`, so the rules are tested with
// fake windows (test/mapwindow.test.mjs).
import { onOrigin } from './hardening.mjs';
import { traceWindow } from './trace.mjs';
import { returnToWaitingOnFailure } from './waiting.mjs';

export const MAP_PATH = '/map';

/** True when url is the Map on the served origin: the path /map, on the origin's own scheme
 *  (not its WebSocket partner, and never a downgrade). A query or a fragment does not matter. */
export function isMapAddress(url, origin) {
    if (!origin || !onOrigin(url, origin)) return false;
    let u;
    try {
        u = new URL(url);
    } catch {
        return false;
    }
    return u.protocol === new URL(origin).protocol && u.pathname === MAP_PATH;
}

/**
 * A window's new-window handler. Every request is refused as a window (the shell owns them).
 * An address off the origin is handed to `openExternal`, which passes only https. A window
 * given `onMapRequested` (the main window alone) asks for the Map with a request for it.
 */
export function windowOpenHandler({ originOf, openExternal, onMapRequested }) {
    return ({ url }) => {
        const origin = originOf();
        if (onMapRequested && isMapAddress(url, origin)) onMapRequested();
        else if (!onOrigin(url, origin)) openExternal(url);
        return { action: 'deny' };
    };
}

/**
 * The shell's one Map window. `open()` makes it, or brings the one there is forward, and
 * returns it (null while no origin is fixed). `current()` is the one open, or null. `hide`,
 * `show` and `destroy` act on it when there is one (the app's close, bothWindows).
 *
 *   origin        () => the pinned origin, or null
 *   create        () => a new window, with the main window's options (launch.mjs)
 *   openExternal  the browser, for an https address off the origin (externalOpener)
 *   admit         the launch's one admission (admission.mjs, admitNow): the waiting loop takes
 *                 it before it loads the Map again, so after a daemon restart both windows
 *                 share one admission; for a lifetime already current it only reads
 */
export function mapWindows({ origin, create, openExternal, admit, trace = traceWindow }) {
    let win = null;
    const current = () => (win && !win.isDestroyed() ? win : null);
    return {
        open() {
            const shown = current();
            if (shown) {
                if (shown.isMinimized()) shown.restore();
                shown.show();
                shown.focus();
                return shown;
            }
            const o = origin();
            if (!o) return null;
            // Held until the next one is made: a closed window is destroyed, and current()
            // asks that, so nothing has to be cleared when it closes.
            const w = create();
            win = w;
            const wc = w.webContents;
            // It stays the Map: its page reloads by navigating to its own address
            // (reloadPage), and no other page of the origin is loaded into it, by a
            // navigation here or by a redirect below (codex-309).
            wc.on('will-navigate', (e, url) => {
                if (isMapAddress(url, o)) return;
                e.preventDefault();
                if (!onOrigin(url, o)) openExternal(url);
            });
            wc.on('will-attach-webview', (e) => e.preventDefault());
            wc.setWindowOpenHandler(windowOpenHandler({ originOf: () => o, openExternal }));
            trace(wc, () => o);
            const address = o + MAP_PATH;
            returnToWaitingOnFailure(w, address, o, {
                admit,
                follows: (url) => isMapAddress(url, o),
            });
            void w.loadURL(address).catch(() => {});
            return w;
        },
        current,
        hide: () => current()?.hide(),
        show: () => current()?.show(),
        destroy: () => current()?.destroy(),
    };
}

/**
 * The close flow's window (closing.mjs, closeFlow): the main window and the Map together. A
 * confirmed close hides both, a close given back shows both, and the close's end destroys both,
 * the Map first, so that no Map is left with the app's main window gone.
 */
export function bothWindows(main, maps) {
    const alive = () => !main.isDestroyed();
    return {
        hide: () => {
            maps.hide();
            if (alive()) main.hide();
        },
        show: () => {
            maps.show();
            if (alive()) main.show();
        },
        destroy: () => {
            maps.destroy();
            if (alive()) main.destroy();
        },
    };
}
