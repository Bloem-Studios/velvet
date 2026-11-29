import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import SceneVersionMenu from '../SceneVersionMenu';

describe('SceneVersionMenu', () => {
  it('does not render when there is only one file version', () => {
    const { container } = render(
      <SceneVersionMenu
        files={[{ label: '1080p H264', value: 0 }]}
        activeFileIndex={0}
        onSelectVersion={vi.fn()}
      />
    );

    expect(container.textContent).toBe('');
  });

  it('renders a player chrome button and lets people choose another file', () => {
    const onSelectVersion = vi.fn();

    render(
      <SceneVersionMenu
        files={[
          { label: '1080p H264', value: 0 },
          { label: '2160p HEVC HDR', value: 1 },
        ]}
        activeFileIndex={0}
        onSelectVersion={onSelectVersion}
      />
    );

    const trigger = screen.getByRole('button', { name: 'Version: 1080p H264' });
    expect(trigger.textContent).not.toContain('1080p');
    expect(trigger.textContent).toContain('HD');

    fireEvent.click(trigger);

    expect(screen.getByRole('listbox', { name: 'Version' })).toBeTruthy();
    expect(screen.getByRole('option', { name: /^1080p H264 ?Playing$/ })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    fireEvent.click(screen.getByRole('option', { name: '2160p HEVC HDR' }));

    expect(onSelectVersion).toHaveBeenCalledWith(1);
  });
});
