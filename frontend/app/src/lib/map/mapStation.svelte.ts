/**
 * The station's configuration as the Map draws with it (W-0029 part 7;
 * codex-303): its grid, where every arc starts, and the operator's band
 * colours. The page's boot reads the configuration once and main.ts applies it
 * here with the rest of the station context; the Map reads it again nowhere, so
 * the Map and the page it runs in cannot disagree about it, and a Map whose
 * configuration could not be read still says what it knows of the session.
 *
 * A module of its own so the page's eager bundle carries this and not the Map.
 */

export interface MapStation {
    /** The boot's read of the configuration answered. */
    configOk: boolean;
    /** The station's Maidenhead grid; '' when none is set. */
    grid: string;
    /** Operator band-colour overrides (config `map.band_colors`). */
    bandColors: Record<string, string>;
}

export const mapStation = $state<MapStation>({ configOk: false, grid: '', bandColors: {} });

/** main.ts, as the station context is applied. */
export function setMapStation(s: MapStation): void {
    mapStation.configOk = s.configOk;
    mapStation.grid = s.grid;
    mapStation.bandColors = s.bandColors;
}
