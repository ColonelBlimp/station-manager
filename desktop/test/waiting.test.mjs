// W-0027 D1, operator ruling Q3 (a): when the daemon may not be running, the waiting page says how
// to start it; an identity refusal keeps its own explanation and no start advice.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { EventEmitter } from 'node:events';
import {
    isShellProbe,
    isWaitingPage,
    loadWhenUp,
    probeUrl,
    returnToWaitingOnFailure,
    waitingPageUrl,
} from '../src/waiting.mjs';

const page = (u) => decodeURIComponent(u);
const START = 'smctl start';

test('the pinned daemon does not answer: the page shows how to start it', () => {
    const p = page(waitingPageUrl('https://127.0.0.1:8443'));
    assert.ok(p.includes(START), p);
    assert.ok(p.includes('data-sm-start'), 'the guidance is not marked');
});

test('smd has not run yet (waiting): the page shows how to start it, with the reason', () => {
    const p = page(
        waitingPageUrl(null, {
            state: 'waiting',
            path: '/h/.config/station-manager/desktop-identity',
            reason: 'smd has not created its identity yet',
        })
    );
    assert.ok(p.includes(START), p);
    assert.ok(p.includes('smd has not created its identity yet'));
});

test('an identity refusal keeps its explanation and gives no start advice', () => {
    const p = page(
        waitingPageUrl(null, { state: 'refused', path: '/p', reason: 'must be mode 0700' })
    );
    assert.ok(p.includes('must be mode 0700'));
    assert.ok(!p.includes(START), 'start advice on a refusal: starting smd does not fix it');
});

// W-0027 C2b: the operating credential's two refusals are told apart from the identity's.
test('an unusable credential file is named as the credential, with no start advice', () => {
    const p = page(
        waitingPageUrl(null, {
            state: 'refused',
            subject: 'credential',
            path: '/p/desktop-credential/credential',
            reason: 'must be mode 0600 (is 0644)',
        })
    );
    assert.ok(p.includes('operating credential'), p);
    assert.ok(!p.includes('identity'), 'a credential refusal is described as an identity one');
    assert.ok(p.includes('must be mode 0600'));
    assert.ok(!p.includes(START));
});

test('the daemon did not accept the credential: restart the app, then the daemon', () => {
    const p = page(waitingPageUrl('https://127.0.0.1:8443', { state: 'unaccepted' }));
    assert.ok(p.includes('data-sm-state="unaccepted"'), p);
    assert.ok(p.includes('did not accept'), p);
    assert.ok(p.includes('smctl restart'), p);
    assert.ok(!p.includes(START + '<'), 'start advice where the daemon is running');
    assert.ok(p.includes('https://127.0.0.1:8443'));
});

// W-0027 C4a: the daemon has admitted a later start of the app.
test('a retired app is told to close, with no advice to start or restart anything', () => {
    const html = page(waitingPageUrl('https://127.0.0.1:8443', { state: 'retired' }));
    assert.match(html, /data-sm-state="retired"/);
    assert.match(html, /Another Station Manager has taken over/);
    assert.match(html, /Close this one/);
    assert.doesNotMatch(html, /data-sm-start|data-sm-restart|data-sm-reason|smctl/);
});

// codex-112: the shell's own probe is recognised by a mark only the main process knows, never
// by who Electron says sent it.
test('the shell\u2019s probe asks /v1/version and is recognised only by its own mark', () => {
    const u = new URL(probeUrl('https://127.0.0.1:8443'));
    assert.equal(u.origin, 'https://127.0.0.1:8443');
    assert.equal(u.pathname, '/v1/version');
    assert.ok(isShellProbe(u.href));
    assert.ok(isShellProbe(u.href.replace('https:', 'wss:')), 'the mark, not the scheme');
    const mark = [...u.searchParams.values()][0];
    assert.ok(mark.length >= 32, 'the mark is too short to be unguessable');
    for (const other of [
        'https://127.0.0.1:8443/v1/version', // a page's own request for the same endpoint
        'https://127.0.0.1:8443/v1/version?' + [...u.searchParams.keys()][0] + '=guess',
        u.href.replace('/v1/version', '/v1/qso'),
        'not a url',
        '',
    ]) {
        assert.ok(!isShellProbe(other), other);
    }
});

// Operator, 2026-11-16: "All scrollbars should match". The waiting page loads nothing, so it
// carries its own copy of the app's scrollbar rules; frontend/app/src/styles/scrollbars.test.ts
// holds the copy to the app's. Here: every form of the page the shell generates has them.
test('every form of the waiting page carries the scrollbar rules', () => {
    const forms = [
        waitingPageUrl('https://127.0.0.1:8443'),
        waitingPageUrl(null, { state: 'waiting', path: '/p', reason: 'r' }),
        waitingPageUrl(null, { state: 'refused', path: '/p', reason: 'r' }),
        waitingPageUrl(null, { state: 'refused', subject: 'credential', path: '/p', reason: 'r' }),
        waitingPageUrl('https://127.0.0.1:8443', { state: 'unaccepted' }),
        waitingPageUrl('https://127.0.0.1:8443', { state: 'retired' }),
    ];
    for (const u of forms) {
        const p = page(u);
        assert.ok(p.includes('::-webkit-scrollbar{width:12px;height:12px}'), p);
        assert.ok(p.includes('::-webkit-scrollbar-thumb{'), p);
        assert.ok(!/scrollbar-(width|color)\s*:/.test(p), 'a standard scrollbar property is set');
    }
});

// codex-239, finding 1: the loop may be waiting for its probe when the window goes. An answer
// that comes back to a window that is gone must start nothing: not an admission above all.
test('a probe answered after the window has gone starts no admission and loads nothing', async () => {
    let answer;
    const loads = [];
    const win = {
        destroyed: false,
        isDestroyed: () => win.destroyed,
        loadURL: async (url) => void loads.push(url),
        webContents: {
            getURL: () => 'data:text/html,waiting',
            session: { fetch: () => new Promise((res) => (answer = res)) },
        },
    };
    let admissions = 0;
    const loop = loadWhenUp(win, 'https://127.0.0.1:8443/', 'https://127.0.0.1:8443', {
        admit: async () => {
            admissions++;
            return { state: 'admitted' };
        },
    });
    await new Promise((r) => setImmediate(r));
    assert.equal(typeof answer, 'function', 'fixture: the probe is out and held');

    win.destroyed = true; // the window is closed while the probe is still out
    answer({ status: 200, json: async () => ({}) });
    await loop;
    assert.equal(admissions, 0, 'an admission was started for a window that is gone');
    assert.deepEqual(loads, []);
});

// The main window's redirect rule, with no rule of its own given (codex-311): the session's
// request filter refuses a redirect off the origin first, so no scenario can tell this
// handler's refusal from the filter's. Here the handler is on its own.
test('by default a window follows a redirect on the origin, and not one off it, which sends it to waiting', () => {
    const origin = 'https://127.0.0.1:8443';
    const loads = [];
    const wc = new EventEmitter();
    wc.getURL = () => `${origin}/`;
    wc.session = { fetch: async () => ({ status: 503 }) };
    const win = {
        destroyed: false,
        isDestroyed: () => win.destroyed,
        loadURL: async (url) => void loads.push(url),
        webContents: wc,
    };
    returnToWaitingOnFailure(win, `${origin}/`, origin);
    const redirect = (url, isMainFrame = true) => {
        let prevented = false;
        wc.emit('will-redirect', { url, isMainFrame, preventDefault: () => (prevented = true) });
        return prevented ? 'refused' : 'followed';
    };
    try {
        assert.equal(redirect(`${origin}/logbook`), 'followed', 'another page of the origin');
        assert.equal(redirect('https://example.org/x', false), 'followed', 'a frame, not judged');
        assert.deepEqual(loads, []);
        assert.equal(redirect('https://example.org/x'), 'refused');
        assert.ok(isWaitingPage(loads[0]), 'the waiting page the shell made (codex-312)');
    } finally {
        win.destroyed = true; // ends the waiting loop at its next turn
    }
});
