import React from 'react';
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { useSharedMediaQuery } from '../useSharedMediaQuery';

const QUERY = '(hover: hover) and (pointer: fine)';
let matches = false;
const listeners = new Set<(event: MediaQueryListEvent) => void>();
const addEventListener = vi.fn((_: string, listener: (event: MediaQueryListEvent) => void) =>
  listeners.add(listener)
);
const removeEventListener = vi.fn((_: string, listener: (event: MediaQueryListEvent) => void) =>
  listeners.delete(listener)
);

const Probe = ({ id }: { id: string }) => (
  <span data-testid={id}>{String(useSharedMediaQuery(QUERY))}</span>
);

beforeEach(() => {
  matches = true;
  listeners.clear();
  addEventListener.mockClear();
  removeEventListener.mockClear();
  vi.stubGlobal(
    'matchMedia',
    vi.fn((query: string) => ({
      get matches() {
        return matches;
      },
      media: query,
      addEventListener,
      removeEventListener,
    }))
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('shares one media-query listener across many subscribers and updates all of them', () => {
  const view = render(
    <>
      {Array.from({ length: 24 }, (_, index) => (
        <Probe key={index} id={`probe-${index}`} />
      ))}
    </>
  );
  expect(screen.getByTestId('probe-0')).toHaveTextContent('true');
  expect(addEventListener).toHaveBeenCalledTimes(1);

  act(() => {
    matches = false;
    listeners.forEach((listener) => listener({ matches: false } as MediaQueryListEvent));
  });
  expect(screen.getByTestId('probe-0')).toHaveTextContent('false');
  expect(screen.getByTestId('probe-23')).toHaveTextContent('false');

  view.unmount();
  expect(removeEventListener).toHaveBeenCalledTimes(1);
  expect(listeners.size).toBe(0);
});

it('reports false when matchMedia is unavailable', () => {
  vi.stubGlobal('matchMedia', undefined);
  render(<Probe id="probe" />);
  expect(screen.getByTestId('probe')).toHaveTextContent('false');
});
