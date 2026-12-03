// The main window (ADR 0102 rulings 2 and 3; W-0027 A1).
//
// Renderers are sandboxed and context-isolated, with no Node and no webview. A page
// cannot create windows (the shell owns them) or navigate away from the served origin.
// An external address goes to the default browser, and only when it is https. The main
// window's page may ask for the Map, which the shell opens in a window of its own
// (W-0029 part 7, E; mapwindow.mjs).
import { fileURLToPath } from 'node:url';
import { BrowserWindow, nativeImage } from 'electron';
import { onOrigin } from './hardening.mjs';
import { windowOpenHandler } from './mapwindow.mjs';
import { traceWindow } from './trace.mjs';

export const MAIN_MIN = { width: 1024, height: 640 };
// The window icon (title bar and window switcher under X11/XWayland): the SPA's
// logo.svg rendered to 256x256. Launcher and native-Wayland icons come with the
// package (W-0027 D1).
export const ICON_PATH = fileURLToPath(new URL('../assets/icon.png', import.meta.url));

// Kept where Electron is not loaded, so the unit tests can use it (W-0029 part 7, E).
export { externalOpener } from './hardening.mjs';

/** The main window's construction options (exported so the A1 check reads exactly what
 *  createMainWindow uses). */
export function mainWindowOptions({ offscreen, partition }) {
    return {
        width: 1400,
        height: 900,
        minWidth: MAIN_MIN.width,
        minHeight: MAIN_MIN.height,
        title: 'Station Manager',
        show: !offscreen,
        webPreferences: {
            sandbox: true,
            contextIsolation: true,
            nodeIntegration: false,
            webviewTag: false,
            spellcheck: false,
            offscreen,
            // A separate session (its own verifier, pin and origin) only for a test that needs
            // a second, freshly started window (W-0027 C1d); otherwise the default session.
            ...(partition ? { partition } : {}),
        },
        icon: nativeImage.createFromPath(ICON_PATH),
    };
}

/** `origin` is the served origin, or a function read on use (W-0027 C1d). `onMapRequested`
 *  is called when the page asks for the Map (W-0029 part 7, E; mapwindow.mjs). */
export function createMainWindow({ origin, offscreen, openExternal, partition, onMapRequested }) {
    const originOf = typeof origin === 'function' ? origin : () => origin;
    const win = new BrowserWindow(mainWindowOptions({ offscreen, partition }));
    win.webContents.on('will-navigate', (e, url) => {
        if (onOrigin(url, originOf())) return;
        e.preventDefault();
        openExternal(url);
    });
    win.webContents.on('will-attach-webview', (e) => e.preventDefault());
    traceWindow(win.webContents, originOf); // W-0027 D1: the start-up trace
    win.webContents.setWindowOpenHandler(
        windowOpenHandler({ originOf, openExternal, onMapRequested })
    );
    return win;
}
