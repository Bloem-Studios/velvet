import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import VideoTypeDropdown from '../VideoTypeDropdown';
import type { VRFilter } from '../../types/filters';

const settingsMock = vi.hoisted(() => ({
  vrFilter: 'all' as VRFilter,
  setVRFilter: vi.fn(),
}));

vi.mock('../../app/context/SettingsProvider', () => ({
  useSettings: () => ({
    vrFilter: settingsMock.vrFilter,
    setVRFilter: settingsMock.setVRFilter,
  }),
}));

describe('VideoTypeDropdown', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    settingsMock.vrFilter = 'all';
  });

  it('shows video type choices and writes to the existing VR filter setting', () => {
    render(<VideoTypeDropdown />);

    fireEvent.click(screen.getByRole('button', { name: 'Video type: All' }));

    expect(screen.getByRole('listbox', { name: 'Video type' })).toBeTruthy();
    expect(screen.getByRole('option', { name: 'All' })).toBeTruthy();
    expect(screen.getByRole('option', { name: 'VR' })).toBeTruthy();
    expect(screen.getByRole('option', { name: 'No VR' })).toBeTruthy();

    fireEvent.click(screen.getByRole('option', { name: 'VR' }));

    expect(settingsMock.setVRFilter).toHaveBeenCalledWith('vr-only');
  });
});
