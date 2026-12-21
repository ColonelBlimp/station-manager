# Station Manager — install and first-run setup

This guide walks a new operator from a fresh Linux machine to a
working Station Manager install with the first QSO loggable. The
target distribution is Fedora / RHEL family (RPM + systemd); Debian
support is on the roadmap but not yet packaged.

---

## 1. Prerequisites

- An RPM-based Linux with `dnf`/`zypper` and `systemd`. The release
  binary's glibc floor is 2.28, so it runs on **Fedora 34+, RHEL/Rocky/
  AlmaLinux 8+**, and recent openSUSE. (Debian/Ubuntu `.deb` is on the
  roadmap but not yet packaged — see §9.)
- Permission to run `sudo` for the install step. Everything after
  install runs as your normal user.
- The Station Manager desktop app (the `station-manager-desktop` package, the
  same version as the daemon). The daemon serves only that app; a web browser
  gets a short notice and nothing else (§6, "Serving only the desktop app").

Station Manager is a single-user, single-machine daemon by design.
It listens on `127.0.0.1` only (port 8443 for the desktop app, port 8080 for
its health check) and stores all state under your home directory. There is no system-wide service, no
shared database, and no network exposure.

---

## 2. Install the two RPMs

Station Manager is two packages of the same version: the daemon (`station-manager`) and
the desktop app (`station-manager-desktop`). Install them in one command:

```
sudo dnf install /path/to/station-manager-<version>.x86_64.rpm \
                 /path/to/station-manager-desktop.x86_64.rpm
```

The desktop app's package requires exactly the daemon's version (the two are built from the
same commit), so a pair whose versions differ is not installed. It puts the app under
`/usr/lib/station-manager-desktop/`, the `station-manager` command in `/usr/bin`, and
**Station Manager** in the applications menu, in an Amateur Radio group. What it holds and
how it is built: [`desktop/README.md`](../desktop/README.md), "The installable package".

The daemon's package installs:

- `/usr/bin/smd` — the daemon binary (the desktop app's pages are embedded
  inside it). The shipped RPM is a **CGO + PocketFFT** build, so **live
  FT8 capture + decode work out of the box** (faster PocketFFT decode,
  plus the audio capture the CGO-free build can't do). It is dynamically
  linked against glibc and built on an old-glibc baseline (AlmaLinux 8 →
  glibc 2.28), so it runs on Fedora and other RPM distros back to RHEL 8.
  The only runtime need beyond a base system is an audio backend —
  PipeWire, PulseAudio, or ALSA — which any desktop already has. See §8
  for FT8 setup, and §9 for how the release is built.
- `/usr/bin/smctl` — the start/stop control wrapper (see §3).
- `/usr/lib/systemd/user/smd.service` — the systemd user unit.
- `/usr/share/doc/station-manager/manual/` — the operator's manual.

Neither package starts or enables anything when it is installed: §3 is the next step. The OpenPGP
warning on an unsigned local-build RPM is expected; signed builds
will land when the CD pipeline does.

---

## 3. Enable and start the daemon

Run as your normal user, not root:

```
systemctl --user daemon-reload
systemctl --user enable --now smd
```

`enable --now` starts smd immediately **and** auto-starts it whenever you log
in. For an always-on logging machine you also want it to start at **boot, with
no login session** — enable lingering for your user:

```
loginctl enable-linger "$USER"
```

Without linger, smd runs only while you have a session open; with it, your
user's systemd instance (and smd) starts at boot and survives logout. It's a
`--user` service throughout — there is no `sudo systemctl enable smd`.

Verify it's running:

```
systemctl --user status smd
```

The service should report `active (running)`. If it doesn't, check
`journalctl --user -u smd` for the cause — the most common failure on
first run is a bad `config.json` (malformed JSON, an invalid value, or
a stale path from a prior install). A config/startup error that aborts
the daemon before logging starts is **also written to `smd.log`** (see
§6 for its location), so either place shows it — look for the
`"smd startup failed (fatal) before logging was initialised"` line.
That copy is written only into a folder the daemon holds: a daemon
started with `--config` in another folder, or refused because its
station is in use, leaves it in the journal alone.

For day-to-day start/stop, the package installs a small wrapper,
`smctl`, alongside the binary:

```
smctl start     # → "SM Started."   (once confirmed active)
smctl stop      # → "SM Stopped."   (once confirmed down)
smctl restart
smctl status
```

It wraps `systemctl --user … smd` and prints a confirmed result line
that bare `systemctl` cannot — `systemctl` is silent on success and
the daemon's own output goes to the journal, not your terminal. Use
plain `systemctl --user enable/disable smd` for the boot-time
enablement above; `smctl` only handles the running state.

**One `smd` per station.** The daemon holds a lock on its station
folder, the folder that holds `config.json`, and on its data folder
when `config.json` puts that elsewhere, for as long as it runs. Each
holds a small lock file, `.station.lock`; it is not station data, and
it stays when the daemon stops. A second `smd` on the same station
refuses at once, even on another port, and changes nothing:

    smd: station folder <folder> is in use. Wait for the other command to finish, or stop the daemon (smctl stop for the service), then retry. No station data changed.

It exits 4. A lock file that cannot be used (a symbolic link, another
owner, a mode other than 0600, or one this user cannot write) is left
as it is and named, and the daemon exits 5. The service retries
neither: the unit stops in `failed` at once, and `smctl start` (or
`restart`) says which it was, where it would otherwise report a crash.
A daemon that dies, however it dies, frees the lock; there is nothing
to clear by hand.

**The offline commands take the same lock.** A real `smd import`,
`smd restore` (with or without `--dry-run`) and a real `smd provision`
take the same locks: the folder that holds `config.json` before they
read it, then the data folder if `config.json` puts it elsewhere, all
before a real import opens its ADIF file and before any of them contacts
SM Cloud. They hold them until they exit. While the daemon or another of these holds the station,
each refuses at once with the same words, `smd import:` (or
`smd restore:`, `smd provision:`) in place of `smd:`, exits 4, and
changes nothing but its lock files; and the daemon refuses to start
while one of them runs. They never create `config.json` or a missing
data folder: without `config.json` they refuse and name the missing
file, and a `data_dir` that does not exist is refused and left absent.
Only the daemon creates them. Four read-only modes take no lock and run
beside the daemon: `smd config-check`, `smd import --dry-run`,
`smd provision --list` and `smd provision --dry-run`.

**A path must name one folder.** The daemon and the commands that take
the lock refuse a `--config` or `data_dir` path that could be read as
more than one folder: a symbolic link followed by `..`, say, or a
relative path under a working folder reached through a link. They exit 1,
name the path, ask for an unambiguous absolute path, and change no
station data. `smd config-check` reports the same path; the other
read-only modes do not check it. A folder reached through a symbolic
link is fine, and so is a `config.json` that is itself a link. The
daemon makes a missing data folder only when no `..` follows a missing
part of its path: `data`, `./data` or an absolute path, say.

**A `config.json` link must lead to a folder that exists.** If
`config.json` is a symbolic link into a folder that does not exist (or
cannot be reached), or its links go round in a loop, the daemon and the
commands that take the lock refuse before reading it: they exit 1, name
the link's target where it is known, and leave the link as it is.
Earlier builds' default start replaced a link into a missing folder with
a fresh `config.json`. The service retries a refused start after five
seconds, up to five starts in two minutes, then stops in `failed`. To
recover, stop it first (`smctl stop`), restore the folder together with
its `config.json` or correct the link, run `systemctl --user
reset-failed smd` if it had stopped in `failed`, then start it. A link
into an existing folder whose `config.json` is missing is different: a
first run writes a fresh `config.json` in place of the link, so
restoring the folder without its file while the service retries loses
the link.

---

## 4. First-run setup (REQUIRED)

Open **Station Manager** from your applications menu (the `station-manager-desktop`
package): it finds the daemon by itself. A browser at `http://127.0.0.1:8080` shows only a
short notice that Station Manager is operated from its desktop app.

On a fresh install the daemon's `setup_complete` flag is `false`,
and the SPA renders only a "Welcome to Station Manager" page with a
single input field: **your callsign**. The main logging interface
is gated behind setup until this is complete.

Enter your callsign (the one you'll log under most of the time —
typically your personal callsign) and click **Save**. This single
action:

- Seeds the default logbook row in the database.
- Flips `setup_complete=true` in `config.json`.
- Copies your callsign into ADIF `OPERATOR` and `OWNER_CALLSIGN`
  fields used on every QSO export.
- Unlocks the main QSO logging UI.

After that, the welcome page disappears and you can log a QSO.

Optional but recommended next steps once you're past setup, all
accessible from the My Station tab in the SPA:

- **Gridsquare** (Maidenhead locator). The daemon derives latitude
  and longitude from this; bearing and distance calculations on the
  Country panel depend on it.
- **Name** (operator name) and other ADIF MY_\* fields.
- **Rig / CAT** — to have the daemon read frequency/mode from a connected
  transceiver (and key PTT for the tune carrier and FT8 transmit), see
  **"Connecting a rig (CAT)"** just below. Skip it for a logging-only station —
  the bridge stays disabled and you type frequency/mode by hand.
- **Forwarders** (QRZ Logbook, etc.) if you want QSOs uploaded to
  online services. No forwarders are configured by default — add an
  entry to the `forwarders` array in `config.json` for each destination
  you want, then restart the daemon. A first-run setup affordance for
  this in the SPA is future work; see ADR 0022.

### Connecting a rig (CAT)

CAT lets the daemon read the rig's frequency and mode (shown live in the SPA)
and key PTT for the tune carrier and FT8 transmit. It's optional — a
logging-only station leaves the bridge disabled and enters frequency/mode by
hand. There is no rig editor in the SPA yet (that's the future config app), so
this is a `config.json` edit.

**1. List the host's devices.** With the daemon running, the app's Settings → Rigs lists
the hardware the daemon sees (`GET /v1/hardware`) — no extra tools needed (the
`ft8-capture-probe` / `catcli` dev tools are not in the RPM). A plain `curl` is refused:
the daemon serves only the desktop app.

`serial_ports[].id` are the CAT port paths (each with a friendly `label` and
VID:PID); `audio.capture` / `audio.playback` list the sound devices by `name`
(needed only for FT8). Prefer the stable `/dev/serial/by-id/...` path over a
bare `/dev/ttyUSBn` — it survives reboots and re-plugging. A rig like the FTdx10
presents **two** serial ports (a dual USB UART); the CAT one is the "Enhanced"
port — if unsure, try one and check the log (step 4), then the other.

> **Power the rig on first.** A USB-CAT rig's serial port is provided by a USB
> UART inside the radio — it only enumerates on the host once the rig is powered
> on and connected. If you run the device probe (or open the config SPA's rig
> picker) with the rig off, its port won't be in the list. Turn the rig on, then
> probe / refresh the list.

**2. Grant serial-port access.** The daemon runs as your user, so your user must
be able to open the port. Read which group owns it and add yourself — the group
name varies by distro, so take it from `stat`, don't assume `dialout`:

```
stat -c '%U %G %a' /dev/ttyUSB0      # → e.g. "root <group> 660"
sudo usermod -aG <group> "$USER"     # use the group printed above
```

Then **log out and back in (or reboot)**: the systemd `--user` instance only
picks up the new group on a fresh session (`newgrp` won't fix the service).
Confirm with `id`.

> On Fedora, **ModemManager** probes USB serial ports on plug-in and can briefly
> hold the CAT port, which looks like an open failure. If CAT connects flakily,
> check `systemctl status ModemManager`; a udev rule tagging the rig's VID:PID
> with `ENV{ID_MM_DEVICE_IGNORE}="1"` tells it to leave the port alone.

**3. Configure the rig.** Stop the daemon first — it rewrites `config.json` on
any change, so a hand-edit while it's running gets clobbered:

```
smctl stop
```

Add a rig to the `rigs` array, point `default_rig_id` at it, and enable the
bridge:

```json
"bridge": { "enabled": true },
"rigs": [
  {
    "id": 1,
    "model": "yaesu-ftdx10",
    "port": "/dev/serial/by-id/usb-..._-if00",
    "audio": { "rx": "<capture name>", "tx": "<playback name>" }
  }
],
"default_rig_id": 1
```

- `model` is the CAT **driver id**. Tested rigs: **`yaesu-ftdx10`** and
  **`yaesu-ft710`** (Kenwood-style CAT), **`icom-ic7300`** (CI-V — also set the
  radio-menu items below; ADR 0034).
- `port` is a `serial_ports[].id` from step 1.
- `audio.rx` / `audio.tx` are `audio.*[].name` values from step 1 — needed only
  for FT8 (capture / playback). Omit them for CAT display only.

> **Icom IC-7300 — set these in the radio's menu first.** Set **USB SEND = OFF**
> (Menu » SET » Connectors » USB SEND). The IC-7300 can map PTT to a serial
> control line (RTS/DTR); on Linux/macOS the OS may briefly assert that line when
> the daemon opens the port, which would key the transmitter. USB SEND = OFF
> removes PTT from the control line and is the dependable fix (the daemon
> de-asserts the lines, but the OS can't guarantee a pulse-free open — you'll see
> a one-line warning at connect). Also set **CI-V Transceive = ON** (so the rig
> pushes frequency/mode changes), **CI-V USB Port = Link to [REMOTE]**, and match
> the daemon's baud to the rig's **CI-V Baud Rate** (the default rigdef uses
> 19200 — that's the CI-V baud, not the USB baud). See ADR 0034.

**4. Restart and verify.**

```
smctl restart
```

The SPA's frequency/mode readout should go live within a second or two. If it
doesn't, `journalctl --user -u smd` (or `smd.log`, §6) shows the bridge
connecting — look for the decoded `rigIdentity`, or a permission / port / serial
error.

---

## 5. Import historical QSOs (recommended next step)

If you have an existing ADIF logbook from another tool (QRZ Logbook,
HRD, etc.), import it now — **before logging any live QSOs**. This
isn't a sidebar; the SPA's per-contact context features lean on
your operating history:

- **Worked panel** shows prior contacts with the station you're
  logging right now — Date, Time, Band, Mode, RST exchanged. With
  no history imported, every QSO looks like a first contact.
- **Country panel** flags DXCC entities you've never worked before
  with a `*` marker ("new one"). With no history imported, every
  country reads as new.
- **Nothing is uploaded.** Import seeds your *local* logbook only — it
  never re-sends your history to QRZ, ClubLog, or any forwarder, even
  when those are already configured and running. Your past QSOs already
  live on whatever service you logged them to; SM just needs its own
  copy for the panels above. (If a record came from a QRZ export, its
  QRZ logid is preserved on the QSO so a later edit can still find the
  right QRZ record — but import itself sends nothing.)

Import with `smctl import` — it stops the daemon, imports, and restarts
it for you (the daemon and importer can't share the database at once):

```
smctl import /path/to/your-export.adi
```

**Want the imported log pushed to a service? Use `--forward`.** This is the
rare case — e.g. you're seeding a log that genuinely *isn't* on QRZ yet and you
want it sent. Name the forwarder(s) to queue the whole batch for upload:

```
smctl import --forward qrz /path/to/log.adi          # one forwarder (by name)
smctl import --forward qrz,clublog /path/to/log.adi  # several
```

The names are the target logbook's destination **bindings** in that archive
(ADR 0082), matched case-insensitively: on the adopted Home archive they are your
`forwarders[].name` values, seeded once at the daemon's first start; a new archive
starts with none and a disabled binding is refused. An unknown or disabled name
fails the import up front. Without `--forward`, the summary reports
`uploads: none`. If you only later subscribe to a service (say ClubLog) and want
your existing log sent then, that's a one-click bulk action in the logbook app —
not something you redo the import for.

The importer drives the same QSO submission path the live SPA uses
(field validation + atomic write + audit table all inherited). Throughput
is around 900 records per second on typical hardware — a few
thousand QSOs import in seconds. **One deliberate difference:** import
does *not* enforce that each record's `STATION_CALLSIGN` matches the
target logbook's callsign — a historical or mixed log can legitimately
carry QSOs made under a different callsign — though it still requires the
target logbook to exist. The live submit path (SPA + FT8) *does* enforce
the callsign match, so QSOs logged on-air always line up with the logbook
the forwarders upload to.

The importer prints a summary on exit: `{stored, duplicate,
errors}`. Errors are usually source-data problems (e.g. an `rst_rcvd`
field exceeding three characters) and are listed line-by-line so you
can patch the source ADIF and re-import. Re-imports are idempotent —
already-stored QSOs return as `duplicate`, not as errors.

The importer is the same binary as the daemon — there's no separate
package. `smctl import` handles the database hand-off for you: it stops
the daemon (if running), runs the import, and restarts it only if it was
running before. If you call the raw `smd import` instead, stop the daemon
yourself first (`smctl stop`): while it runs, the import refuses (see
"The offline commands take the same lock" above). The import itself
takes seconds.

Both `smd import` and `smd restore` open the daemon's ACTIVE archive — the
file the catalogue in `config.json` names, the same rule the daemon uses —
and print which archive they resolved (label, id, path). To target another
catalogued archive, pass `--archive <uuid>`; the daemon must be stopped
either way, and each refuses while it runs. The reference and evidence databases are station-global under
`<data_dir>/db` and are never created beside the QSO file.

`smd restore` brings back the target logbook's own SM Cloud copy, found by
the archive's id and the logbook's id: `--archive` picks the archive (default:
the active one) and `--logbook` the logbook (default: that archive's own
default logbook). It needs only the SM Cloud station account in `config.json`
(url and token); the logbook needs no SM Cloud destination, and a restore
never adds, turns on or changes one, or queues anything for upload. It first
asks the server whether it supports archive identity, and stops, restoring
nothing, if the server says it does not, cannot be reached, or answers with
an error. It also stops if the server has no copy of that logbook. It never
falls back to restoring by name.

Nothing is written until the whole copy has arrived and names exactly the
requested archive and logbook. `--dry-run`, and every refusal up to that point,
leave the archive file as it was. Reading the stopped file may leave two SQLite
companion files beside it: an empty `-wal` and a 32 KiB `-shm`. They are
harmless, and SQLite removes them the next time it opens the file for writing
and closes it. Once the copy is accepted, restore opens the archive for
writing, which brings an older file up to date first; a refusal after that
point (the target logbook changed while the copy was downloading) has
restored nothing, but the file may already have been updated.

To restore an older Cloud logbook that was backed up by name, pass
`--cloud-logbook NAME`, where NAME is the Cloud logbook's name as the server
lists it, not a destination's name. This is refused, in any archive, for a
target logbook whose SM Cloud backup uses its identity, whether that backup is
on or off: those QSOs would keep another cloud logbook's ids, and a later edit
would move them between cloud logbooks. Restore such a logbook without
`--cloud-logbook`. The old `--forwarder` option is retired and refused.

### Provisioning a cloud archive on this station

`smd provision` re-creates an SM Cloud archive as a new archive on this
station. The archive and each logbook keep their ids, and every QSO keeps its
id, revision, modification time and deletion. Run it with the daemon stopped
(`smctl stop`): a real run refuses while the daemon or another offline
command holds the station. `--list` and `--dry-run` take no lock and run
beside the daemon.

    smd provision --list
    smd provision --archive <uuid> --default-logbook <uuid> --dry-run
    smd provision --archive <uuid> --default-logbook <uuid>

The command needs the SM Cloud station account in `config.json` (url and
token), and a server that supports whole-archive export. Use `--config PATH`
to name `config.json` elsewhere. A missing `config.json` is an error, never
created. Exactly one of `--list` and `--archive` is required. `--list` accepts only
`--config`, and both ids must be UUIDv7s.

- `--list` shows the station account's cloud archives with their logbooks and
  counts, and whether this station's catalogue already holds each archive.
- `--dry-run` fetches the archive and reports where it would go and the
  catalogue outcome. It writes nothing, and it opens neither an archive nor
  the log. Building the file and checking the rows are not part of a dry run,
  so a later real run can still refuse.
- `--default-logbook` names the logbook that becomes the archive's default. It
  is required when the archive has more than one logbook.

The station account's legacy archive (Home) cannot be provisioned. A
provisioning is refused, and nothing is published, in any of these cases:

- the default logbook is not one of the archive's logbooks;
- a label or callsign breaks a local rule;
- this station already catalogues the archive as anything but a managed
  archive;
- an archive file, or a `.creating` file left by an interrupted attempt,
  already exists at the destination. The refusal names the file. Provisioning
  never overwrites or removes it: inspect it and remove it yourself.

Every row is written through the same restore path `smd restore` uses, then
read back as the upload worker would read it. The record that read builds
must equal the cloud's. A row that would not push back unchanged refuses the
whole provisioning, naming the row and its fields, never their values.

A new archive is added to the catalogue inactive. When the catalogue already
holds the archive as a managed archive whose file is missing, that entry is
kept as it is, including whether it is active. The file is created in
`<data_dir>/db/qso-archives/`. No SM Cloud destination is created and nothing
is queued for upload. Activate the archive from Settings → Archives, then turn
on its logbooks' SM Cloud backup under Settings → Forwarding, where each
logbook's uploads are set.

The command prints the archive, its logbooks and the catalogue outcome, and
exits 0. Some caveats can follow a published archive:

- the directory sync could not be confirmed, so durability is uncertain;
- a temporary name could not be removed. The next start reports it.

The command prints these as warnings, and the archive is still in place. A
refusal or failure exits 1. A real run logs its outcome as `config.json`'s
`logging` section directs: to the log file when `file_logging` is on, to the
console when `console_logging` is on. With both off, it logs to the file.

You don't need to set `SM_WORKING_DIR` in your shell. When run from
`/usr/bin/smd` (the installed location), the binary resolves its
working directory via the same XDG fallback the daemon uses, so it
finds your real `config.json` and database automatically.

By default, imported QSOs land in your **default logbook** — the
one first-run setup seeded from your callsign. To target a
different existing logbook, pass `--logbook <id>`. The importer
will not create a logbook for you; if `--logbook` points at a
missing row, or no default is set and no flag is given, it fails
loudly without writing anything. Create another logbook in the app's
Settings → Logbooks.

---

## 6. Where things live

| What | Path |
|---|---|
| Binary | `/usr/bin/smd` |
| Control wrapper | `/usr/bin/smctl` |
| Systemd unit | `/usr/lib/systemd/user/smd.service` |
| Data directory | `~/.local/share/station-manager/` |
| Config | `~/.local/share/station-manager/config.json` |
| Database | `~/.local/share/station-manager/db/station-manager.db` |
| Logs | `~/.local/share/station-manager/log/` |
| Emailed-session ADIF archive | `~/.local/share/station-manager/exports/sent-adif/` |
| The daemon's identity for the desktop app | `~/.local/share/station-manager/desktop-identity/` |
| The desktop app's operating credential | `~/.local/share/station-manager/desktop-credential/` |

Each time you email a session's QSOs from the logging app, a copy of
the exact ADIF that was sent is archived under `exports/sent-adif/`
(filename `session-<UTC timestamp>.adi`). The copy is written before
the email is dispatched, so a failed or flaky send still leaves a
usable local export.

The data directory is set by the systemd unit via the
`SM_WORKING_DIR` environment variable. When running `smd` directly
(e.g. `smd import`) without that env var, the binary falls back to
`$XDG_DATA_HOME/station-manager` (default `~/.local/share/station-manager/`)
as long as it's installed under a system path — so the daemon and
the importer always see the same files. The daemon will create the
directory and seed a default `config.json` on first start if
neither exists; `smd import`, `smd restore` and `smd provision` never
do. That default `config.json` is a complete template:
every operator-editable field is present, with sensible empty
defaults or canonical public URLs (QRZ XML endpoint, hamnut endpoint,
QRZ web-profile prefix) prefilled. Edit the fields you care about
and restart the daemon.

### Serving only the desktop app

The daemon serves only the Station Manager desktop app. There is no setting for this: it
was a switch (`server.require_desktop_app`) until config version 7, which removed it.

- The desktop app presents a secret that the daemon makes at every start
  (`desktop-credential/credential`, readable only by you). What the daemon checks is that
  secret, on the desktop app's own port: a program of your own user that reads the file can
  present it too.
- A browser at `http://127.0.0.1:8080` shows a short notice that Station Manager is operated
  from its desktop app, and nothing else. Every other request without the secret is refused
  (`403 desktop_app_required`). The health check `GET /v1/healthz` still answers.
- A plain `curl` to the daemon is refused.
- If the daemon cannot make or read the secret, cannot read its identity, or cannot open the
  desktop app's port (8443 by default), it does not stay up, and `smd.log` says why.
- From a source checkout, two tools go through the same door as the desktop app
  (`scripts/smd_client.py`): `scripts/ukeicc-cabrillo.py --from-daemon` and
  `scripts/tune-duration-probe.sh`. They are not in the RPM.

To replace the secret, stop the daemon, delete the `desktop-credential` directory and start
the daemon. Then close the desktop app and open it again; until you do, it says the daemon no
longer accepts it.

---

## 7. Update

```
sudo dnf install /path/to/station-manager-<newer-version>.x86_64.rpm \
                 /path/to/station-manager-desktop.x86_64.rpm
smd config-check
systemctl --user daemon-reload
systemctl --user restart smd
```

Both packages are updated in that one command, each at the new version. The desktop app
requires exactly the daemon's version, so the daemon's package on its own is refused while
the desktop app is installed, and so is a desktop package of another version. After the
restart, close the desktop app if it is open and open it again, so that the new version of it
is the one running.

`smd config-check` runs the NEW binary against your live `config.json` while the
old daemon is still serving: it reports unknown keys (paths only, values
omitted), anything the new version's validation would refuse (these
diagnostics can name ordinary configured values such as a forwarder name or
an action), any enabled forwarder it could not construct (forwarder name
and fault code only; the constructor's own message is never printed), and a
`config.json` folder or `data_dir` path that names more than one folder. From
config version 6 the on/off state of each destination lives in the archive's
destination bindings, which config-check does not open; they are checked at
startup. Fix
whatever it names before the restart. A clean check does not test databases
or listeners; the restart does.

The first update to a build with the station lock (see "One `smd` per
station"): until the restart, the old daemon still serving holds no lock,
so an offline command run before the restart (`smd import`,
`smd restore`, a real `smd provision`) is not refused. Stop the daemon by
hand first (`smctl stop`), as before. From the restart on, the lock
applies.

Your data directory survives the upgrade — `dnf` only manages the
files it installed (the binary and the unit). Database schema
migrations are applied automatically on daemon startup.

A full station backup is `config.json` (the archive catalogue lives in
it), every QSO archive — the adopted `db/station-manager.db` and each
managed `db/qso-archives/<id>.db` — plus the station-global
`db/reference.db` and `db/evidence.db`. A single copy of the active
database is no longer a full backup once a second archive exists. The
databases run in WAL mode, so a plain file copy taken while the daemon
runs is not necessarily consistent: stop the daemon first
(`systemctl --user stop smd`), or take each database with SQLite's
online backup (for example `sqlite3 <file> ".backup <copy>"`), never a
live `cp`.

### There is no rollback to an older build

An upgrade is one-way. At its first start a newer build rewrites `config.json` to its own
config version and migrates the databases to its own schema, and an older build refuses
both: a `config.json` with a newer `version` or a key it does not know, and a database at a
schema it does not ship. The first start of this version rewrites `config.json` to version
7. To run an older build again you need the files as that build left them, so take the
backup described above before you upgrade.

`smd config-downgrade` and `smd db-downgrade` were removed; each name is refused and
changes nothing. A database is migrated up only: a file an older build left is brought to
the current schema when it is opened, and there is no step back.

If the new version needs a file-only `config.json` key that the old
daemon does not know (for example the SM Cloud `allow_insecure_http`
acknowledgement), add it only once the old daemon is stopped: a daemon
refuses to start on a key it does not recognise (ADR 0074, unknown-key
rejection), so the old build would refuse the edited file if it were
restarted. Stop the old daemon, add the key, install the new build, run
`smd config-check`, then start.

Known: upgrading from 2.0.0-alpha.1 to alpha.2 with a `qrzcq` forwarder
in the config (enabled or not) refuses to start with `type "qrzcq" does
not support action "update"`, because alpha.1 wrote the old all-actions
default. Set that forwarder's `action_filter` to `["insert"]` (or remove
the key) and start again. From alpha.3 the daemon reconciles exactly that
alpha.1-written shape itself at load (and `smd config-check` shows the
file loading); any other unsupported action is still refused.

---

## 8. Live FT8 decode (optional)

FT8 decode is off by default and opt-in. The daemon decodes live
receive audio into "heard this" log lines — **a decode is not a QSO**;
nothing is written to your logbook or upload queue. It's a monitoring
aid, not a logger.

Two prerequisites:

1. **A CGO build of the daemon.** The shipped RPM is already a CGO +
   PocketFFT build, so live capture works out of the box — no separate
   build step. (Only the CGO-free fallback build can't open a sound
   device; if you somehow run that one it logs "capture unavailable;
   subsystem idle" and stays up.) For a local dogfood build the
   equivalent is `SM_FFT=pocketfft task deploy:local:dev`. **PocketFFT
   (not the plain gonum CGO build) is the supported flavour for live FT8
   *transmit*:**
   answering a CQ must finish decoding within ~1.7 s of the slot boundary
   to reply in time, and PocketFFT's faster decode stays comfortably inside
   that on typical hardware (gonum is borderline with OSD on — a missed slot
   simply retries the message a cycle later, never a lost QSO). See
   `docs/ft8.md` for the timing detail. Nothing else is needed to keep the
   timing healthy beyond not pinning the CPU during a QSO.
2. **Receive audio routed to a capture device** — typically the rig's
   USB audio codec, set on the rig profile (see "Connecting a rig (CAT)").

The capture devices the daemon sees are listed in the app's Settings → Rigs (see
"Connecting a rig (CAT)").

Take the rig codec's `name`, set it as the active rig's `audio.rx`, and turn
FT8 on in `config.json`:

```json
"ft8": { "enabled": true, "enable_osd": true },
"rigs": [
  { "id": 1, "model": "yaesu-ftdx10", "port": "...",
    "audio": { "rx": "<capture name>", "tx": "<playback name>" } }
]
```

The daemon resolves the device **by name** (ADR 0028), so it survives index
reordering across reboots; an empty/absent `audio.rx` falls back to the system
default capture device. `enable_osd` (default **true**, so you can omit it)
turns on go-ft8's deeper OSD fallback decode — it recovers weak signals that
basic decoding misses, at a small CPU cost well within the 15-second budget;
set it to `false` only if you want the faster, shallower decode.

Enabling FT8 does **not** make the daemon hold the capture device the
whole time it runs. Capture is acquired only while you have the FT8
view open in the SPA, and released a few seconds after you leave it —
so an idle daemon with FT8 enabled leaves the sound device free for
other software. (The first decode after you open the view can take up
to one 15-second slot to appear.)

Restart the daemon (`smctl restart`), then open the **FT8 view** in the SPA —
capture starts when you do, and decodes appear in Band Activity. Per-decode log
lines are **debug**-level (a 12–16×/slot firehose), so they don't show at the
default log level. To capture the decode stream durably, enable the **decode
log** (`ft8.decode_log` — a JTDX `ALL.TXT`-style file; see `docs/ft8.md`); for a
one-off look, raise the daemon to debug level and:

```
journalctl --user -u smd -f | grep "ft8 decode"
```

To smoke-test capture without the daemon — **from a source checkout** (the probe
isn't shipped in the RPM) — run the live slot scheduler and print decodes per
UTC slot:

```
CGO_ENABLED=1 go run ./cmd/ft8-capture-probe -scheduler -slots=4 -device=1
```

Healthy output is one slot every 15 s on the UTC :00/:15/:30/:45
boundary, a non-trivial peak amplitude, and decoded messages. A
near-zero peak means the input is muted, the wrong device, or
unconnected.

---

## 9. Building the release RPM (maintainers)

The shipped RPM is the **CGO + PocketFFT** (live-FT8) build. Because that
build is dynamically linked to glibc — live capture `dlopen`s the audio
backend, which rules out a fully static binary — it must be built on the
**oldest glibc** you intend to support, or it won't start on older distros
(`version 'GLIBC_2.xx' not found`). `scripts/release.sh` does exactly that in
an **AlmaLinux 8** container (glibc 2.28 → runs on RHEL 8+, Fedora incl. 43,
recent openSUSE):

```
scripts/release.sh 2.0.0-alpha.2
```

It builds the SPA on the host, then compiles the binary and packages the RPM
inside the container (via nfpm — no `rpmbuild`). Output lands in
`build/release/*.rpm`. Needs `podman` (or `SM_CONTAINER_ENGINE=docker`) and
network on the **first** run to build the cached builder image.

Do **not** build a release with a bare `SM_FFT=pocketfft scripts/release-rpm.sh`
on your own (newer) Fedora — that binary is pinned to your machine's glibc and
may fail to start on the target. `release-rpm.sh` deliberately stays CGO-free by
default so an accidental local build can't ship a glibc-broken binary; the
container is what supplies the old-glibc baseline.

`scripts/release.sh` builds the daemon's RPM only. The desktop app's RPM is built by
`task rpm:desktop` ([`desktop/README.md`](../desktop/README.md), "The installable package"),
which takes its version from Git and not from an argument. The two install together only
when their versions are equal, so check both before handing them out:
`rpm -qp --qf '%{NAME} %{VERSION}-%{RELEASE}\n' <each file>`.

Only RPMs are built today (RPM distros — decided 2026-06-20, first external
deploy). A portable tarball / `.deb` for Debian/Ubuntu isn't built yet; nfpm can
emit them from the same `nfpm.yaml` when a non-RPM target appears.

---

## 10. Uninstall

Stop and disable the user service first (so its enable-symlink is cleaned
while the unit file still exists), then remove the package:

```
systemctl --user disable --now smd
sudo dnf remove station-manager-desktop station-manager
systemctl --user daemon-reload    # clear the removed unit from systemd's view
```

These are manual `--user` steps for the same reason install is: smd is a
`--user` service, and `dnf remove` runs as root with no operator session, so
the package can't disable a per-user unit or unwind per-user lingering on its
own (see the "No postinstall scriptlet" note in `nfpm.yaml`).

If you enabled lingering in §3 **solely** for Station Manager, disable it too —
skip this if you rely on lingering for other `--user` services:

```
loginctl disable-linger "$USER"
```

The data directory at `~/.local/share/station-manager/` is left in
place. Remove it manually if you want a fully clean uninstall:

```
rm -rf ~/.local/share/station-manager/
```

Back it up first if you have any QSOs you want to keep — that
directory contains your entire logbook.
