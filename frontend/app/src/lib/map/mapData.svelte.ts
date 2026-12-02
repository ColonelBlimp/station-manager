/**
 * The Map's data (W-0029 part 7; ADR 0100 §7; the operator's rulings of
 * 2026-11-28): the open operating session, drawn from the Session's OWN rows.
 *
 * The Map reads no contact of its own. A page on the Map route runs the same
 * start as the main window, so its Session module already holds the daemon's
 * members, kept current by the event stream under every rule part 6 proved (the
 * archive, the generation, the order of reads, being behind). The Map draws
 * `session.qsos` and nothing else: it cannot show another session, or a
 * contact that is not a member, because it has no other source. There is no
 * time window: a member is drawn whatever its time, and nothing else is.
 *
 * What it adds is how a member is drawn: a point from its coordinates when it
 * has no grid or they agree with it, else from the grid's cell, and with
 * neither it is counted and not drawn (a missing location removes no member);
 * and the station's grid and band colours, from the configuration the page's
 * boot read (mapStation.svelte.ts): the Map does not read it again (codex-303).
 *
 * What the Map says when it draws nothing, and why, is `whatTheMapShows`: two
 * layers, whether the session's state is known (the recovery gate's own state
 * on this route, and whether a read of it since has failed) and, for an open
 * session, whether its contacts are.
 */

import { openLogEvents } from '../api/log-events';
import { storageRemove } from '../utils/storage';
import {
    gridToCell,
    gridToDecimal,
    haversineKm,
    calculateBearing,
    type GridCell,
} from '../utils/bearing';
import { normalizeBand } from './bandColors';
import type { LatLon } from './engine';
import { sessionMayHaveChanged, type SessionQso } from '../operate/session.svelte';
import type { RecoveryStatus } from '../recovery.svelte';
import { MAP_WORDS } from './mapWords';
import type { MapStation } from './mapStation.svelte';

/** What earlier builds kept for the time window, removed and never read (A3). */
const RETIRED_WINDOW_KEY = 'sm-map-window';

/** One drawable contact: everything WorldMap and the tooltip need. */
export interface MapQso {
    /** The member's UUID: the same key the Session panel's row has. */
    key: string;
    call: string;
    /** Normalised band token ("20m"), '' when the row carries none. */
    band: string;
    point: LatLon;
    label: string;
}

/** What a contact's location is read from. */
export interface Located {
    call?: string;
    gridsquare?: string;
    lat?: string;
    lon?: string;
}

/** Coordinates that disagree with their own grid, warned about once each. */
// A plain Set, not SvelteSet: nothing renders from this and nothing should. It
// exists only to keep a console warning from repeating.
// eslint-disable-next-line svelte/prefer-svelte-reactivity
const gridConflictSeen = new Set<string>();

/** Whether a coordinate pair falls inside the cell its locator declares.
 *  Inclusive at the edges: the operator chose no margin. */
function agreesWithCell(lat: number, lon: number, cell: GridCell): boolean {
    return (
        Math.abs(lat - cell.lat) <= cell.latSpan / 2 && Math.abs(lon - cell.lon) <= cell.lonSpan / 2
    );
}

/** Far-end coordinates: the record's decimal lat/lon when it agrees with the
 *  station's own gridsquare, else the grid's cell centre, else null (not drawn).
 *  parseFloat rejects import-era ADIF Location strings ("N051 30.000"), which
 *  fall to the grid.
 *
 *  Coordinates are preferred because they are more precise than a cell, but only
 *  while they are consistent with it: QRZ returns lat/lon and grid as independent
 *  fields, so a station can carry a correct grid beside coordinates for somewhere
 *  else entirely (two rows of the dogfood log drew arcs to the South Pole). With
 *  NO usable grid the coordinates are used as given: there is nothing to
 *  contradict them, and a plausibility rule would relocate stations on a guess. */
export function rowPoint(q: Located): LatLon | null {
    const lat = Number.parseFloat(q.lat ?? '');
    const lon = Number.parseFloat(q.lon ?? '');
    const cell = gridToCell(q.gridsquare ?? '');
    if (!Number.isFinite(lat) || !Number.isFinite(lon)) {
        return cell === null ? null : { lat: cell.lat, lon: cell.lon };
    }
    if (cell === null || agreesWithCell(lat, lon, cell)) return { lat, lon };
    const key = `${q.call ?? ''}|${q.gridsquare ?? ''}|${q.lat ?? ''}|${q.lon ?? ''}`;
    if (!gridConflictSeen.has(key)) {
        gridConflictSeen.add(key);
        console.warn(
            `[map-data] ${q.call ?? '(no call)'} coordinates ${lat},${lon} fall outside grid ${q.gridsquare}; plotting the grid`
        );
    }
    return { lat: cell.lat, lon: cell.lon };
}

/** Tooltip line: call · grid · distance · short-path bearing · band · mode. */
export function qsoLabel(
    q: { call?: string; gridsquare?: string; band?: string; mode?: string },
    point: LatLon,
    origin: LatLon | null
): string {
    const parts = [q.call ?? '?'];
    if (q.gridsquare) parts.push(q.gridsquare);
    if (origin !== null) {
        const km = Math.ceil(haversineKm(origin.lat, origin.lon, point.lat, point.lon));
        const brg = calculateBearing(origin.lat, origin.lon, point.lat, point.lon);
        parts.push(`${km.toLocaleString()} km`, `${brg.toFixed(1)}°`);
    }
    if (q.band) parts.push(q.band);
    if (q.mode) parts.push(q.mode);
    return parts.join(' · ');
}

/** The session's members that can be drawn, newest first, as the rows are. */
export function mapRows(rows: readonly SessionQso[], origin: LatLon | null): MapQso[] {
    return rows.flatMap((q) => {
        const point = rowPoint({
            call: q.callsign,
            gridsquare: q.gridsquare,
            lat: q.lat,
            lon: q.lon,
        });
        if (point === null) return [];
        return [
            {
                key: q.uuid ?? String(q.id),
                call: q.callsign,
                band: normalizeBand(q.band),
                point,
                label: qsoLabel(
                    { call: q.callsign, gridsquare: q.gridsquare, band: q.band, mode: q.mode },
                    point,
                    origin
                ),
            },
        ];
    });
}

/** Where every arc starts: the station's grid, from the configuration the
 *  page booted with; null when it could not be read or names no grid. */
export function stationOrigin(s: MapStation): LatLon | null {
    return s.configOk ? gridToDecimal(s.grid) : null;
}

export { MAP_WORDS } from './mapWords';

/**
 * What the Map shows: a message in place of the arcs (with what "Try again"
 * reads, if anything), or the session's rows (with whether they are empty, and
 * whether they may be out of date). Two layers (codex-301): first whether the
 * session's state is known, then, for an open session, whether its contacts are.
 * Only an open session's rows are ever drawn: while the gate withholds, the
 * Session may still hold the rows it had, and they are not shown (B1.1).
 * A message says whether it is of an open session the Map knows of (`open`):
 * only then does the header say when that session started (codex-303).
 */
export type MapShows =
    | { kind: 'message'; text: string; retry: 'state' | 'rows' | null; open: boolean }
    | { kind: 'rows'; empty: boolean; stale: boolean };

export function whatTheMapShows(
    gate: { status: RecoveryStatus; error: string },
    s: {
        state: string | null;
        rows: string;
        error: string;
        count: number;
        behind: boolean;
        hold: string;
        stateUnread: boolean;
        rowsUnread: boolean;
    },
    configOk: boolean
): MapShows {
    const message = (
        text: string,
        retry: 'state' | 'rows' | null = null,
        open = false
    ): MapShows => ({ kind: 'message', text, retry, open });
    const withReason = (words: string, reason: string): string => `${words} ${reason}`.trim();
    if (gate.status === 'loading') return message(MAP_WORDS.reading);
    if (gate.status === 'unreadable') {
        return message(withReason(MAP_WORDS.unreadable, gate.error), 'state');
    }
    // A read of the state since the one drawn has failed, and the gate, which
    // keeps what it showed through an ordinary failed refresh, is clear. With
    // the session's contacts on screen they stay, said to be possibly out of
    // date (below: the Session is behind). With nothing on screen the state
    // drawn is all the Map would show, and it is no longer known (codex-303);
    // nor while "Try again" reads it, until a read is drawn (codex-304).
    const rowsOnScreen = s.state === 'open' && s.count > 0;
    if (s.stateUnread && !rowsOnScreen) return message(MAP_WORDS.unreadable, 'state');
    // Recovery pending needs no test of the gate's own: the gate hands every
    // state it draws to the Session (sessionStateDrawn), the question included.
    switch (s.state) {
        case 'open':
            break;
        case 'archive_switching':
            return message(MAP_WORDS.switching);
        case 'none':
            return message(MAP_WORDS.none);
        case 'setup_pending':
            return message(MAP_WORDS.setup);
        case 'recovery_pending':
            return message(MAP_WORDS.recovery);
        default:
            return message(MAP_WORDS.reading);
    }
    if (s.count > 0) {
        // The configuration the arcs are drawn with could not be read: said
        // where the contacts would be drawn, and nowhere else (codex-303).
        if (!configOk) return message(MAP_WORDS.noConfig, null, true);
        // Possibly out of date from the moment a read fails until one has
        // answered: while "Try again" reads, the rows on screen are still the
        // ones that could not be refreshed (codex-305).
        const failed = s.hold === 'failed' || s.rowsUnread || s.stateUnread;
        return { kind: 'rows', empty: false, stale: s.behind && failed };
    }
    if (s.rows === 'failed')
        return message(withReason(MAP_WORDS.contactsUnreadable, s.error), 'rows', true);
    if (s.rows === 'ok') return { kind: 'rows', empty: true, stale: false };
    return message(MAP_WORDS.readingContacts, null, true);
}

/** "37 contacts · 30 on the map", "· 12 on 20m" under a band filter, and with
 *  no station grid, what cannot be drawn (A4, A7). */
export function mapCount(
    members: number,
    drawable: number,
    shown: number,
    band: string,
    hasOrigin: boolean
): string {
    const contacts = `${members.toLocaleString()} contact${members === 1 ? '' : 's'}`;
    if (!hasOrigin) return `${contacts} · none can be drawn: the station's grid is not set`;
    const filtered = band === '' ? '' : ` · ${shown.toLocaleString()} on ${band}`;
    return `${contacts} · ${drawable.toLocaleString()} on the map${filtered}`;
}

export const mapData = $state<{ live: boolean }>({
    /** The event stream is up: the arcs follow the session live. */
    live: false,
});

/**
 * Bring the view up: the live indicator on the shell's event stream (which the
 * page already holds: this adds a subscriber, not a stream, and joining it open
 * says so at once), and the catch-up when the page is shown again. The
 * indicator says what the stream does, whatever became of the configuration
 * (codex-303). Returns the teardown.
 */
export function startMapData(): () => void {
    storageRemove(RETIRED_WINDOW_KEY);
    document.addEventListener('visibilitychange', onVisibilityCatchUp);
    const closeEvents = openLogEvents({
        onOpen: () => {
            mapData.live = true;
        },
        onTransportError: () => {
            mapData.live = false;
        },
        // The contacts follow the Session module's own subscriber; this one
        // only says whether the stream is up.
        onQsoChanged: () => {},
    });
    return () => {
        document.removeEventListener('visibilitychange', onVisibilityCatchUp);
        closeEvents();
        mapData.live = false;
    };
}

// A page that was hidden may have missed what happened meanwhile: timers are
// throttled and a stream can die silently (dogfood 2026-07-18). Shown again, it
// reads the state, and the rows of the session it then shows, as when the
// session may have changed. That covers a session changed while hidden, one
// opened while a Map showed none, and the same session with a member edited or
// deleted and the event missed: the rows are read even when the state drawn is
// the one already shown (codex-301, codex-302).
function onVisibilityCatchUp(): void {
    if (!document.hidden) sessionMayHaveChanged();
}
