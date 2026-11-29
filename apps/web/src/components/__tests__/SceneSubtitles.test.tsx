import React from 'react';
import { I18nProvider } from '@lingui/react';
import { i18n } from '@lingui/core';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import SceneSubtitles from '../SceneSubtitles';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});
it('attaches a local caption file, offers the stored track, and removes it', async () => {
  let attached = false;
  let uploaded: unknown;
  const track = {
    id: 'caption',
    libraryId: 'main',
    sceneId: 'scene',
    label: 'English',
    language: 'en',
    url: '/captions/english.vtt',
  };
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    if (request.method === 'POST') {
      uploaded = await request.json();
      attached = true;
      return Response.json(track, { status: 201 });
    }
    if (request.method === 'DELETE') {
      attached = false;
      return new Response(null, { status: 204 });
    }
    return Response.json({ items: attached ? [track] : [] });
  });
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <I18nProvider i18n={i18n}>
        <SceneSubtitles libraryId="main" sceneId="scene" />
      </I18nProvider>
    </QueryClientProvider>
  );
  await screen.findByText('No subtitles attached.');
  fireEvent.change(screen.getByLabelText('Subtitle file'), {
    target: {
      files: [
        new File(['1\n00:00:01,000 --> 00:00:02,000\nHello'], 'English.srt', {
          type: 'text/plain',
        }),
      ],
    },
  });
  fireEvent.change(screen.getByLabelText('Label'), { target: { value: 'English' } });
  fireEvent.change(screen.getByLabelText('Language code'), { target: { value: 'en' } });
  fireEvent.click(screen.getByRole('button', { name: 'Attach subtitles' }));
  expect(await screen.findByRole('link', { name: 'English' })).toHaveAttribute(
    'href',
    '/captions/english.vtt'
  );
  expect(uploaded).toEqual({
    filename: 'English.srt',
    label: 'English',
    language: 'en',
    content: '1\n00:00:01,000 --> 00:00:02,000\nHello',
  });
  fireEvent.click(screen.getByRole('button', { name: 'Remove English subtitles' }));
  await waitFor(() =>
    expect(screen.queryByRole('link', { name: 'English' })).not.toBeInTheDocument()
  );
});
