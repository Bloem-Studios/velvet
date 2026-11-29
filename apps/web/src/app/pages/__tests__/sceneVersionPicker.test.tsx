import React from 'react';
import { I18nProvider } from '@lingui/react';
import { i18n } from '@lingui/core';
import { act, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import SceneVersionMenu from '../../../components/SceneVersionMenu';
import { openSceneVersionPicker } from '../sceneVersionPicker';

describe('opening the version picker from the spec grid', () => {
  it('focuses the player’s version button and opens its list', async () => {
    const { container } = render(
      <I18nProvider i18n={i18n}>
        <SceneVersionMenu
          files={[
            { label: 'VR 8K', value: 0 },
            { label: 'VR 4K', value: 1 },
          ]}
          activeFileIndex={0}
          onSelectVersion={() => {}}
        />
      </I18nProvider>
    );
    let opened = false;
    act(() => {
      opened = openSceneVersionPicker(container);
    });
    expect(opened).toBe(true);
    expect(screen.getByRole('button', { name: 'Version: VR 8K' })).toHaveFocus();
    expect(await screen.findByRole('listbox', { name: 'Version' })).toBeInTheDocument();
    // A second request keeps it open rather than toggling it shut.
    act(() => {
      openSceneVersionPicker(container);
    });
    expect(screen.getByRole('listbox', { name: 'Version' })).toBeInTheDocument();
  });

  it('does nothing when the player shows no picker', () => {
    const empty = document.createElement('div');
    expect(openSceneVersionPicker(empty)).toBe(false);
    expect(openSceneVersionPicker(null)).toBe(false);
  });
});
