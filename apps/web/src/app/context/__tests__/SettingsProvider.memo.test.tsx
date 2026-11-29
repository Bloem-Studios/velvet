import React, { useState } from 'react';
import { act, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { SettingsProvider, useSettings } from '../SettingsProvider';
import { SurfaceProvider, useSurface } from '../SurfaceProvider';

const mockGetVisualSettingsSync = vi.fn();
const mockLoadVisualSettings = vi.fn();
const mockSaveVisualSettings = vi.fn();

vi.mock('../../../utils/visualSettings', () => ({
  getVisualSettingsSync: () => mockGetVisualSettingsSync(),
  getVisualSettingsForAccount: () => mockGetVisualSettingsSync(),
  loadVisualSettings: () => mockLoadVisualSettings(),
  loadVisualSettingsState: () => mockLoadVisualSettings(),
  applyVisualSettingsChange: (
    settings: object,
    change: { whole?: object; field?: string; value?: unknown }
  ) => ({ ...settings, ...(change.whole ?? { [change.field as string]: change.value }) }),
  saveVisualSettings: (patch: unknown) => mockSaveVisualSettings(patch),
  updateVisualSettings: vi.fn(async () => null),
  migrateVisualSettingsToCore: vi.fn(),
}));

vi.mock('../../../config/runtime', () => ({
  configService: {
    getConfigSync: () => ({}),
  },
}));

const signedOutSession = { isAuthenticated: false, user: null };
vi.mock('../SessionAuthProvider', () => ({
  useSessionAuth: () => signedOutSession,
}));

const initialVisualSettings = {
  thumbnailSize: 'medium',
  videoPreviewEnabled: true,
  easterEggsEnabled: false,
  blurImagesEnabled: false,
  contentCategory: 'all',
  vrFilter: 'all',
  watchedSceneVisibility: 'show',
  videoPlayerType: 'vidstack',
  excludedEntities: { performers: [], studios: [], tags: [] },
};

type SettingsValue = ReturnType<typeof useSettings>;

function Harness({
  values,
  surfaces,
}: {
  values: SettingsValue[];
  surfaces: Array<ReturnType<typeof useSurface>>;
}) {
  const [tick, setTick] = useState(0);
  return (
    <>
      <button type="button" onClick={() => setTick((value) => value + 1)}>
        rerender {tick}
      </button>
      <SurfaceProvider>
        <SettingsProvider>
          <Consumer values={values} surfaces={surfaces} />
        </SettingsProvider>
      </SurfaceProvider>
    </>
  );
}

const Consumer = React.memo(function Consumer({
  values,
  surfaces,
}: {
  values: SettingsValue[];
  surfaces: Array<ReturnType<typeof useSurface>>;
}) {
  const settings = useSettings();
  const surface = useSurface();
  values.push(settings);
  surfaces.push(surface);
  return (
    <>
      <span data-testid="thumbnail-size">{settings.thumbnailSize}</span>
      <button type="button" onClick={() => settings.setThumbnailSize('large')}>
        large
      </button>
      <button type="button" onClick={() => surface.setSurfaceMode('sfw')}>
        sfw
      </button>
      <span data-testid="surface-mode">{surface.surfaceMode}</span>
    </>
  );
});

describe('SettingsProvider render ownership', () => {
  beforeEach(() => {
    mockGetVisualSettingsSync.mockReset();
    mockLoadVisualSettings.mockReset();
    mockSaveVisualSettings.mockReset();
    mockGetVisualSettingsSync.mockReturnValue(initialVisualSettings);
    mockSaveVisualSettings.mockResolvedValue(undefined);
    localStorage.clear();
  });

  it('reads initial settings once and keeps context values stable across parent renders', () => {
    const values: SettingsValue[] = [];
    const surfaces: Array<ReturnType<typeof useSurface>> = [];
    render(<Harness values={values} surfaces={surfaces} />);

    const initialReads = mockGetVisualSettingsSync.mock.calls.length;
    const initialRenders = values.length;

    act(() => {
      screen.getByRole('button', { name: /rerender/ }).click();
    });
    act(() => {
      screen.getByRole('button', { name: /rerender/ }).click();
    });

    expect(mockGetVisualSettingsSync.mock.calls.length).toBe(initialReads);
    expect(initialReads).toBe(1);
    // Unrelated parent renders must not re-render a memoized settings or surface consumer.
    expect(values.length).toBe(initialRenders);
    expect(surfaces.length).toBe(initialRenders);
  });

  it('still propagates setting changes and keeps unchanged setters stable', () => {
    const values: SettingsValue[] = [];
    const surfaces: Array<ReturnType<typeof useSurface>> = [];
    render(<Harness values={values} surfaces={surfaces} />);
    const before = values[values.length - 1];

    act(() => {
      screen.getByRole('button', { name: 'large' }).click();
    });

    expect(screen.getByTestId('thumbnail-size')).toHaveTextContent('large');
    expect(mockSaveVisualSettings).toHaveBeenCalledWith({ thumbnailSize: 'large' });
    const after = values[values.length - 1];
    expect(after).not.toBe(before);
    expect(after.setThumbnailSize).toBe(before.setThumbnailSize);
    expect(after.setVRFilter).toBe(before.setVRFilter);
    expect(after.addExcludedEntity).toBe(before.addExcludedEntity);

    act(() => {
      screen.getByRole('button', { name: 'sfw' }).click();
    });
    expect(screen.getByTestId('surface-mode')).toHaveTextContent('sfw');
    expect(localStorage.getItem('surfaceMode')).toBe('sfw');
  });
});
