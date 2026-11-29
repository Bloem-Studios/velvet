import { describe, expect, it } from 'vitest';

import { activityLink, metadataRefreshReason } from '../metadataRefreshReasons';

// The real reason a provider's refresh failed, by the code Core recorded.
describe('metadata refresh reasons', () => {
  const now = Date.parse('2026-11-19T06:00:00Z');

  it.each([
    [
      'upstream_unavailable',
      'Unavailable',
      'ThePornDB is temporarily unavailable. Try again later.',
    ],
    [
      'provider_unavailable',
      'Unavailable',
      'ThePornDB is temporarily unavailable. Try again later.',
    ],
    [
      'metadata_provider_unreachable',
      'Unavailable',
      "Couldn't reach ThePornDB. Check the endpoint and the server's network, then try again.",
    ],
    [
      'timeout',
      'Unavailable',
      "Couldn't reach ThePornDB. Check the endpoint and the server's network, then try again.",
    ],
    [
      'authentication_failed',
      'Error',
      'ThePornDB rejected the credentials. Check them in Administration, Metadata providers.',
    ],
    [
      'permission_denied',
      'Error',
      'ThePornDB rejected the credentials. Check them in Administration, Metadata providers.',
    ],
    [
      'plugin_unavailable',
      'Unavailable',
      'ThePornDB needs its plugin. Install and enable it in Plugins.',
    ],
    // A saved API Key waiting for the plugin's update to be approved.
    ['plugin_update_required', 'Error', 'Approve the ThePornDB plugin update to use an API Key.'],
    [
      'metadata_plugin_update_required',
      'Error',
      'Approve the ThePornDB plugin update to use an API Key.',
    ],
    [
      'invalid_result',
      'Error',
      'ThePornDB returned data Velvet could not use. Try refreshing later.',
    ],
    [
      'request_invalid',
      'Error',
      "ThePornDB refused the request. Check the provider's settings, then try again.",
    ],
    ['provider_failed', 'Error', 'ThePornDB could not complete the request. Try again later.'],
    ['something_new', 'Error', 'Refresh could not be completed. Check Activity before retrying.'],
    ['', 'Error', 'Refresh could not be completed. Check Activity before retrying.'],
  ])('%s → %s: %s', (code, label, message) => {
    expect(metadataRefreshReason(code, 'ThePornDB', null, now)).toEqual({ label, message });
  });

  it('says when to retry a rate-limited provider when it is held', () => {
    expect(metadataRefreshReason('rate_limited', 'StashDB', '2026-11-19T06:20:00Z', now)).toEqual({
      label: 'Unavailable',
      message: 'StashDB is limiting requests. Try again in 20 minutes.',
    });
    expect(metadataRefreshReason('rate_limited', 'StashDB', null, now)).toEqual({
      label: 'Unavailable',
      message: 'StashDB is limiting requests. Try again in a few minutes.',
    });
    // A hold that has ended says nothing stale.
    expect(
      metadataRefreshReason('rate_limited', 'StashDB', '2026-11-19T05:59:00Z', now).message
    ).toBe('StashDB is limiting requests. Try again in a few minutes.');
  });

  it('links to the job in Activity when it is known', () => {
    expect(activityLink('library 1', 'job/1')).toBe(
      '/admin?library=library%201&job=job%2F1#operational-jobs'
    );
    expect(activityLink('library-1')).toBe('/admin#operational-jobs');
  });
});
