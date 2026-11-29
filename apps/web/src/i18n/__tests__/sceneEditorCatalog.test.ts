// @vitest-environment node
import { setupI18n } from '@lingui/core';
import { generateMessageId } from '@lingui/message-utils/generateMessageId';
import { expect, it } from 'vitest';
import { messages } from '../../locales/en/messages';

it('resolves production-only processing labels instead of leaking message IDs', () => {
  const production = setupI18n({ locale: 'en', messages: { en: messages } });
  for (const label of [
    'Video file',
    'Provider metadata',
    'Cover image',
    'Technical details',
    'Choose one studio. Selecting another replaces it.',
    'More details',
    'Artwork',
    'Unsaved changes',
    'Discard unsaved changes?',
    'Keep editing',
    'Discard changes',
    'Back to scene',
    'Error',
    'Unavailable',
    'No timestamps found',
    'No match',
    'Not searched',
    'Needs your decision',
    'No detailed failure reason was recorded. Check Activity for more information.',
  ]) {
    expect(production._(generateMessageId(label))).toBe(label);
  }
  expect(
    production._(generateMessageId('Fingerprint failed: {fingerprintFailureReason}'), {
      fingerprintFailureReason: 'Media processing timed out.',
    })
  ).toBe('Fingerprint failed: Media processing timed out.');
  // A provider's refresh reason names the provider.
  expect(
    production._(
      generateMessageId('{providerName} returned data Velvet could not use. Try refreshing later.'),
      { providerName: 'StashDB' }
    )
  ).toBe('StashDB returned data Velvet could not use. Try refreshing later.');
});
