import { act, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';

import { closePersonPanel, openPersonPanel, usePersonPanel } from '../personPanelStore';

afterEach(() => act(() => closePersonPanel()));

describe('personPanelStore', () => {
  it('opens, switches and closes the person panel for every reader', () => {
    const first = renderHook(() => usePersonPanel());
    const second = renderHook(() => usePersonPanel());
    expect(first.result.current).toBeNull();

    act(() => openPersonPanel('abcdef0123456789'));
    expect(first.result.current).toBe('abcdef0123456789');
    expect(second.result.current).toBe('abcdef0123456789');

    act(() => openPersonPanel('fedcba9876543210'));
    expect(first.result.current).toBe('fedcba9876543210');

    act(() => closePersonPanel());
    expect(first.result.current).toBeNull();
    expect(second.result.current).toBeNull();
  });
});
