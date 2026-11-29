import { afterEach, describe, expect, it } from 'vitest';

import { preloadAppShell } from '../appShellPreload';

const modulepreloads = () =>
  Array.from(document.head.querySelectorAll('link[rel="modulepreload"]'), (link) =>
    link.getAttribute('href')
  );

describe('preloadAppShell', () => {
  afterEach(() => {
    document.head.innerHTML = '';
  });

  it('adds a modulepreload link for each app shell chunk the build lists', () => {
    document.head.innerHTML =
      '<link rel="modulepreload" href="/assets/vendor-react.js">' +
      '<meta name="velvet-app-shell" content="/assets/App.js /assets/vendor-react.js /assets/sdk.js">';

    preloadAppShell();
    preloadAppShell();

    expect(modulepreloads()).toEqual([
      '/assets/vendor-react.js',
      '/assets/App.js',
      '/assets/sdk.js',
    ]);
  });

  it('does nothing without the build list (development)', () => {
    preloadAppShell();

    expect(modulepreloads()).toEqual([]);
  });
});
