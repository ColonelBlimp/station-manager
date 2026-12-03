// The Map window (W-0029 part 7, E; ADR 0102 ruling 2). Its rules, with fake windows:
// Electron is not loaded. What only the real shell shows (the window's preferences, the
// session's protections, a failed load, a daemon restart) is the scenarios' (check:map-shell,
// check:map).
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { test } from 'node:test';
import { bothWindows, isMapAddress, mapWindows, windowOpenHandler } from '../src/mapwindow.mjs';
import { externalOpener } from '../src/hardening.mjs';
import { isWaitingPage } from '../src/waiting.mjs';

const ORIGIN = 'https://127.0.0.1:8443';
const MAP = `${ORIGIN}/map`;

test('the Map is the path /map on the origin, on its own scheme only', () => {
    for (const url of [MAP, `${MAP}?x=1`, `${MAP}#arc`, `${ORIGIN}/map?x=1#y`]) {
        assert.equal(isMapAddress(url, ORIGIN), true, url);
    }
    for (const url of [
        `${ORIGIN}/`,
        `${ORIGIN}/map/`,
        `${ORIGIN}/mapx`,
        `${ORIGIN}/maps`,
        `${ORIGIN}/logbook`,
        `${ORIGIN}/manual/map`,
        'wss://127.0.0.1:8443/map', // the origin's WebSocket partner: a stream, not a page
        'http://127.0.0.1:8443/map', // never a downgrade
        'https://127.0.0.1:8444/map',
        'https://localhost:8443/map',
        'https://example.org/map',
        'not an address',
        '/map',
    ]) {
        assert.equal(isMapAddress(url, ORIGIN), false, url);
    }
    assert.equal(isMapAddress(MAP, null), false, 'no origin fixed yet: nothing is the Map');
});

/** A handler and what it did: Map requests, and addresses handed to the browser. */
function handler({ withMap }) {
    const asked = [];
    const external = [];
    const h = windowOpenHandler({
        originOf: () => ORIGIN,
        openExternal: externalOpener((url) => external.push(url)),
        ...(withMap ? { onMapRequested: () => asked.push('map') } : {}),
    });
    return { h, asked, external };
}

test('the main window asks for the Map with a request for /map, and every request is refused as a window', () => {
    const { h, asked, external } = handler({ withMap: true });
    for (const url of [MAP, `${MAP}?x=1#y`]) assert.deepEqual(h({ url }), { action: 'deny' });
    assert.deepEqual(asked, ['map', 'map']);
    for (const url of [`${ORIGIN}/`, `${ORIGIN}/logbook`, 'http://127.0.0.1:8443/map']) {
        assert.deepEqual(h({ url }), { action: 'deny' }, url);
    }
    assert.deepEqual(h({ url: 'https://example.org/qrz' }), { action: 'deny' });
    assert.deepEqual(h({ url: 'http://example.org/qrz' }), { action: 'deny' });
    assert.deepEqual(asked, ['map', 'map'], 'no other request opens the Map');
    // Off the origin to the browser, https only: not the http example, and not the Map's
    // downgraded address, which is off the origin and http.
    assert.deepEqual(external, ['https://example.org/qrz']);
});

test('a window that cannot ask for the Map refuses it too, and opens nothing for it', () => {
    const { h, asked, external } = handler({ withMap: false });
    assert.deepEqual(h({ url: MAP }), { action: 'deny' });
    assert.deepEqual(asked, []);
    assert.deepEqual(external, [], 'the Map is on the origin: never handed to the browser');
});

// A window as the controller uses it: its events, its contents' events, and what was done.
class FakeWindow extends EventEmitter {
    constructor(options) {
        super();
        this.options = options;
        this.done = [];
        this.destroyed = false;
        this.minimized = false;
        this.openHandler = null;
        const wc = new EventEmitter();
        wc.setWindowOpenHandler = (fn) => (this.openHandler = fn);
        wc.getURL = () => this.url ?? '';
        wc.getOSProcessId = () => 1;
        wc.session = { fetch: async () => ({ status: 503 }) };
        this.webContents = wc;
    }
    loadURL(url) {
        this.url = url;
        this.done.push(`load ${url}`);
        return Promise.resolve();
    }
    isDestroyed() {
        return this.destroyed;
    }
    isMinimized() {
        return this.minimized;
    }
    restore() {
        this.minimized = false;
        this.done.push('restore');
    }
    show() {
        this.done.push('show');
    }
    hide() {
        this.done.push('hide');
    }
    focus() {
        this.done.push('focus');
    }
    destroy() {
        if (this.destroyed) return;
        this.destroyed = true;
        this.done.push('destroy');
        this.emit('closed');
    }
    /** The operator closes it. */
    close() {
        this.destroy();
    }
}

function maps({ origin = ORIGIN } = {}) {
    const made = [];
    const external = [];
    const m = mapWindows({
        origin: () => origin,
        create: () => {
            const w = new FakeWindow();
            made.push(w);
            return w;
        },
        openExternal: externalOpener((url) => external.push(url)),
        trace: () => {},
    });
    return { m, made, external };
}

test('opened, the Map window loads the Map from the origin, whatever address was asked for', () => {
    const { m, made } = maps();
    const w = m.open();
    assert.equal(made.length, 1);
    assert.equal(w, made[0]);
    assert.deepEqual(w.done, [`load ${MAP}`]);
    assert.equal(m.current(), w);
});

test('there is at most one: asked for again, it is brought forward, restored if minimised', () => {
    const { m, made } = maps();
    const w = m.open();
    w.done.length = 0;
    assert.equal(m.open(), w);
    assert.deepEqual(w.done, ['show', 'focus']);
    w.minimized = true;
    w.done.length = 0;
    assert.equal(m.open(), w);
    assert.deepEqual(w.done, ['restore', 'show', 'focus']);
    assert.equal(made.length, 1, 'no second window');
});

test('closed, it is gone, and asked for again it is made afresh', () => {
    const { m, made } = maps();
    const first = m.open();
    first.close();
    assert.equal(m.current(), null);
    const second = m.open();
    assert.notEqual(second, first);
    assert.equal(made.length, 2);
    assert.deepEqual(second.done, [`load ${MAP}`]);
});

test('with no origin fixed nothing is opened', () => {
    const { m, made } = maps({ origin: null });
    assert.equal(m.open(), null);
    assert.equal(made.length, 0);
});

test('it stays the Map: a navigation to /map is allowed, any other refused, off the origin to the browser over https', () => {
    const { m, external } = maps();
    const w = m.open();
    const navigate = (url) => {
        let prevented = false;
        w.webContents.emit('will-navigate', { preventDefault: () => (prevented = true) }, url);
        return prevented ? 'refused' : 'allowed';
    };
    assert.equal(navigate(MAP), 'allowed', 'the page reloading itself (reloadPage)');
    assert.equal(navigate(`${MAP}?x=1`), 'allowed');
    assert.equal(navigate(`${ORIGIN}/`), 'refused');
    assert.equal(navigate(`${ORIGIN}/logbook`), 'refused');
    assert.equal(navigate('http://127.0.0.1:8443/map'), 'refused');
    assert.equal(navigate('https://example.org/qrz'), 'refused');
    assert.equal(navigate('http://example.org/qrz'), 'refused');
    assert.deepEqual(external, ['https://example.org/qrz']);
});

test('it has no window of its own: every request is refused, the Map included, and nothing is opened for it', () => {
    const { m, made, external } = maps();
    const w = m.open();
    w.done.length = 0;
    for (const url of [MAP, `${ORIGIN}/`, 'https://example.org/x']) {
        assert.deepEqual(w.openHandler({ url }), { action: 'deny' }, url);
    }
    assert.equal(made.length, 1);
    assert.deepEqual(w.done, [], 'not even brought forward by its own request');
    assert.deepEqual(external, ['https://example.org/x']);
});

test('it stays the Map through a redirect: one to another page of the origin is refused and the Map goes back to waiting', () => {
    const { m } = maps();
    const w = m.open();
    const redirect = (url, isMainFrame = true) => {
        let prevented = false;
        w.webContents.emit('will-redirect', {
            url,
            isMainFrame,
            preventDefault: () => (prevented = true),
        });
        return prevented ? 'refused' : 'followed';
    };
    w.done.length = 0;
    try {
        assert.equal(redirect(`${MAP}?x=1`), 'followed');
        assert.equal(redirect(`${ORIGIN}/logbook`, false), 'followed', 'not a frame of the page');
        assert.deepEqual(w.done, [], 'nothing loaded for a redirect that is followed');
        assert.equal(redirect(`${ORIGIN}/logbook`), 'refused');
        assert.ok(
            isWaitingPage((w.done[0] ?? '').replace(/^load /, '')),
            'the waiting page the shell made, which brings the Map back (codex-312)'
        );
        assert.equal(redirect('https://example.org/x'), 'refused', 'off the origin, as before');
    } finally {
        // Ends the waiting loop at its next turn, whatever was found: a failure must not
        // leave it running (it did, and the test run never ended).
        w.destroy();
    }
});

test('a webview is never attached to it', () => {
    const { m } = maps();
    const w = m.open();
    let prevented = false;
    w.webContents.emit('will-attach-webview', { preventDefault: () => (prevented = true) });
    assert.equal(prevented, true);
});

// The app's close (E7): the close flow's window is both windows.
function pair({ withMap }) {
    const main = new FakeWindow();
    const { m, made } = maps();
    if (withMap) m.open();
    const map = made[0] ?? null;
    if (map) map.done.length = 0;
    return { main, map, both: bothWindows(main, m) };
}

test("the close's window: hidden, shown and destroyed together; the Map first when it goes", () => {
    const { main, map, both } = pair({ withMap: true });
    both.hide();
    both.show();
    assert.deepEqual(main.done, ['hide', 'show']);
    assert.deepEqual(map.done, ['hide', 'show']);
    const order = [];
    map.once('closed', () => order.push('map'));
    main.once('closed', () => order.push('main'));
    both.destroy();
    assert.deepEqual(order, ['map', 'main']);
    assert.equal(main.isDestroyed() && map.isDestroyed(), true);
    both.hide(); // after the close, nothing is done to windows that are gone
    both.show();
    both.destroy();
    assert.deepEqual(main.done, ['hide', 'show', 'destroy']);
});

test("the close's window with no Map open is the main window alone", () => {
    const { main, both } = pair({ withMap: false });
    both.hide();
    both.show();
    both.destroy();
    assert.deepEqual(main.done, ['hide', 'show', 'destroy']);
});

test('a Map closed while the close is under way is not brought back when the close is given back', () => {
    const { main, map, both } = pair({ withMap: true });
    both.hide();
    map.close();
    both.show();
    assert.deepEqual(main.done, ['hide', 'show']);
    assert.deepEqual(map.done, ['hide', 'destroy']);
});
