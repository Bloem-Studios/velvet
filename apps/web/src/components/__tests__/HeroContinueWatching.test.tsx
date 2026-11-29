// src/components/__tests__/HeroContinueWatching.test.tsx
import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { TanStackRouterTestProvider as MemoryRouter } from '../../test/TanStackRouterTestProvider';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import HeroContinueWatching from '../HeroContinueWatching';
import { AppScrollSurfaceProvider } from '../../app/context/AppScrollSurfaceProvider';
import {
  ReducedMotionContext,
  useWebMotionPolicy,
  type MotionPreference,
} from '../../platform/velvet/webMotionPolicy';
import { setDiscreetMode } from '../../modules/discreet/discreetMode';
import type { SceneWithPlaybackProgress } from '../../modules/homepage/homeFeed';

const policy = vi.hoisted(() => ({ imagesAllowed: true }));
vi.mock('../../app/context/ClientPolicyProvider', () => ({
  useClientPolicy: () => ({ imagesAllowed: policy.imagesAllowed }),
}));

const COVER = '/api/v1/libraries/lib-1/generated-assets/asset-1/content';
const BACKUP = '/api/v1/libraries/lib-1/generated-assets/asset-2/backup-still?v=3';

const mockScene: SceneWithPlaybackProgress = {
  id: '123',
  libraryId: 'lib-1',
  title: 'Test Scene',
  studio: { id: 's1', name: 'Test Studio' },
  performers: [{ id: 'p1', name: 'Performer A' }],
  paths: { screenshot: COVER },
  files: [{ duration: 1800 }],
  _playbackProgress: {
    sceneId: '123',
    positionSeconds: 600,
    durationSeconds: 1800,
    completed: false,
    updatedAt: Date.now(),
  },
};

function MotionPolicyFixture({
  preference,
  children,
}: {
  preference: MotionPreference;
  children: React.ReactNode;
}) {
  const reducedMotion = useWebMotionPolicy(preference);
  return (
    <ReducedMotionContext.Provider value={reducedMotion}>{children}</ReducedMotionContext.Provider>
  );
}

const renderHero = (
  scene: SceneWithPlaybackProgress | null,
  surface: HTMLElement | null = null,
  onRender = vi.fn(),
  preference: MotionPreference = 'device'
) => {
  const hero = (choice: MotionPreference) => (
    <MemoryRouter renderDirect>
      <MotionPolicyFixture preference={choice}>
        <AppScrollSurfaceProvider scrollElement={surface}>
          <React.Profiler id="hero" onRender={onRender}>
            <HeroContinueWatching scene={scene} />
          </React.Profiler>
        </AppScrollSurfaceProvider>
      </MotionPolicyFixture>
    </MemoryRouter>
  );
  const view = render(hero(preference));
  return { ...view, changeMotion: (choice: MotionPreference) => view.rerender(hero(choice)) };
};

const backdrop = (container: HTMLElement) =>
  container.querySelector<HTMLImageElement>('[data-testid="hero-backdrop"]');

describe('HeroContinueWatching', () => {
  beforeEach(() => {
    policy.imagesAllowed = true;
  });

  it('renders the scene title', () => {
    renderHero(mockScene);
    expect(screen.getByText('Test Scene')).toBeTruthy();
  });

  it('renders Resume and Details buttons', () => {
    renderHero(mockScene);
    expect(screen.getByRole('link', { name: /resume/i })).toBeTruthy();
    expect(screen.getByRole('link', { name: /details/i })).toBeTruthy();
  });

  it('shows the progress and the time left', () => {
    renderHero(mockScene);
    // 600 of 1800 seconds watched.
    expect(screen.getByRole('progressbar').getAttribute('aria-valuenow')).toBe('33');
    expect(screen.getByText('20 min remaining of 30:00')).toBeTruthy();
  });

  it('shows the total duration and a sliver of progress near the start', () => {
    renderHero({
      ...mockScene,
      files: [{ duration: 2700 }],
      _playbackProgress: {
        ...mockScene._playbackProgress,
        positionSeconds: 1,
        durationSeconds: 4466,
      },
    });

    expect(screen.queryByText(/75 min remaining/)).not.toBeInTheDocument();
    expect(screen.getByText('1:14:26')).toBeInTheDocument();
    const progress = screen.getByRole('progressbar');
    expect(progress).toHaveAttribute('aria-valuenow', '0');
    expect(progress.firstElementChild).toHaveStyle(`transform: scaleX(${1 / 4466})`);
  });

  it.each([
    { positionSeconds: -20, durationSeconds: -1, label: '30:00', watched: '0' },
    {
      positionSeconds: 600,
      durationSeconds: NaN,
      label: '20 min remaining of 30:00',
      watched: '33',
    },
    {
      positionSeconds: 1900,
      durationSeconds: 1800,
      label: '0 min remaining of 30:00',
      watched: '100',
    },
    { positionSeconds: 35, durationSeconds: 45, label: '0:10 remaining of 0:45', watched: '78' },
  ])(
    'bounds the progress and shows $label for $positionSeconds seconds',
    ({ positionSeconds, durationSeconds, label, watched }) => {
      renderHero({
        ...mockScene,
        _playbackProgress: { ...mockScene._playbackProgress, positionSeconds, durationSeconds },
      });

      expect(screen.getByText(label)).toBeInTheDocument();
      expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', watched);
    }
  );

  it('renders nothing when scene is null', () => {
    const { container } = renderHero(null);
    expect(container.firstChild).toBeNull();
  });

  it('falls back to safe studio and performer labels when names are missing', () => {
    renderHero({
      ...mockScene,
      studio: { id: 's2', name: '' },
      performers: [{ id: 'p2', name: '' }],
    });

    expect(screen.getByText('Unknown Studio')).toBeTruthy();
    expect(screen.getByText('Unknown Performer')).toBeTruthy();
  });

  // The hero hard-coded the placeholder and never showed the scene's picture.
  it("shows the scene's ready cover behind the text, not the placeholder", () => {
    const { container } = renderHero(mockScene);
    const image = backdrop(container);
    expect(image?.getAttribute('src')).toBe(COVER);
    expect(image?.getAttribute('data-cover')).toBe('cover');
    // The banner is the page's largest image: it loads eagerly.
    expect(image?.getAttribute('loading')).toBe('eager');
    expect(container.querySelector('img[src="/placeholder.svg"]')).toBeNull();
  });

  it('shows the backup still while the server holds the cover, then the placeholder if it fails', () => {
    const { container } = renderHero({
      ...mockScene,
      paths: { screenshot: '' },
      artworkWaiting: { backupUrl: BACKUP },
    });
    const image = backdrop(container)!;
    expect(image.getAttribute('src')).toBe(BACKUP);
    fireEvent.error(image);
    expect(backdrop(container)).toBeNull();
    expect(container.querySelector('img[src="/placeholder.svg"]')).toBeTruthy();
  });

  it('keeps the placeholder when the scene has no cover', () => {
    const { container } = renderHero({ ...mockScene, paths: { screenshot: '' } });
    expect(backdrop(container)).toBeNull();
    expect(container.querySelector('img[src="/placeholder.svg"]')).toBeTruthy();
  });

  it('never requests the cover when the client policy disallows images', () => {
    policy.imagesAllowed = false;
    const { container } = renderHero(mockScene);
    expect(container.querySelector(`img[src="${COVER}"]`)).toBeNull();
  });
});

describe('Continue Watching banner motion', () => {
  let intersect: (isIntersecting: boolean) => void;
  let frame: FrameRequestCallback | undefined;
  let media: MediaQueryList;
  const animation = { pause: vi.fn(), play: vi.fn(), cancel: vi.fn() };
  const animate = vi.fn(() => animation);

  beforeEach(() => {
    frame = undefined;
    policy.imagesAllowed = true;
    media = Object.assign(new EventTarget(), { matches: false }) as MediaQueryList;
    vi.stubGlobal('matchMedia', () => media);
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        constructor(callback: IntersectionObserverCallback) {
          intersect = (isIntersecting) =>
            act(() =>
              callback(
                [{ isIntersecting } as IntersectionObserverEntry],
                this as unknown as IntersectionObserver
              )
            );
        }
        observe() {}
        disconnect() {}
      }
    );
    vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
      frame = callback;
      return 1;
    });
    vi.stubGlobal('cancelAnimationFrame', () => {
      frame = undefined;
    });
    Object.defineProperty(HTMLElement.prototype, 'animate', { value: animate, configurable: true });
  });

  afterEach(() => {
    Reflect.deleteProperty(HTMLElement.prototype, 'animate');
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.clearAllMocks();
    setDiscreetMode(false);
  });

  const flushFrame = () => {
    const queued = frame;
    frame = undefined;
    act(() => queued?.(0));
  };

  it('follows live changes to the device motion preference by default', () => {
    const surface = document.createElement('main');
    const { container } = renderHero(mockScene, surface);
    expect(document.documentElement).toHaveAttribute('data-motion', 'allow');
    intersect(true);
    surface.scrollTop = 100;
    flushFrame();
    const layer = backdrop(container)?.parentElement?.parentElement;
    expect(layer?.style.transform).toContain('30px');

    Object.assign(media, { matches: true });
    fireEvent(media, new Event('change'));
    expect(document.documentElement).toHaveAttribute('data-motion', 'reduce');
    expect(animation.cancel).toHaveBeenCalled();
    expect(layer?.style.transform).toBe('');
    fireEvent.scroll(surface);
    expect(frame).toBeUndefined();

    Object.assign(media, { matches: false });
    fireEvent(media, new Event('change'));
    expect(document.documentElement).toHaveAttribute('data-motion', 'allow');
    intersect(true);
    expect(animate).toHaveBeenCalledTimes(2);
  });

  it('writes parallax once per frame from the app scroll surface without rendering the hero', () => {
    const surface = document.createElement('main');
    const onRender = vi.fn();
    const { container } = renderHero(mockScene, surface, onRender);
    intersect(true);
    flushFrame();
    expect(screen.queryByRole('button', { name: /banner motion/i })).toBeNull();
    expect(animate).toHaveBeenCalledWith(
      expect.any(Array),
      expect.objectContaining({
        duration: 25_000,
        direction: 'alternate',
      })
    );
    const layer = backdrop(container)?.parentElement?.parentElement;
    const previousTransform = layer?.style.transform;
    onRender.mockClear();

    fireEvent.scroll(window);
    expect(frame).toBeUndefined();
    surface.scrollTop = 50;
    fireEvent.scroll(surface);
    const queued = frame;
    surface.scrollTop = 100;
    fireEvent.scroll(surface);
    expect(frame).toBe(queued);
    expect(layer?.style.transform).toBe(previousTransform);
    flushFrame();

    expect(layer?.style.transform).toContain('30px');
    expect(screen.getByTestId('hero-content').style.transform).toBe('');
    expect(onRender).not.toHaveBeenCalled();
  });

  it('pauses offscreen and in hidden tabs, dropping queued scroll work and will-change', () => {
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
    const surface = document.createElement('main');
    const { container } = renderHero(mockScene, surface);
    const layer = backdrop(container)?.parentElement?.parentElement;
    intersect(true);
    expect(layer?.style.willChange).toBe('transform');
    expect(frame).toBeDefined();

    intersect(false);
    fireEvent.scroll(surface);
    expect(frame).toBeUndefined();
    expect(layer?.style.willChange).toBe('');
    expect(animation.pause).toHaveBeenCalledTimes(1);

    intersect(true);
    expect(animation.play).toHaveBeenCalledTimes(1);
    hidden.mockReturnValue(true);
    fireEvent(document, new Event('visibilitychange'));
    expect(animation.pause).toHaveBeenCalledTimes(2);
    expect(frame).toBeUndefined();
    expect(layer?.style.willChange).toBe('');

    hidden.mockReturnValue(false);
    fireEvent(document, new Event('visibilitychange'));
    expect(animation.play).toHaveBeenCalledTimes(2);
  });

  it('uses the explicit preference over the device and keeps Discreet mode static', () => {
    const surface = document.createElement('main');
    const { container, changeMotion } = renderHero(mockScene, surface, vi.fn(), 'reduce');
    const layer = backdrop(container)?.parentElement?.parentElement;
    expect(document.documentElement).toHaveAttribute('data-motion', 'reduce');
    expect(animate).not.toHaveBeenCalled();
    expect(layer?.style.transform).toBe('');
    expect(frame).toBeUndefined();

    Object.assign(media, { matches: true });
    fireEvent(media, new Event('change'));
    changeMotion('allow');
    expect(document.documentElement).toHaveAttribute('data-motion', 'allow');
    intersect(true);
    surface.scrollTop = 100;
    flushFrame();
    expect(animate).toHaveBeenCalledTimes(1);
    expect(layer?.style.transform).toContain('30px');

    act(() => setDiscreetMode(true));
    expect(animation.cancel).toHaveBeenCalledTimes(1);
    expect(layer?.style.transform).toBe('');
  });

  it('removes the old banner preference during app setup', () => {
    localStorage.setItem('velvet.home.bannerMotion', 'off');
    const surface = document.createElement('main');
    renderHero(mockScene, surface);
    expect(localStorage.getItem('velvet.home.bannerMotion')).toBeNull();
    intersect(true);
    expect(animate).toHaveBeenCalledTimes(1);
  });
});

// The banner's aspect cropped the text (the title's descenders, the meta line) when the
// content was taller than 4:1. jsdom has no layout, so this pins the structure that prevents it.
describe('HeroContinueWatching layout', () => {
  const LONG_TITLE =
    'An Extremely Long Scene Title That Keeps Going Well Past Any Reasonable Length So That It Must Be Truncated To Two Lines';

  it('keeps the banner aspect only as a minimum height, never as a crop', () => {
    const { container } = renderHero({ ...mockScene, title: LONG_TITLE });
    const section = container.querySelector('section')!;
    const spacer = screen.getByTestId('hero-min-height');
    const content = screen.getByTestId('hero-content');
    // The spacer and the content share one grid cell: the taller one sets the height.
    expect(section.className).toMatch(/\bgrid\b/);
    expect(section.className).toContain('grid-cols-1');
    for (const element of [spacer, content]) {
      expect(element.className).toContain('col-start-1');
      expect(element.className).toContain('row-start-1');
    }
    expect(spacer.className).toMatch(/aspect-\[21\/9\].*sm:aspect-\[3\/1\].*lg:aspect-\[4\/1\]/);
    expect(spacer).toHaveAttribute('aria-hidden', 'true');
    // The content is in normal flow, so it can grow the hero; only the cover and gradients are
    // laid over it.
    expect(content.className).not.toMatch(/\babsolute\b/);
    expect(content).toContainElement(screen.getByRole('heading', { name: LONG_TITLE }));
  });

  it('truncates a long title to two lines with its full text kept, never crops it', () => {
    renderHero({ ...mockScene, title: LONG_TITLE });
    const title = screen.getByRole('heading', { name: LONG_TITLE });
    expect(title.className).toContain('line-clamp-2');
    expect(title.className).toContain('leading-snug');
    expect(title).toHaveAttribute('title', LONG_TITLE);
    // The meta line is one line that truncates instead of pushing into the title.
    expect(screen.getByText('Test Studio').parentElement!.className).toContain('truncate');
  });
});
