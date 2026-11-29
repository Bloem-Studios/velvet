import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { Link, Outlet, useRouterState } from '@tanstack/react-router';
import { beforeEach, describe, expect, it } from 'vitest';

import { TanStackRouterTestProvider } from '../../test/TanStackRouterTestProvider';
import BackLink from '../BackLink';
import { useRecordBackOrigins } from '../../platform/router/backOrigin';
import {
  resetBackOriginsForTest,
  useBackOriginTitle,
} from '../../platform/router/backOriginTitles';

const RecordingLayout: React.FC = () => {
  useRecordBackOrigins();
  return <Outlet />;
};

const Page: React.FC<{
  heading: string;
  title?: string;
  next?: { to: '/scene/$id' | '/performer/$id' | '/studio/$id'; id: string; label: string };
  back?: React.ReactNode;
}> = ({ heading, title, next, back }) => {
  useBackOriginTitle(title);
  return (
    <div>
      <h1>{heading}</h1>
      {back}
      {next && (
        <Link to={next.to} params={{ id: next.id }}>
          {next.label}
        </Link>
      )}
    </div>
  );
};

const Pages: React.FC = () => {
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  switch (pathname) {
    case '/':
      return (
        <Page heading="Home page" next={{ to: '/scene/$id', id: 's1', label: 'Open scene' }} />
      );
    case '/search':
      return (
        <Page
          heading="Search page"
          next={{ to: '/performer/$id', id: 'p1', label: 'Open performer' }}
        />
      );
    case '/scene/s1':
      return (
        <Page
          heading="Scene page"
          title="Sunset Scene"
          next={{ to: '/performer/$id', id: 'p1', label: 'Open performer' }}
          back={<BackLink fallbackTo="/scenes" fallbackLabel="Back to scenes" />}
        />
      );
    case '/performer/p1':
      return (
        <Page
          heading="Performer page"
          title="Cleo Mercer"
          next={{ to: '/studio/$id', id: 'st1', label: 'Open studio' }}
          back={
            <BackLink
              fallbackTo="/performers"
              fallbackLibrary="library-1"
              fallbackLabel="Back to performers"
            />
          }
        />
      );
    case '/studio/st1':
      return (
        <Page
          heading="Studio page"
          title="Blue Studio"
          back={<BackLink fallbackTo="/studios" fallbackLabel="Back to studios" />}
        />
      );
    default:
      return <h1>{pathname}</h1>;
  }
};

const renderAt = (entry: string) =>
  render(
    <TanStackRouterTestProvider initialEntries={[entry]} layout={<RecordingLayout />}>
      <Pages />
    </TanStackRouterTestProvider>
  );

describe('BackLink', () => {
  beforeEach(() => resetBackOriginsForTest());

  it('keeps the list fallback, with its library, when the page was opened directly', async () => {
    renderAt('/performer/p1');
    await screen.findByRole('heading', { name: 'Performer page' });
    const back = screen.getByRole('link', { name: 'Back to performers' });
    expect(back.getAttribute('href')).toBe('/performers?library=library-1');
    fireEvent.click(back);
    expect(await screen.findByRole('heading', { name: '/performers' })).toBeTruthy();
  });

  it('names the page the person came from and goes back to it', async () => {
    renderAt('/search');
    fireEvent.click(await screen.findByRole('link', { name: 'Open performer' }));
    await screen.findByRole('heading', { name: 'Performer page' });
    fireEvent.click(screen.getByRole('link', { name: 'Back to search' }));
    expect(await screen.findByRole('heading', { name: 'Search page' })).toBeTruthy();
  });

  // The Home → scene → performer → studio chain runs on the real scene page in
  // src/app/pages/__tests__/CanonicalSceneDetail.backLink.test.tsx.

  it('keeps titles out of storage', async () => {
    renderAt('/');
    fireEvent.click(await screen.findByRole('link', { name: 'Open scene' }));
    await screen.findByRole('link', { name: 'Back to Home' });
    expect(JSON.stringify({ ...window.sessionStorage })).not.toContain('Sunset Scene');
    expect(JSON.stringify({ ...window.localStorage })).not.toContain('Sunset Scene');
  });
});
