import React from 'react';
import { act, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const deferred = vi.hoisted(() => {
  let resolve: (value: unknown) => void = () => undefined;
  const state = {
    promise: new Promise((r) => {
      resolve = r;
    }),
    resolve: (value: unknown) => resolve(value),
    reset() {
      state.promise = new Promise((r) => {
        resolve = r;
      });
    },
  };
  return state;
});

vi.mock('../ConditionalVideoPlayer', async () => {
  await deferred.promise;
  return {
    default: ({ sceneId }: { sceneId?: string }) => (
      <div data-testid="conditional-player">{sceneId}</div>
    ),
  };
});

import LazyConditionalVideoPlayer from '../LazyConditionalVideoPlayer';
import { loadConditionalVideoPlayer } from '../playerChunks';

describe('LazyConditionalVideoPlayer', () => {
  beforeEach(() => {
    deferred.reset();
  });

  it('shows a player loading state until the player chunk arrives, then renders the player', async () => {
    render(<LazyConditionalVideoPlayer src="" sceneId="scene-1" className="h-full w-full" />);

    expect(screen.getByRole('status').textContent?.trim()).not.toBe('');
    expect(screen.queryByTestId('conditional-player')).toBeNull();

    await act(async () => {
      deferred.resolve(undefined);
      await loadConditionalVideoPlayer();
    });

    expect((await screen.findByTestId('conditional-player')).textContent).toBe('scene-1');
    expect(screen.queryByRole('status')).toBeNull();
  });

  it('renders synchronously once the player chunk is already loaded', async () => {
    deferred.resolve(undefined);
    await loadConditionalVideoPlayer();

    render(<LazyConditionalVideoPlayer src="" sceneId="scene-2" />);

    expect(screen.getByTestId('conditional-player').textContent).toBe('scene-2');
  });
});
