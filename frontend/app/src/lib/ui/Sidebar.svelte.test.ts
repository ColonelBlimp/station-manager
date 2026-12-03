// The sidebar's bottom-utilities Map link is the app's ONLY entry point to the
// Map — the Session tile carried a duplicate until 2026-07-25, and this
// coverage moved here when that one was removed. The Map opens in a window of
// its own: the link asks for a new window for /map, which the desktop shell
// sees and answers with its one Map window (W-0029 part 7, E;
// desktop/src/mapwindow.mjs). Losing target="_blank" would load the Map in the
// main window, unmounting a live FT8 run.

import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/svelte';
import Sidebar from './Sidebar.svelte';

describe('Sidebar map link', () => {
    it('asks for the Map in a window of its own', () => {
        render(Sidebar);

        const link = screen.getByRole('link', { name: /Map/ });
        expect(link).toHaveAttribute('target', '_blank');
        expect(link).toHaveAttribute('rel', 'noopener');
        expect(link.getAttribute('href')).toMatch(/map$/);
        expect(link).toHaveAttribute('title', 'Open the Map');
    });
});

// The Manual is a separate zero-JS site (ADR 0036). Opening it in the app's own
// tab unmounts the SPA — the same hazard the Map pin above guards, seen on the
// alpha.2 fresh deployment (dogfood Finding #4, W-0012): the operator lost the
// Operate view to the manual twice. It must open in a new tab, like Map.
describe('Sidebar manual link', () => {
    it('opens the manual in a new tab without leaking the opener', () => {
        render(Sidebar);
        const link = screen.getByRole('link', { name: /Manual/ });
        expect(link).toHaveAttribute('target', '_blank');
        expect(link.getAttribute('rel')).toContain('noopener');
        expect(link.getAttribute('href')).toBe('/manual/');
    });
});

// ADR 0044 amendment 2026-09-14: the Dashboard is retired, so the nav offers
// Operate, Logbook and Settings only — no dead entry that lands on a placeholder.
describe('Sidebar nav without a Dashboard', () => {
    it('offers no Dashboard entry; Logbook and Settings remain', () => {
        render(Sidebar);
        expect(screen.queryByTitle('Dashboard')).toBeNull();
        expect(screen.getByTitle('Logbook')).toBeTruthy();
        expect(screen.getByTitle('Settings')).toBeTruthy();
    });
});

// W-0020 AC1: Station Events sits between Logbook and Settings — a full page,
// the replacement for the header's notification slide-over.
describe('Sidebar Station Events entry', () => {
    it('lists Station Events between Logbook and Settings', () => {
        render(Sidebar);
        const titles = screen
            .getAllByRole('button')
            .map((b) => b.getAttribute('title'))
            .filter((t) => t === 'Logbook' || t === 'Station Events' || t === 'Settings');
        expect(titles).toEqual(['Logbook', 'Station Events', 'Settings']);
    });
});
