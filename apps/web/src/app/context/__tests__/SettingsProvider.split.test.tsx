import React from 'react';
import { render } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  getInitialVisualSettings,
  loadPersistedVisualSettings,
  savePersistedVisualSettings,
} from '../../../platform/settings/settingsPersistence';
import { migrateSettingsForAuthenticatedUser } from '../../../platform/settings/settingsMigration';
import { useVisualSettingsEffects } from '../../../hooks/useVisualSettingsEffects';

const mockGetVisualSettingsSync = vi.fn();
const mockLoadVisualSettings = vi.fn();
const mockSaveVisualSettings = vi.fn();
const mockMigrateVisualSettingsToCore = vi.fn();
const mockConfigGetSync = vi.fn();

vi.mock('../../../utils/visualSettings', () => ({
  getVisualSettingsSync: () => mockGetVisualSettingsSync(),
  loadVisualSettings: () => mockLoadVisualSettings(),
  saveVisualSettings: (patch: unknown) => mockSaveVisualSettings(patch),
  migrateVisualSettingsToCore: () => mockMigrateVisualSettingsToCore(),
}));

vi.mock('../../../config/runtime', () => ({
  configService: {
    getConfigSync: () => mockConfigGetSync(),
  },
}));

function EffectsHarness({ blurImagesEnabled }: { blurImagesEnabled: boolean }) {
  useVisualSettingsEffects({ blurImagesEnabled });
  return null;
}

describe('SettingsProvider extracted helpers', () => {
  beforeEach(() => {
    mockGetVisualSettingsSync.mockReset();
    mockLoadVisualSettings.mockReset();
    mockSaveVisualSettings.mockReset();
    mockMigrateVisualSettingsToCore.mockReset();
    mockConfigGetSync.mockReset();
    document.body.className = '';
    document.title = 'Original';
    document.head.innerHTML = '';
  });

  it('delegates persistence and migration helpers to visual settings utilities', async () => {
    mockGetVisualSettingsSync.mockReturnValue({ thumbnailSize: 'medium' });
    mockLoadVisualSettings.mockResolvedValue({ thumbnailSize: 'large' });

    expect(getInitialVisualSettings()).toEqual({ thumbnailSize: 'medium' });
    await expect(loadPersistedVisualSettings()).resolves.toEqual({ thumbnailSize: 'large' });

    await savePersistedVisualSettings({ blurImagesEnabled: true });
    await migrateSettingsForAuthenticatedUser();

    expect(mockSaveVisualSettings).toHaveBeenCalledWith({ blurImagesEnabled: true });
    expect(mockMigrateVisualSettingsToCore).toHaveBeenCalled();
  });

  it('applies blur mode and title through the visual settings hook', () => {
    mockConfigGetSync.mockReturnValue({
      VITE_CUSTOM_APP_NAME: 'Custom App',
      VITE_APP_NAME: 'Fallback App',
    });

    render(<EffectsHarness blurImagesEnabled={true} />);

    expect(document.body.classList.contains('blur-mode')).toBe(true);
    expect(document.title).toBe('Custom App');
    // Runtime config no longer supplies a remote app icon, so the bundled favicon stays put.
    expect(document.querySelector("link[rel='icon']")).toBeNull();
  });
});
