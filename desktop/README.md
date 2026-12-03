# Station Manager desktop shell

The Electron desktop host decided in
[ADR 0102](../docs/decisions/0102-electron-desktop-host-for-the-ui.md), built slice by slice in
[W-0027](../docs/work/W-0027-electron-desktop-host.md). **Development only: not released.**

`smd` keeps every operating decision and serves the UI. The shell owns only windows, dialogs,
shortcuts and the local "waiting for the daemon" page. The SPA stays in `frontend/app`; the
shell never keeps a copy of it.

## What the shell runs

`npm start` opens the local `smd`'s UI over `smd`'s HTTPS app listener (`server.app_port`,
default 8443), trusting exactly one certificate: `smd`'s own identity (ADR 0103; W-0027 C1d).
The shell finds it through `smd`'s `config.json`: an explicit `--sm-config <absolute path>`,
else `$SM_WORKING_DIR/config.json`, else `$XDG_DATA_HOME/station-manager/config.json`. It reads
only `data_dir` and `server.app_port` from it, then checks
`<data_dir>/desktop-identity/cert.pem`: owner, modes and every parent directory. It never opens
`key.pem`, and never falls back to plain HTTP or another port.

Until `smd` has made its identity, or while it is refused or `smd` is down, the shell shows its
own waiting page. A refused identity is named on that page with its path and the reason. The
certificate is fixed for the app's lifetime; a new identity takes effect at the next launch.
`--sm-data-dir <absolute path>` gives the data root when `data_dir` is relative.

While the daemon may simply not be running, the waiting page says how to start it
(`smctl start`); a refused identity gives its own explanation instead (operator ruling Q3).

The shell writes one line to stderr, prefixed `station-manager-desktop:`, when its state changes:
the discovery's `waiting:` or `refused:` reason and path, `pinned <origin>`, each finished page
load (`loaded waiting page renderer <pid>` or `loaded app …`), a main-frame `load failed`, and a
`renderer gone`. It carries paths, origins and reasons only, never config or page contents.

The shell does not change how the browser works: until C2, the browser on 8080 still operates
the station, and the desktop app is one more client of the same `smd`.

## Installed and development runs (D1)

The shell decides first whether it is an installed app (`src/mode.mjs`, from Electron's
`app.isPackaged`, which is true when the runtime binary is renamed `station-manager-desktop`). An
installed app ignores `SM_DESKTOP_SCENARIO`, `SM_DESKTOP_USERDATA` and the fake-media switch, and
always takes the interactive path. The fixture harness and the test scenarios are imported only
on the development path and are not shipped: ESLint refuses any `src/` import other than
`electron`, `node:` built-ins and `./` siblings (`test/imports.test.mjs`).

## The installable package (D1)

`task rpm:desktop` builds `build/release/station-manager-desktop.x86_64.rpm` and checks it
(`scripts/desktop-rpm.sh`, `nfpm-desktop.yaml`, `scripts/desktop-rpm-check.py`). It installs:

- `/usr/lib/station-manager-desktop/`: Electron's runtime, its binary renamed
  `station-manager-desktop`, with the app in `resources/app` (`src/`, `assets/` and a production
  `package.json`; no tests, harness or `node_modules`, and no Electron default app);
- `/usr/bin/station-manager`, the command, a symlink to that binary;
- the **Station Manager** desktop entry, the icons and the licences;
- the **Amateur Radio** group of the applications menu, with Station Manager in it: a merged
  menu file (`/etc/xdg/menus/applications-merged/station-manager-desktop.menu`) and a
  directory file. Fedora defines no such group, so the package adds it as Fedora's own
  `*-menus` packages do. Other applications in the `HamRadio` category appear in it too; only
  Station Manager's entry is removed from Internet.

It requires exactly the `station-manager` version built from the same commit, and the system
libraries the shipped binaries link against. So once it is installed, the two packages are
upgraded together, in one transaction: on a development machine `task deploy:local:dev` does
it. The deploy builds the desktop RPM of the new version if it is not already built, and checks
it either way, before it stops `smd`. It has no scriptlets: it never touches `smd` or a
user service, and installs no autostart. Electron comes from the lockfile-pinned npm install, its
archive verified against its pinned SHA-256 at every build. The archive is kept in
`build/desktop/electron-cache`, so it is downloaded once for each Electron version the lockfile
pins, not at every build; a kept archive that does not match the pin is downloaded again.
Source and checksum overrides are refused, and the downloader runs with only `PATH`, an empty
`HOME` and that cache.
The package is development only until the repository, signing and release gates (D2-D6).

`scripts/desktop-smoke.py <rpm>` is the production smoke check. It unpacks the RPM and launches
its runtime once per development selector, from an unrelated directory with no Node and no
daemon. Each launch must show the waiting page in a sandboxed renderer (`Seccomp: 2`, its own
user and PID namespaces) and ignore the selector. With `--reversions` it proves, on isolated
copies, that a wrong or failing waiting page, a missing trace, `sandbox: false` and
`--no-sandbox` each fail. Task `rpm:desktop` and CI run both.

## The window and session rules (A1)

The automated A1 and C1 checks use the built-in fixture harness (`harness/server.mjs`), never
`smd`. What A1 enforces:

- renderers are sandboxed and context-isolated, with no Node and no `<webview>`;
- requests reach only the served origin (others are cancelled), and a page can neither navigate
  away nor open windows (it can ask for the Map, which the shell opens: see the Map window below);
- a redirect that would leave the served origin is refused at the response, before it is
  followed, so the address it names is never connected to; the session's filter lets one that
  stays on the origin through (the C2b check holds this: no TCP connection at a second and a
  third listener). The main window follows it; the Map window follows only a redirect to the
  Map (below);
- an external address goes to the default browser only when it is `https:`;
- every Electron permission is denied by default (both handlers, and device access);
- the main window is made at 1400x900, and its minimum size is 1024x640;
- there is no application menu;
- the window carries Station Manager's icon (`assets/icon.png`, the SPA's `logo.svg` rendered to
  256x256); launcher and native-Wayland icons come with the package (D1);
- the shell's own waiting page is shown while the origin is down, and again after a failed
  load, until the origin answers;
- the shell's availability probe (`GET /v1/version` through the pinned session) refuses
  redirects;
- a single instance runs: a second launch exits and raises the first;
- no spellchecker (Electron would download its dictionaries from Google's CDN).

## The C1 proof: a pinned TLS identity (fixtures)

`npm run check:c1` runs the shell against two TLS fixture listeners taking turns at one loopback
address: a genuine one whose synthetic certificate the shell pins (`src/pin.mjs`, ADR 0103) and
an impostor with another key. Every transport (page, `fetch`, `wss:`, EventSource, download, the
probe) is shown to work against the genuine one and to be refused by the impostor. The identities
are generated per run with `openssl`; nothing touches `smd`.

## The operating credential (C2b)

`smd` makes a per-install operating credential at every start: `desktop-credential/credential`
beside the identity, readable only by your user. The shell reads it once, with the identity
(`src/discovery.mjs`), and its main process adds it as the `X-SM-Operating-Credential` header to
requests for the pinned origin and nothing else (`src/credential.mjs`). Page script never holds
it. `smd`'s operating-client check is always on, and this is what lets the app in.

- Until the credential exists, or while its file is unsafe or malformed, the app shows its
  waiting page with the path and the reason, and sends nothing. An `smd` older than the check
  makes no credential, so this app waits for one.
- The credential is fixed for the app's lifetime. If `smd` then refuses it (after a deliberate
  replacement: delete the directory and restart `smd`), a loaded window says so once in a box of
  its own and is left as it is, so nothing typed is lost; a window still waiting says the daemon
  did not accept it. Close the app and open it again to adopt the new credential.

`npm run check:c2b` proves this against TLS fixtures. `npm run check:c1d` proves it against a
real `smd`, whose check is always on.

## Closing the app

Closing the window is a confirmed exit (ADR 0102 ruling 6; W-0027 A3; `src/closing.mjs`).

- **It asks first only when something would stop or be lost:** FT8 or FT4 running, or TX enabled
  (the daemon's own word, read at that moment), a contact being entered, a log attempt whose
  outcome is not known, Settings unsaved or still being saved. Cancel changes nothing.
- **Then it stops FT8 itself, tells the daemon it is exiting, and waits for the answer** before
  the window goes. With nothing in progress this takes a moment and asks nothing.
- **If the daemon does not confirm,** the app says so once, with Try again and Close anyway. It
  does not vanish silently. Each request waits 5 seconds.
- There is no reload key and no menu. The operating system ending the app (a logout, a kill)
  asks nothing: the daemon then stops FT8 by itself shortly afterwards.

`npm run check:close` shows all of this in the real app against a real `smd`.

## The Map window (W-0029 part 7; ADR 0102 ruling 2)

The sidebar's **Map** link asks for `/map` in a new window. The shell refuses every page request
for a window, and for that one opens its own Map window, or brings forward the one open
(`src/mapwindow.mjs`).

- There is at most one. It is made in the launch's own session, so the pin, the request filter,
  the credential with the app lifetime and the daemon watch hold for it as for the main window.
  It has the main window's preferences and size (1400x900, minimum 1024x640); its size and place
  are not remembered.
- It stays the Map: it loads `/map` on the pinned origin and no other page, by a navigation or a
  redirect, and opens no windows. An external `https:` address goes to the default browser.
- After a failed load it shows the waiting page and comes back once the app is admitted to the
  daemon; after a daemon restart the two windows share one admission.
- Closing the Map closes only the Map. Closing the app closes both, and both are gone before the
  box that says the daemon did not confirm.

`npm run check:map-shell` proves this against TLS fixtures. `npm run check:map` shows it in the
real app against a real `smd`, with the two windows showing the same session.

## Commands

```sh
npm ci                                  # install (Electron fetches its binary on first run)
npm start                               # interactive: the local smd (see above)
npm start -- --sm-config /abs/path/config.json   # another install (an absolute path)
npm run check:a1                        # A1 acceptance in Electron (xvfb-run -a without a display)
npm run check:c1                        # C1 proof: the pinned TLS identity (needs openssl)
npm run check:c1d-shell                 # C1d wiring: discovery, pin and waiting page, TLS fixtures
SM_DESKTOP_SMD=../build/bin/smd npm run check:c1d   # C1d acceptance against a real, already-built smd
npm run check:c2b                       # C2b: the operating credential, TLS fixtures
SM_DESKTOP_SMD=../build/bin/smd npm run check:close # A3: the app's close against a real, already-built smd
SM_DESKTOP_SMD=../build/bin/smd npm run check:controls # W-0029: the Session panel's New and Continue, same
npm run check:map-shell                 # W-0029: the Map window, TLS fixtures
SM_DESKTOP_SMD=../build/bin/smd npm run check:map   # W-0029: the Map window against a real smd
npm run test:unit                       # discovery, connection, mode, trace and page logic, no Electron
npm run lint && npm run format:check
```

From the repository root, `task desktop:check` runs lint, format, the unit tests and the A1, C1,
C1d-shell, C2b, C4a and Map-shell scenarios. `task desktop:check:c1d` builds the static `smd` (rebuilding the SPA)
and runs the real-`smd` acceptance; to reuse a binary already built, run `check:c1d` directly
as above. CI runs it after its SPA and daemon builds. Every check uses a temporary
working directory, synthetic identities and free loopback ports; none touches the station.
