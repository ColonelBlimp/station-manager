// W-0029 part 7, E9: the Map window in the real app against a REAL smd. Never the live station:
// smd is the binary named by SM_DESKTOP_SMD, run with a temporary SM_WORKING_DIR, synthetic
// data and free loopback ports, with bridge, FT8 and evidence off. Nothing is keyed and no rig
// is addressed: FT8 is off in this smd, so the close's disarm meets "no such route". The
// station's grid is a placeholder, so that arcs can be drawn.
//
// The page's own tests stub the daemon, and check:map-shell runs the shell against a fixture.
// What only this run shows is the two windows of one app against smd: that the Map the shell
// opens draws the session smd holds, as the main window's panel shows it.
//
//  1. the app starts and is admitted once; a contact is logged;
//  2. the Map is opened from the sidebar, as the operator opens it: one Map window, on /map,
//     with no admission, drawing the contact;
//  3. with both open, two more are logged in the same minute: one on another band, one with
//     no location. The contact logged is seen in both windows;
//  4. smd is stopped, a contact of the same minute is imported with `smd import` (an import
//     joins no session), and smd is started again: the app is admitted once more, for both
//     windows, and the Map is still on /map;
//  5. once their reads of the restarted smd settle the two windows agree, with smd and with
//     each other: the session id and member UUIDs each consumed are smd's; the panel shows the
//     members, the Map draws exactly those with a location and counts the one without, and
//     under the band filter draws only that band's. The import is in neither, though it is in
//     the logbook, on the Map's band and has a location;
//  6. "New session" in the main window: both windows read the new session, and the Map empties;
//  7. the Map closed by itself: the main window stays, with no question, no exit and no
//     admission; opened again from the sidebar, with no admission;
//  8. the app's close with the Map open: with a callsign typed, the question is asked, and
//     Cancel leaves both windows as they were; closed again and answered Close, the exit's
//     answer is lost, so both windows are gone BEFORE the box; Try again is acknowledged, and
//     the app quits.
// PASSES only if every check holds. Run: SM_DESKTOP_SMD=<smd> npm run check:map.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { app as electronApp, BrowserWindow } from 'electron';
import { isCloseRequest } from '../src/closing.mjs';
import { launchTrusted } from '../src/launch.mjs';
import { externalOpener } from '../src/window.mjs';
import { SESSION, WORKSPACE, answers, freePort, js, until } from './scenario-recovery.mjs';
import { managedProcess, releaseAfter } from './smd-process.mjs';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const ADMISSION = '/v1/app/lifetime';
const EXIT = '/v1/operating-session/exit';
const EMPTY = 'No contacts in this session yet.';
const QUESTION = 'Close Station Manager?';

/** smd's configuration: scenario-recovery's, with a placeholder grid for the station. */
function writeConfig(wd, data, browserPort, appPort) {
    const cfg = {
        version: 7,
        data_dir: data,
        socket_path: `127.0.0.1:${browserPort}`,
        server: { protocol: 'tcp', serve_spa: true, app_port: appPort },
        datastore: { driver: 'sqlite', path: path.join(data, 'db', 'station-manager.db') },
        setup_complete: true,
        // A placeholder, never a real station: a callsign that cannot be one, a grid at sea.
        logging_station: { station_callsign: 'N0CALL', my_gridsquare: 'JJ00' },
        bridge: { enabled: false },
        ft8: { enabled: false },
        evidence: { capture: false },
    };
    fs.writeFileSync(path.join(wd, 'config.json'), JSON.stringify(cfg), { mode: 0o600 });
}

/** One ADIF record of the scenario's own. */
const adifField = (k, v) => `<${k}:${String(v).length}>${v}`;
function record({ call, band, freq, date, time, grid }) {
    return [
        adifField('CALL', call),
        adifField('BAND', band),
        adifField('MODE', 'SSB'),
        adifField('FREQ', freq),
        adifField('QSO_DATE', date),
        adifField('TIME_ON', time),
        adifField('TIME_OFF', time),
        adifField('RST_SENT', '59'),
        adifField('RST_RCVD', '59'),
        // An import keeps the record's station callsign; a live submit is stamped with the
        // logbook's (docs/v2-design/api-endpoints.md, POST /v1/qso).
        adifField('STATION_CALLSIGN', 'N0CALL'),
        grid ? adifField('GRIDSQUARE', grid) : '',
        '<EOR>',
    ].join('');
}

// A passive observer of a page's own reads of the session and its members, as
// scenario-recovery's: it wraps the page's fetch and, for an answered read, the response's
// json(), through which the page reads the body (lib/api/_helpers.ts, readJsonBody). So what
// is recorded is what the page CONSUMED, with the daemon instance that answered it. It sends
// nothing; the scenario's own queries go round it (window.__smRealFetch).
const WATCH_READS = `(() => {
    if (window.__smSeen !== undefined) return true;
    const real = window.fetch.bind(window);
    window.__smRealFetch = real;
    window.__smSeen = { session: null, members: null };
    window.fetch = async (...args) => {
        const response = await real(...args);
        const url = typeof args[0] === 'string' ? args[0] : (args[0]?.url ?? '');
        const p = new URL(url, location.href).pathname;
        if (!response.ok || (p !== '/v1/operating-session' && p !== '/v1/operating-session/members')) {
            return response;
        }
        const instance = response.headers.get('x-sm-daemon-instance') ?? '';
        const json = response.json.bind(response);
        response.json = async () => {
            const body = await json();
            if (p === '/v1/operating-session') {
                window.__smSeen.session = { id: body?.session?.id ?? null, instance };
            } else {
                window.__smSeen.members = { id: body?.session_id ?? null, instance,
                    uuids: (body?.members ?? []).map((m) => m.uuid).sort() };
            }
            return body;
        };
        return response;
    };
    return true;
})()`;
const SEEN = `window.__smSeen`;
const INSTANCE = `(window.__smRealFetch ?? fetch)('/v1/version', { cache: 'no-store' })
    .then((r) => r.headers.get('x-sm-daemon-instance') ?? '')`;
// smd's members of the open session, asked by the scenario itself.
const MEMBERS = `(window.__smRealFetch ?? fetch)('/v1/operating-session/members', { cache: 'no-store' })
    .then((r) => r.json())`;
// The read the Map made before it followed the session (lib/map/mapData.svelte.ts before
// 859f1272): the logbook's contacts, newest first, back to the edge of a window of hours.
const LOGBOOK = `(async () => {
    const read = window.__smRealFetch ?? fetch;
    const config = await (await read('/v1/config', { cache: 'no-store' })).json();
    const r = await read('/v1/logbook/' + config.default_logbook.id + '/qso?limit=50', { cache: 'no-store' });
    return (await r.json()).items;
})()`;

// In the main page: press the first button with exactly this text, or this title.
const press = (label) =>
    `(() => { const b = [...document.querySelectorAll('button')].find((x) =>
        x.textContent.trim() === ${JSON.stringify(label)} || x.getAttribute('title') === ${JSON.stringify(label)});
        if (!b || b.disabled) return false; b.click(); return true; })()`;
// The sidebar's Map link, clicked as the operator clicks it.
const OPEN_MAP = `(() => { const a = document.querySelector('a[target="_blank"][href$="/map"]');
    if (!a) return false; a.click(); return true; })()`;
// What the Session panel shows: its heading and the callsigns of its rows.
const PANEL = `(() => {
    const text = (e) => (e ? e.textContent.replace(/\\s+/g, ' ').trim() : '');
    const heading = [...document.querySelectorAll('h3')].find((e) => /^Session \\(/.test(text(e)));
    const card = heading ? heading.closest('.card') : null;
    return {
        heading: text(heading),
        calls: card ? [...card.querySelectorAll('tbody tr td:nth-child(2)')].map(text).sort() : [],
        empty: text(document.querySelector('[data-testid="session-empty"]')),
    };
})()`;
// What the Map shows: the members its arcs are drawn for, its count and what it says.
const MAP = `(() => {
    const text = (e) => (e ? e.textContent.replace(/\\s+/g, ' ').trim() : '');
    return {
        keys: [...document.querySelectorAll('[data-testid="arc"]')].map((a) => a.dataset.key).sort(),
        count: text(document.querySelector('[data-testid="map-count"]')),
        said: [...document.querySelectorAll('[data-testid="map-state"]')].map(text).join(' '),
    };
})()`;
const pickBand = (b) => `(() => { const s = document.querySelector('header select');
    s.value = ${JSON.stringify(b)}; s.dispatchEvent(new Event('change', { bubbles: true })); return s.value; })()`;
// One contact logged live, as the page's own submit sends it: to the default logbook the page
// asserts (X-SM-Default-Logbook), so smd puts it in the session (internal/api/default_guard.go).
const logLive = (adif) => `(async () => {
    const version = await (await fetch('/v1/version', { cache: 'no-store' })).json();
    const config = await (await fetch('/v1/config', { cache: 'no-store' })).json();
    const r = await fetch('/v1/qso?logbook=' + config.default_logbook.id, { method: 'POST',
        headers: { 'Content-Type': 'application/x-adif', 'X-SM-Archive-Id': version.archive.id,
            'X-SM-Default-Logbook': version.archive.default_logbook_uuid },
        body: ${JSON.stringify(adif)} });
    const body = await r.json().catch(() => ({}));
    return { status: r.status, uuid: body.uuid ?? '', code: body.code ?? '' };
})()`;
// A callsign typed into the main page's entry field (scenario-close.mjs).
const TYPE_A_CALL = `(() => { const f = document.querySelector('#lc-call');
    f.focus(); f.value = 'K1ABC'; f.dispatchEvent(new Event('input', { bubbles: true }));
    return document.documentElement.getAttribute('data-sm-close-entry'); })()`;

export async function runMap() {
    const checks = [];
    const check = (name, ok, detail = '') => checks.push({ name, ok: Boolean(ok), detail });
    let base = null;
    let smd = null;

    // Every quit is held for the whole run (scenario-close.mjs): a run that ended at the app's
    // quit would exit 0 with nothing said. The verdict's own exit is app.exit().
    electronApp.on('will-quit', (e) => e.preventDefault());

    try {
        const bin = process.env.SM_DESKTOP_SMD;
        if (!bin || !fs.existsSync(bin)) {
            throw new Error('set SM_DESKTOP_SMD to an smd built with the SPA embedded');
        }
        base = fs.mkdtempSync(path.join(os.tmpdir(), 'sm-map-real-'));
        const wd = path.join(base, 'wd');
        const data = path.join(base, 'data');
        fs.mkdirSync(wd, { mode: 0o700 });
        fs.mkdirSync(data, { mode: 0o700 });
        const browserPort = await freePort();
        const appPort = await freePort();
        writeConfig(wd, data, browserPort, appPort);
        const configPath = path.join(wd, 'config.json');
        const smdEnv = { PATH: process.env.PATH, HOME: os.homedir(), SM_WORKING_DIR: wd };
        smd = managedProcess(bin, ['--config', configPath], {
            env: smdEnv,
            ready: answers(browserPort),
        });
        await smd.start();

        // Every contact is of this minute: one query by time would take the import with them.
        const now = new Date().toISOString();
        const date = now.slice(0, 10).replaceAll('-', '');
        const time = now.slice(11, 13) + now.slice(14, 16);

        // The app, with the close's question and box answered from a script, and a quit of
        // the scenario's own.
        const l = { questions: [], closeAnswers: [], boxes: [], quits: 0 };
        let map = null;
        const app = launchTrusted({
            env: { SM_WORKING_DIR: wd, HOME: os.homedir() },
            offscreen: true,
            openExternal: externalOpener(() => {}),
            partition: null,
            retryMs: 300,
            askClose: async (question) => {
                l.questions.push(question);
                return (l.closeAnswers.shift() ?? (() => 'close'))(question);
            },
            // What was true while the box was up is looked at inside it.
            askUnconfirmed: async (state) => {
                l.boxes.push({
                    state,
                    mainGone: app.win.isDestroyed(),
                    mapGone: map === null || map.isDestroyed(),
                    windows: BrowserWindow.getAllWindows().filter((w) => !w.isDestroyed()).length,
                });
                return 'retry';
            },
            quit: () => {
                l.quits++;
            },
        });
        // The shell's own requests, seen in its session object (as scenario-recovery and
        // scenario-close do): the admissions it makes, and the exit's answer lost once.
        const ses = app.win.webContents.session;
        const send = ses.fetch.bind(ses);
        const shell = { admissions: 0, exits: 0, loseExit: false };
        ses.fetch = async (url, opts = {}) => {
            const pathname = new URL(String(url)).pathname;
            if (pathname === ADMISSION && opts.method === 'POST') shell.admissions++;
            const exit = isCloseRequest(String(url)) && pathname === EXIT;
            if (exit) shell.exits++;
            const res = await send(url, opts);
            if (exit && shell.loseExit) {
                shell.loseExit = false;
                throw new Error('scenario: the answer was lost');
            }
            return res;
        };
        const main = app.win;
        const windows = () => BrowserWindow.getAllWindows().filter((w) => !w.isDestroyed()).length;

        // 1. The app starts; a contact is logged.
        await until(() => js(main, WORKSPACE), 'the workspace');
        const first = await js(main, SESSION);
        const a = await js(
            main,
            logLive(
                record({ call: 'DL1AAA', band: '20m', freq: '14.210', date, time, grid: 'JO62' })
            )
        );
        await until(() => js(main, press('Session — show')), 'the Session tile');
        await until(
            () => js(main, PANEL).then((p) => (p.calls.includes('DL1AAA') ? p : null)),
            'the first contact in the panel'
        );
        check(
            'The app starts, admitted once, and a contact logged is in its session',
            shell.admissions === 1 && first.state === 'open' && a.status === 201,
            `admissions ${shell.admissions}; ${JSON.stringify(a)}`
        );

        // 2. The Map, from the sidebar.
        const opened = await js(main, OPEN_MAP);
        map = await until(() => app.maps.current(), 'the Map window');
        let shown = await until(
            () => js(map, MAP).then((m) => (m.keys.includes(a.uuid) ? m : null)),
            'the Map to draw the contact'
        );
        const origin = app.target.origin;
        check(
            'Opened from the sidebar: one Map window, on /map, drawing the contact, with no admission',
            opened === true &&
                windows() === 2 &&
                map.webContents.getURL() === `${origin}/map` &&
                shown.keys.length === 1 &&
                shell.admissions === 1,
            `${map.webContents.getURL()}; ${JSON.stringify(shown)}`
        );
        await js(main, WATCH_READS);
        await js(map, WATCH_READS);

        // 3. Two more in the same minute, with both windows open.
        const b = await js(
            main,
            logLive(record({ call: 'W1BBB', band: '40m', freq: '7.150', date, time, grid: 'FN42' }))
        );
        const c = await js(
            main,
            logLive(record({ call: 'VK2CCC', band: '20m', freq: '14.220', date, time }))
        );
        shown = await until(
            () =>
                js(map, MAP).then((m) =>
                    m.keys.includes(b.uuid) && m.count.startsWith('3 contacts') ? m : null
                ),
            'the Map to draw the contact logged with it open',
            15000
        );
        const panel = await until(
            () => js(main, PANEL).then((p) => (p.calls.length === 3 ? p : null)),
            'the panel to show three contacts',
            15000
        );
        check(
            'A contact logged with both windows open is seen in both',
            b.status === 201 &&
                c.status === 201 &&
                shown.keys.includes(b.uuid) &&
                panel.calls.includes('W1BBB'),
            `stored ${b.status} ${c.status}; ${JSON.stringify(shown)}; ${JSON.stringify(panel)}`
        );

        // 4. An import of the same minute, with smd stopped, as `smd import` requires.
        const before = await js(main, INSTANCE);
        await smd.stop();
        const file = path.join(base, 'import.adi');
        fs.writeFileSync(
            file,
            `Station Manager scenario\n${adifField('ADIF_VER', '3.1.4')}<EOH>\n` +
                record({ call: 'JA1DDD', band: '20m', freq: '14.230', date, time, grid: 'PM95' }) +
                '\n'
        );
        const imported = spawnSync(bin, ['import', '--config', configPath, file], {
            env: smdEnv,
            encoding: 'utf8',
            timeout: 60000,
        });
        await smd.start();
        const after = await until(
            () => js(main, INSTANCE).then((i) => (i !== '' && i !== before ? i : null)),
            'the restarted smd'
        );
        // Both windows have read the session and its members again, from the restarted smd.
        const settled = (win) =>
            until(
                () =>
                    js(win, SEEN).then((s) =>
                        s?.session?.instance === after && s?.members?.instance === after ? s : null
                    ),
                'both reads of the restarted smd',
                30000
            );
        const seenMain = await settled(main);
        const seenMap = await settled(map);
        await sleep(1000);
        check(
            'smd stopped, a contact of the same minute imported, and started: the app is admitted once more, for both windows, and the Map is still on /map',
            imported.status === 0 &&
                shell.admissions === 2 &&
                map.webContents.getURL() === `${origin}/map` &&
                windows() === 2,
            `import ${imported.status}: ${(imported.stdout + imported.stderr).trim().split('\n').slice(-2).join(' | ')}; admissions ${shell.admissions}`
        );

        // 5. The two windows agree, with smd and with each other.
        const members = await js(main, MEMBERS);
        const uuids = members.members.map((m) => m.uuid).sort();
        const located = members.members
            .filter((m) => m.gridsquare)
            .map((m) => m.uuid)
            .sort();
        const calls = members.members.map((m) => m.call).sort();
        const same = (x, y) => JSON.stringify(x) === JSON.stringify(y);
        check(
            "smd's session holds the three contacts logged live, and not the import",
            members.session_id === first.session.id &&
                same(uuids, [a.uuid, b.uuid, c.uuid].sort()) &&
                same(located, [a.uuid, b.uuid].sort()) &&
                !calls.includes('JA1DDD'),
            JSON.stringify(members.members.map((m) => [m.call, m.gridsquare ?? '']))
        );
        // The fixture tells the two apart: the import is in the logbook, located, on the band
        // the filter below keeps and of the same minute, so a Map that read by time would draw
        // it, and count it.
        const logbook = await js(main, LOGBOOK);
        const imp = logbook.filter((q) => q.call === 'JA1DDD');
        check(
            'The import is in the logbook, with a location, on 20m and of the same minute as the members: a Map that read by time would draw it',
            imp.length === 1 &&
                imp[0].gridsquare === 'PM95' &&
                imp[0].band === '20m' &&
                imp[0].qso_date === date &&
                String(imp[0].time_on).startsWith(time) &&
                logbook.length === 4,
            JSON.stringify(
                logbook.map((q) => [q.call, q.band, q.gridsquare ?? '', q.qso_date, q.time_on])
            )
        );
        check(
            "The session id and member UUIDs each window consumed are smd's, the same in both",
            seenMain.session.id === first.session.id &&
                seenMap.session.id === first.session.id &&
                seenMain.members.id === first.session.id &&
                seenMap.members.id === first.session.id &&
                same(seenMain.members.uuids, uuids) &&
                same(seenMap.members.uuids, uuids),
            JSON.stringify({ seenMain, seenMap })
        );
        shown = await js(map, MAP);
        const panelNow = await js(main, PANEL);
        check(
            'What the two windows show is that session: the panel its members, the Map exactly those with a location, counting the one without; the import in neither',
            same(panelNow.calls, calls) &&
                panelNow.heading.startsWith('Session (3)') &&
                same(shown.keys, located) &&
                shown.count === '3 contacts · 2 on the map',
            `${JSON.stringify(panelNow)}; ${JSON.stringify(shown)}`
        );
        await js(map, pickBand('20m'));
        const filtered = await until(
            () => js(map, MAP).then((m) => (m.count.endsWith('on 20m') ? m : null)),
            'the band filter'
        );
        check(
            "Under the Map's band filter the located member of another band is not drawn, nor the import of that band, and the counts say so",
            same(filtered.keys, [a.uuid]) &&
                filtered.count === '3 contacts · 2 on the map · 1 on 20m',
            JSON.stringify(filtered)
        );
        await js(map, pickBand(''));

        // 6. New, in the main window.
        await until(() => js(main, press('New session')), 'New to be offered', 10000);
        const afterNew = await until(
            () =>
                js(main, SESSION).then((s) =>
                    s.session && s.session.id !== first.session.id ? s : null
                ),
            'smd to hold another session'
        );
        const newId = afterNew.session.id;
        const readNew = (win) =>
            until(
                () =>
                    js(win, SEEN).then((s) =>
                        s?.session?.id === newId && s?.members?.id === newId ? s : null
                    ),
                'both reads of the new session',
                15000
            );
        const newMain = await readNew(main);
        const newMap = await readNew(map);
        shown = await until(
            () => js(map, MAP).then((m) => (m.keys.length === 0 && m.said === EMPTY ? m : null)),
            'the Map to empty',
            15000
        );
        check(
            'New in the main window: both windows read the new session, with no members, and the Map empties to it',
            afterNew.state === 'open' &&
                newMain.members.uuids.length === 0 &&
                newMap.members.uuids.length === 0 &&
                shown.count === '',
            JSON.stringify(shown)
        );

        // 7. The Map closed by itself, and opened again.
        map.close();
        await until(() => app.maps.current() === null, 'the Map to close');
        await sleep(500);
        check(
            'Closed by itself, only the Map goes: no question, no exit, no admission',
            windows() === 1 &&
                !main.isDestroyed() &&
                (await js(main, WORKSPACE)) === true &&
                l.questions.length === 0 &&
                shell.exits === 0 &&
                shell.admissions === 2,
            `windows ${windows()}; questions ${l.questions.length}; admissions ${shell.admissions}`
        );
        await js(main, OPEN_MAP);
        map = await until(() => app.maps.current(), 'the Map window again');
        await until(
            () => js(map, MAP).then((m) => (m.said === EMPTY ? m : null)),
            'the Map again',
            15000
        );
        await sleep(500);
        check(
            'Opened again from the sidebar, on /map, with no admission',
            shell.admissions === 2 && map.webContents.getURL() === `${origin}/map`,
            `admissions ${shell.admissions}`
        );

        // 8. The app's close with the Map open.
        const entry = await js(main, TYPE_A_CALL);
        l.closeAnswers.push(() => 'cancel');
        main.close();
        await until(() => l.questions.length === 1, 'the question');
        await sleep(500);
        check(
            'With a callsign typed the close asks; Cancel leaves both windows as they were, and nothing is sent',
            entry !== null &&
                l.questions[0].message === QUESTION &&
                !main.isDestroyed() &&
                !map.isDestroyed() &&
                windows() === 2 &&
                map.webContents.getURL() === `${origin}/map` &&
                shell.exits === 0,
            JSON.stringify(l.questions[0])
        );
        shell.loseExit = true;
        l.closeAnswers.push(() => 'close');
        main.close();
        await until(() => l.quits === 1, 'the app to quit', 30000);
        check(
            "Closed again and answered Close, with the exit's answer lost: both windows are gone before the box, and Try again is acknowledged and quits",
            l.questions.length === 2 &&
                l.boxes.length === 1 &&
                l.boxes[0].state.kind === 'second' &&
                l.boxes[0].mainGone &&
                l.boxes[0].mapGone &&
                l.boxes[0].windows === 0 &&
                shell.exits === 2 &&
                main.isDestroyed() &&
                map.isDestroyed(),
            JSON.stringify({ boxes: l.boxes, exits: shell.exits, quits: l.quits })
        );
    } catch (e) {
        check('Scenario completed', false, e.message);
    } finally {
        for (const w of BrowserWindow.getAllWindows()) if (!w.isDestroyed()) w.destroy();
        // The scratch tree goes only once smd's exit is confirmed; otherwise the run fails and
        // names what it kept.
        if (smd) {
            const r = await releaseAfter(smd, base);
            if (!r.ok)
                check(
                    'smd stopped before cleanup',
                    false,
                    `kept ${r.kept}; smd pid ${r.pid}: ${r.reason}`
                );
        } else if (base) {
            fs.rmSync(base, { recursive: true, force: true }); // exactly what this run made
        }
    }

    for (const c of checks) {
        console.log(`  ${c.ok ? 'ok  ' : 'FAIL'} ${c.name}${c.detail ? ` — ${c.detail}` : ''}`);
    }
    const ok = checks.length > 0 && checks.every((c) => c.ok);
    if (!ok && smd) console.log(`smd log (tail):\n${smd.log.split('\n').slice(-15).join('\n')}`);
    console.log(ok ? `MAP PASS (${checks.length} checks)` : 'MAP FAIL');
    return ok;
}
