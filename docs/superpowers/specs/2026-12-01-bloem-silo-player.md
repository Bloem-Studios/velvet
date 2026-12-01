# Bloem: a Silo-style player and scene page

Jim, 2026-12-01: "Can you redo the UI too? It really does suck ass." Chosen: look like Silo; player first,
then the rest; fix the controls, the page around the player, phone/tablet playback and moving between scenes.

Sources: Silo's web client (`~/projects/silo/silo-server/web/src/player/*`, `pages/ItemDetail/*`, `app.css`
"Cinema Glass" tokens) and Velvet's playback stack (`VidstackVideoPlayer.tsx`, `CanonicalPlaybackPlayer.tsx`,
`CanonicalSceneDetail.tsx`, `useScenePlayback`, `playbackTrust`, `continuationStore`).

## Constraints (fork rules)

- No new npm dependencies (the build refuses package.json/lock/patches changes): no lucide-react,
  framer-motion or Radix. Use heroicons, headlessui, Vidstack, hls.js and CSS that Velvet already has.
- Keep Velvet's playback engine: Vidstack plus the session/plan protocol, resume reporting, VR180 surface,
  interactive devices, version switching, A-B loop and clips. Replace only what you see.
- Upstream files change through small seams; new code lives in `apps/web/src/bloem/player/`.

## What changes

### 1. The player chrome (replaces Vidstack's DefaultVideoLayout)
A Bloem layout built from Vidstack's primitives, styled after Silo:
- **Centre:** a 64 px white play/pause disc (Silo's breathing halo while paused), frosted-glass discs for
  skip back 10 s / forward 30 s, and previous/next scene when there is a list.
- **Bottom:** a thin white seek bar (3 px, 5 px on hover/touch, 44 px hit area) with Velvet's sprite scrub
  thumbnails (better than Silo's chapter-only previews), marker ticks, and a time read-out; title and
  studio · date on the left; volume, captions, settings, VR, PiP and fullscreen on the right.
- **Settings:** one menu with Quality/Version, Audio, Captions, Speed, A-B loop and clip, Play converted. On
  touch it opens as a bottom sheet (Silo's).
- **Behaviour:** controls hide 3 s after the last move while playing, never while paused; the cursor hides too.
  Keyboard: Space/K play, F fullscreen, M mute, C captions, P PiP, arrows skip/volume, Esc closes menus.
  Touch: a tap shows/hides controls; double-tap left third back, right third forward, middle play/pause,
  with a "-10 s / +30 s" ripple. Buffering spinner only after 500 ms of stalling.
- The interactive-device controls and VR view keep working, restyled into the same chrome.

### 2. Watch mode and the scene page
- **Watch mode:** pressing Play turns the player edge-to-edge (black, over the app shell, safe areas
  respected) with a top-left minimise (to the existing mini player) and Exit. Exit returns to the scene page
  at the same scroll position.
- **Scene page (before playing):** Silo's detail hero: the scene's backdrop/cover full-bleed with scrims,
  title, studio, date, duration, resolution badges, and a **Play / Resume** pill with a progress fill
  ("Resume at 12:34" / "Start over" when partly watched). Below: performers as a portrait row, tags as chips,
  description, markers as a chapter row, and More like this.
- Movies keep Bloem's MoviePage hero, moved onto the same components.

### 3. Moving between scenes
- Previous/next scene in the controls (from the list you came from: grid, search, performer, playlist).
- **Up next:** in the last 30 s a "Playing next" card with a 10 s ring countdown and Play now / Cancel; at the
  end it plays the next scene. With no list, "More like this" supplies the next scene. An Autoplay on/off
  toggle is remembered.
- Exit from watch mode and Back go to the page you started from, not through every scene you skipped to.

### 4. Phone and tablet
- Play goes fullscreen on phones (landscape lock where the browser allows it; iOS uses native fullscreen).
- 48 px controls, menus as bottom sheets, volume hidden (hardware buttons), safe-area insets.
- The mini player works on tablets (768 px and up already); phones keep watch mode.

## Phases (each shipped and deployed on its own)

1. Player chrome (section 1) inside today's page. Tests: replace the DefaultVideoLayout slot tests with
   tests of the Bloem layout; keep the session/resume tests unchanged.
2. Watch mode and the new scene page (section 2).
3. Up next, autoplay and navigation (section 3).
4. Phone/tablet pass (section 4), checked at 375/430/768 px in a headless browser.
5. The rest of the app in the same style: navigation, home rows, grids, performer/studio pages.

## Out of scope for now

Silo's Watch Together, subtitle search/AI translation, and its playback protocol (Velvet keeps its own).
