# Bloem "Cinema" UI: Velvet in Silo's design, from Silo's own components

Jim, 2026-12-01, after phase 1 of the Silo-style player: "we need to go deeper" — the full Silo watch
experience now, ported from Silo's actual components, and the whole app redesigned in the same pass.
Supersedes the phase order of `docs/superpowers/specs/2026-12-01-bloem-silo-player.md` (its content stands).

## Licence

Silo (`~/projects/silo/silo-server`) is AGPL-3.0-or-later; Velvet is AGPL-3.0-only. Code ported from Silo is
compatible; each ported file says so in its header (`Ported from Silo web/src/...`). Silo's name and marks are
not used (TRADEMARK.md).

## Constraints

- No npm dependency changes. Silo's UI libraries are replaced: `cn` (clsx + tailwind-merge) by a small joiner;
  `cva` by variant maps; lucide-react by copied SVG paths (ISC); embla by CSS scroll-snap; Radix by headlessui
  or plain elements; framer-motion by CSS; sonner unused. Silo's Outfit font files are copied (OFL).
- Tailwind 3.4 (Velvet) vs Silo's v4 `@theme`: Silo's semantic tokens become CSS variables plus colour names in
  `tailwind.config.js` (`background`, `foreground`, `surface`, `surface-raised`, `muted-foreground`, `primary`,
  `border`, `card`...), so ported class names keep working.
- New code under `apps/web/src/bloem/cinema/`; upstream files change through small seams (`seams.md`).
- Playback stays Velvet's (sessions, resume, VR, interactive devices, versions, clips); ported player
  components are driven by Vidstack state.

## Phases (each committed, tested, deployed)

1. **Foundation:** Silo's Midnight Cinema tokens, fonts, glass/surface/badge/hero utility classes, Button,
   icon set, scroll-snap carousel row, poster/landscape cards. The app background and type switch to it.
2. **Watch mode:** a full-screen `/watch/$id` overlay hosting the player with Silo's PlayerControls, SeekBar,
   CircleButton, VolumeControl and bottom-sheet menus; minimise to Silo's floating playback bar; Exit returns to
   where playback started. Up Next: Silo's NextEpisodeOverlay (last 30 s, 10 s countdown) and the post-roll
   "Playing next" screen, from the continuation list or More like this. Resume from the scene page.
3. **Scene page:** Silo's DetailHero (backdrop, scrims, ambient glow, poster, metadata badges), ActionBar
   (Play/Resume pill with progress fill, resume dialog, favourite, more), cast row (performers), chapters row
   (markers), More like this row. Movies use the same page.
4. **App shell and browse:** Silo's sidebar (desktop) and bottom bar (phone), page shell widths, home as
   carousel rows (continue watching, recently added, per-studio), Silo item cards in the windowed grids,
   performer and studio pages after Silo's person page, search results in the same cards.
5. **Phone pass:** fullscreen-on-play, landscape lock where supported, safe areas, 375/430/768 px checks.

Each phase is checked in a headless browser (desktop and phone) before deploy.
