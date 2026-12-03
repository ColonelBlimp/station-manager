// W-0029 part 7, E: the Map window in the real shell, against a synthetic install and a TLS
// fixture that answers as smd does with its operating-client check and its admission on. Never
// smd and never the station: a temporary SM_WORKING_DIR, a synthetic identity and credential
// made per run, an ephemeral loopback port, a temporary profile. The fixture serves a page at
// /, the Map's at /map and another at /other, each saying which it is.
//
// It proves, in order:
//  1. (E1) the main page asks for the Map with a link that opens a new window, and the shell
//     opens one window, on the Map's own address, whatever the link carried;
//  2. (E4) asked for again, there is still one, and it is not loaded again;
//  3. (E1, E2) every other request for a window is refused, from either window; an https
//     address off the origin goes to the browser, and nothing else does;
//  4. (E2) the Map window has the main window's protections: its preferences, no Node, the
//     permissions refused by the shell's handlers, the credential and the app lifetime on its
//     requests, a request off the origin cancelled;
//  5. (E3) it stays the Map: another page of the origin is refused, an address off it goes to
//     the browser, its own reload is allowed; a load that fails waits, and the Map comes back
//     on /map when the daemon answers, with the main window untouched;
//  6. (E5) a daemon restart: the two windows share one admission, and the Map comes back;
//  7. (E6, E5, E8) closed by itself, only the Map goes: no exit, no disarm, no admission; asked
//     for again it opens afresh, with no admission, at the main window's size and not the size
//     it was closed at. The main window's size, not 1400x900 as such: both are made from the
//     same options, and a screen smaller than that holds every window to its own size (hosted
//     CI on 2b51dc77 opened the Map at 1280x900).
// PASSES only if every check holds. Run: npm run check:map-shell (xvfb-run -a without a display).
import { randomBytes } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { BrowserWindow, screen } from 'electron';
import { startHarness } from '../harness/server.mjs';
import { isWaitingPage } from '../src/waiting.mjs';
import { makeIdentity } from './identity.mjs';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const js = (win, code, ms = 8000) =>
    Promise.race([
        win.webContents.executeJavaScript(code, true),
        new Promise((_r, reject) =>
            setTimeout(() => reject(new Error(`page call timed out: ${code.slice(0, 60)}`)), ms)
        ),
    ]);

async function until(pred, what, timeout = 12000) {
    const end = Date.now() + timeout;
    while (Date.now() < end) {
        try {
            const v = await pred();
            if (v) return v;
        } catch {
            /* the page is loading */
        }
        await sleep(100);
    }
    throw new Error(`timed out waiting for ${what}`);
}

const ADMISSION = '/v1/app/lifetime';

/** A synthetic install with a valid identity and credential, and the fixture up at the app
 *  port, requiring that credential and an admission, as smd does with its check on. */
export async function setupMapShell() {
    const base = fs.mkdtempSync(path.join(os.tmpdir(), 'sm-map-shell-'));
    const wd = path.join(base, 'sm');
    fs.mkdirSync(wd, { mode: 0o700 });
    const G = makeIdentity('genuine');
    const genuine = await startHarness({ up: true, tls: G, tag: 'genuine' });
    fs.writeFileSync(
        path.join(wd, 'config.json'),
        JSON.stringify({ server: { app_port: genuine.port } }),
        { mode: 0o600 }
    );
    const idDir = path.join(wd, 'desktop-identity');
    fs.mkdirSync(idDir, { mode: 0o700 });
    fs.writeFileSync(path.join(idDir, 'key.pem'), G.key, { mode: 0o600 });
    fs.writeFileSync(path.join(idDir, 'cert.pem'), G.cert, { mode: 0o644 });
    const credDir = path.join(wd, 'desktop-credential');
    fs.mkdirSync(credDir, { mode: 0o700 });
    const credential = randomBytes(32).toString('base64url');
    fs.writeFileSync(path.join(credDir, 'credential'), credential, { mode: 0o600 });
    genuine.state.requireCredential = credential;
    return {
        env: { SM_WORKING_DIR: wd, HOME: os.homedir() },
        cleanup: async () => {
            await genuine.stop();
            fs.rmSync(base, { recursive: true, force: true }); // exactly the path this run made
        },
        run: (ctx) => runMapShell({ ...ctx, genuine, credential }),
    };
}

async function runMapShell({ launched, externalOpened, permissionAsks, genuine, credential }) {
    const checks = [];
    const check = (name, ok, detail = '') => checks.push({ name, ok: Boolean(ok), detail });
    const adm = genuine.state.admission;
    const pathname = (r) => new URL(r.url, 'http://x').pathname;
    const served = (p, method = 'GET') =>
        genuine.requests.filter((r) => r.method === method && pathname(r) === p);
    const admissions = () => served(ADMISSION, 'POST').length;
    const pageOf = (win) =>
        js(win, `document.querySelector('[data-sm-fixture]')?.dataset.path ?? ''`);
    const windows = () => BrowserWindow.getAllWindows().filter((w) => !w.isDestroyed()).length;
    /** Ask for a window from a page, as a link with target="_blank" does. */
    const openFrom = (win, href) =>
        js(
            win,
            `(() => { const a = document.createElement('a'); a.href = ${JSON.stringify(href)};
               a.target = '_blank'; a.rel = 'noopener'; document.body.append(a); a.click(); a.remove(); return true; })()`
        );
    let processes = 1;
    /** A new daemon process, as a restart makes one: a new marker, and nothing admitted. */
    const newProcess = () => {
        processes += 1;
        adm.instance = `fixture-genuine-${processes}`;
        adm.generation = 0;
        adm.current = null;
        adm.retired.clear();
    };

    try {
        const main = launched.win;
        const maps = launched.maps;
        const L = launched.lifetime;
        await until(async () => (await pageOf(main)) === '/', 'the main page');
        const origin = launched.target.origin;
        const mapAddress = `${origin}/map`;
        const admittedAtStart = admissions();
        check(
            'The app starts with one admission, and no Map window',
            admittedAtStart === 1 &&
                adm.current === L &&
                maps.current() === null &&
                windows() === 1,
            `admissions ${admittedAtStart}; windows ${windows()}`
        );

        // 1. (E1) The main page asks for the Map.
        const mainSize = main.getSize(); // the same options as the Map's; never resized here
        await openFrom(main, '/map?x=1#arc');
        const map = await until(() => maps.current(), 'the Map window');
        await until(async () => (await pageOf(map)) === '/map', 'the Map page');
        const freshSize = map.getSize(); // for step 7
        check(
            "Asked for from the main page, the shell opens the Map window on the Map's own address, whatever the link carried",
            map.webContents.getURL() === mapAddress && windows() === 2,
            `${map.webContents.getURL()}; windows ${windows()}`
        );

        // 2. (E4) Asked for again.
        const mapLoads = served('/map').length;
        await openFrom(main, '/map');
        await js(main, `window.open('/map'); true`);
        await sleep(800);
        check(
            'Asked for again, there is still one Map window, and it is not loaded again',
            maps.current() === map && windows() === 2 && served('/map').length === mapLoads,
            `windows ${windows()}; loads ${mapLoads} -> ${served('/map').length}`
        );

        // 3. (E1, E2) Every other request for a window is refused, from either window.
        const externalBefore = externalOpened.length;
        const otherBefore = served('/other').length;
        await openFrom(main, '/other');
        await js(main, `window.open('https://example.org/qrz'); true`);
        await js(main, `window.open('http://example.org/plain'); true`);
        await js(map, `window.open('/map'); true`);
        await openFrom(map, '/map');
        await js(map, `window.open('/'); true`);
        await js(map, `window.open('https://example.org/from-map'); true`);
        await js(map, `window.open('http://example.org/plain-from-map'); true`);
        await sleep(800);
        check(
            'Every other request for a window is refused, from either window; the Map asks for no Map',
            windows() === 2 &&
                maps.current() === map &&
                served('/other').length === otherBefore &&
                served('/map').length === mapLoads,
            `windows ${windows()}`
        );
        check(
            'From either window only an https address off the origin goes to the browser',
            JSON.stringify(externalOpened.slice(externalBefore)) ===
                JSON.stringify(['https://example.org/qrz', 'https://example.org/from-map']),
            JSON.stringify(externalOpened.slice(externalBefore))
        );

        // 4. (E2) The main window's protections.
        const prefs = map.webContents.getLastWebPreferences();
        check(
            "The Map's preferences: sandbox on, context isolation on, Node integration off, no webview",
            prefs.sandbox === true &&
                prefs.contextIsolation === true &&
                prefs.nodeIntegration === false &&
                prefs.webviewTag === false,
            JSON.stringify(prefs)
        );
        const nodeGlobals = await js(
            map,
            `[typeof require, typeof process, typeof module, typeof Buffer].join(',')`
        );
        check(
            'The Map sees no Node globals',
            nodeGlobals === 'undefined,undefined,undefined,undefined',
            nodeGlobals
        );
        const asksBefore = permissionAsks.length;
        const perms = await js(
            map,
            `(async () => ({
                notify: await Notification.requestPermission(),
                geo: (await navigator.permissions.query({ name: 'geolocation' })).state,
            }))()`
        );
        const asked = permissionAsks.slice(asksBefore);
        check(
            "In the Map, notifications and geolocation are refused, by the shell's handlers",
            perms.notify === 'denied' &&
                perms.geo === 'denied' &&
                asked.some((a) => a.kind === 'request' && a.permission === 'notifications') &&
                asked.some((a) => a.kind === 'check' && a.permission === 'geolocation'),
            JSON.stringify({ perms, asked })
        );
        const echo = await js(
            map,
            `fetch('/api/echo?m=map-1', { cache: 'no-store' }).then((r) => r.json()).then((j) => j.m)`
        );
        const fromMap = genuine.requests.filter(
            (r) => pathname(r) === '/map' || r.url === '/api/echo?m=map-1'
        );
        check(
            "Every request of the Map carries the credential once and the app's lifetime once",
            echo === 'map-1' &&
                fromMap.length >= 2 &&
                fromMap.every(
                    (r) =>
                        r.cred.length === 1 &&
                        r.cred[0] === credential &&
                        r.lifetime.length === 1 &&
                        r.lifetime[0] === L
                ),
            `${fromMap.length} requests`
        );
        const blockedBefore = launched.blocked.length;
        await js(
            map,
            `fetch('https://127.0.0.1:9/x', { mode: 'no-cors' }).then(() => 'answered', () => 'refused')`
        );
        check(
            'A request of the Map off the origin is cancelled by the shell',
            launched.blocked.slice(blockedBefore).some((u) => u.startsWith('https://127.0.0.1:9/')),
            JSON.stringify(launched.blocked.slice(blockedBefore))
        );

        // 5. (E3) It stays the Map.
        const externalNav = externalOpened.length;
        await js(map, `location.href = ${JSON.stringify(origin + '/other')}; true`);
        await js(map, `location.href = 'https://example.org/nav'; true`);
        await sleep(800);
        check(
            'Another page of the origin is refused in the Map; an https address off it goes to the browser',
            map.webContents.getURL() === mapAddress &&
                (await pageOf(map)) === '/map' &&
                served('/other').length === otherBefore &&
                JSON.stringify(externalOpened.slice(externalNav)) ===
                    JSON.stringify(['https://example.org/nav']),
            `${map.webContents.getURL()}; ${JSON.stringify(externalOpened.slice(externalNav))}`
        );
        const loadsBeforeReload = served('/map').length;
        await js(map, `location.replace(location.href.split('#')[0]); true`);
        await until(() => served('/map').length > loadsBeforeReload, 'the Map to reload');
        await until(async () => (await pageOf(map)) === '/map', 'the Map page after its reload');
        check(
            'The Map reloads itself as its page does, by navigating to its own address',
            map.webContents.getURL() === mapAddress
        );

        // A redirect of the Map to another page of the origin is not followed (codex-309): the
        // page it names is never asked for, and the Map comes back on /map.
        const otherBeforeRedirect = served('/other').length;
        const loadsBeforeRedirect = served('/map').length;
        genuine.state.redirectMap = '/other';
        await js(map, `location.replace(location.href.split('#')[0]); true`).catch(() => {});
        // Either the Map is back on /map after the refused redirect, or it followed it.
        await until(
            async () => {
                const shows = await pageOf(map);
                return (
                    shows === '/other' ||
                    (served('/map').length > loadsBeforeRedirect + 1 && shows === '/map')
                );
            },
            'the Map back on /map after the redirect, or on the page it named',
            20000
        );
        check(
            'A redirect of the Map to another page of the origin is not followed, and the Map comes back on /map',
            genuine.state.redirectMap === null &&
                served('/other').length === otherBeforeRedirect &&
                map.webContents.getURL() === mapAddress,
            `/other served ${served('/other').length - otherBeforeRedirect}; ${map.webContents.getURL()}`
        );

        const mainLoads = served('/').length;
        const mainUrl = main.webContents.getURL();
        await genuine.stop();
        await js(map, `location.replace(location.href.split('#')[0]); true`).catch(() => {});
        await until(() => isWaitingPage(map.webContents.getURL()), "the Map's waiting page");
        check('A load of the Map that fails shows the waiting page in the Map', true);
        await genuine.start();
        await until(async () => (await pageOf(map)) === '/map', 'the Map back on /map', 20000);
        check(
            'When the daemon answers, the Map comes back on /map, with no admission, and the main window is untouched',
            map.webContents.getURL() === mapAddress &&
                admissions() === admittedAtStart &&
                main.webContents.getURL() === mainUrl &&
                served('/').length === mainLoads,
            `admissions ${admissions()}; main ${main.webContents.getURL()}`
        );

        // 6. (E5) A daemon restart: one admission for both windows.
        await genuine.stop();
        newProcess();
        await js(map, `location.replace(location.href.split('#')[0]); true`).catch(() => {});
        await until(() => isWaitingPage(map.webContents.getURL()), "the Map's waiting page");
        const sinceRestart = genuine.requests.length;
        await genuine.start();
        await until(
            async () => (await pageOf(map)) === '/map',
            'the Map back after the restart',
            20000
        );
        const after = genuine.requests.slice(sinceRestart);
        const admitAt = after.findIndex((r) => r.method === 'POST' && pathname(r) === ADMISSION);
        const mapAt = after.findIndex((r) => r.method === 'GET' && pathname(r) === '/map');
        check(
            'After a daemon restart the Map is loaded again only once the app is admitted to the new process, as the main window is',
            admitAt !== -1 && mapAt > admitAt && adm.current === L,
            after.map((r) => `${r.method} ${pathname(r)}`).join(', ')
        );
        // The main page's next request carries the new process's marker: the admission
        // already made serves it.
        await js(
            main,
            `fetch('/api/echo?m=main-1', { cache: 'no-store' }).then((r) => r.status, () => 0)`
        );
        await sleep(500);
        check(
            'The two windows share that one admission, and the Map is back on /map',
            admissions() === admittedAtStart + 1 &&
                adm.current === L &&
                map.webContents.getURL() === mapAddress &&
                main.webContents.getURL() === mainUrl,
            `admissions ${admittedAtStart} -> ${admissions()}`
        );

        // 7. (E6, E5, E8) Closed by itself.
        const admittedBefore = admissions();
        const mainLoadsBefore = served('/').length;
        // Another size this screen allows (codex-314): the minimum height if the Map opened
        // taller, a taller one if it opened at the minimum. The size the wait sees is the one
        // it is closed at; if none comes, this screen cannot tell a new Map from this one.
        const [, minHeight] = map.getMinimumSize();
        map.setSize(freshSize[0], freshSize[1] > minHeight ? minHeight : minHeight + 100);
        const closedSize = await until(() => {
            const now = map.getSize();
            return now.join() !== freshSize.join() && now;
        }, 'the Map to take another size');
        map.close();
        await until(() => maps.current() === null, 'the Map to close');
        await sleep(500);
        check(
            'Closed by itself, only the Map goes: the main window stays as it was, and nothing is sent',
            windows() === 1 &&
                !main.isDestroyed() &&
                main.webContents.getURL() === mainUrl &&
                served('/').length === mainLoadsBefore &&
                served('/v1/operating-session/exit', 'POST').length === 0 &&
                served('/v1/ft8/tx/arm', 'POST').length === 0 &&
                admissions() === admittedBefore,
            `windows ${windows()}`
        );
        await openFrom(main, '/map');
        const again = await until(() => maps.current(), 'the Map opened again');
        await until(async () => (await pageOf(again)) === '/map', 'the Map page again');
        const size = again.getSize();
        const area = screen.getPrimaryDisplay().workAreaSize;
        check(
            "Asked for again, the Map opens afresh with no admission, at the main window's size and not the size it was closed at",
            again !== map &&
                again.webContents.getURL() === mapAddress &&
                admissions() === admittedBefore &&
                freshSize.join() === mainSize.join() &&
                size.join() === mainSize.join() &&
                size.join() !== closedSize.join(),
            `size ${size.join('x')}; first ${freshSize.join('x')}; main ${mainSize.join('x')}; closed at ${closedSize.join('x')}; screen ${area.width}x${area.height}; admissions ${admissions()}`
        );
    } catch (e) {
        check('Scenario completed', false, e.message);
    }

    for (const c of checks) {
        console.log(`  ${c.ok ? 'ok  ' : 'FAIL'} ${c.name}${c.detail ? ` — ${c.detail}` : ''}`);
    }
    const ok = checks.every((c) => c.ok);
    console.log(ok ? `MAP-SHELL PASS (${checks.length} checks)` : 'MAP-SHELL FAIL');
    return ok;
}
