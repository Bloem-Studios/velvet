// @vitest-environment node
import { setupI18n } from '@lingui/core';
import { generateMessageId } from '@lingui/message-utils/generateMessageId';
import { expect, it } from 'vitest';
import { messages } from '../../locales/en/messages.po';

it('ships readable shared-connection and required-source messages in production', () => {
  const production = setupI18n({ locale: 'en', messages: { en: messages } });
  for (const label of [
    'Connect a service once. Velvet uses it for every library.',
    'The official source is always enabled and cannot be disabled or removed.',
    'A plugin source could not be reached. Check its status below and try again.',
    'The host approval could not be saved for every library. Check the status and try again.',
    'Connection details',
    'Connection works',
    'Connection test failed. Check the settings in Edit.',
    'Test',
  ])
    expect(production._(generateMessageId(label))).toBe(label);
  expect(production._(generateMessageId('Test {providerName}'), { providerName: 'StashDB' })).toBe(
    'Test StashDB'
  );
  expect(production._(generateMessageId('{role} · approved'), { role: 'Endpoint' })).toBe(
    'Endpoint · approved'
  );
  expect(production._(generateMessageId('{role} · partially approved'), { role: 'Endpoint' })).toBe(
    'Endpoint · partially approved'
  );
});
