// @vitest-environment node
import { setupI18n } from '@lingui/core';
import { generateMessageId } from '@lingui/message-utils/generateMessageId';
import { expect, it } from 'vitest';
import { messages } from '../../locales/en/messages.po';

it('resolves production performer gallery controls and outcomes from the shipped catalog', () => {
  const production = setupI18n({ locale: 'en', messages: { en: messages } });
  for (const label of [
    'Force pull all galleries',
    'Force pull galleries',
    'Gallery pull complete.',
  ]) {
    expect(production._(generateMessageId(label))).toBe(label);
  }
  expect(production._(generateMessageId('Force pull galleries from {0}'), { 0: 'Babepedia' })).toBe(
    'Force pull galleries from Babepedia'
  );
});
