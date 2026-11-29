// @vitest-environment node
import { setupI18n } from '@lingui/core';
import { generateMessageId } from '@lingui/message-utils/generateMessageId';
import { expect, it } from 'vitest';
import { messages } from '../../locales/en/messages';

it('resolves the production relationship field labels without exposing translation IDs', () => {
  const production = setupI18n({ locale: 'en', messages: { en: messages } });
  expect(production._(generateMessageId('Choose one studio. Selecting another replaces it.'))).toBe(
    'Choose one studio. Selecting another replaces it.'
  );
  expect(production._(generateMessageId('Search {label}'), { label: 'Studio' })).toBe(
    'Search Studio'
  );
  expect(production._(generateMessageId('Remove {0}'), { 0: 'First tag' })).toBe(
    'Remove First tag'
  );
});

it('resolves restored filter and recommendation labels in the production catalog', () => {
  const production = setupI18n({ locale: 'en', messages: { en: messages } });
  expect(production._(generateMessageId('Search or add a value'))).toBe('Search or add a value');
  expect(production._(generateMessageId('Like this recommendation'))).toBe(
    'Like this recommendation'
  );
});
