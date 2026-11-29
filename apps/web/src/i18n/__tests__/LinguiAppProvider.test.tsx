import React from 'react';
import { act, renderHook } from '@testing-library/react';
import { i18n } from '@lingui/core';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { LinguiAppProvider, useAppLocale } from '../LinguiAppProvider';

const activation = vi.hoisted(() => ({ activate: vi.fn() }));
vi.mock('../runtime', async (original) => ({
  ...(await original<typeof import('../runtime')>()),
  dynamicActivate: activation.activate,
}));
const deferred = () => {
  let resolve!: () => void;
  const promise = new Promise<void>((yes) => {
    resolve = yes;
  });
  return { promise, resolve };
};
beforeEach(() => {
  i18n.load('en', {});
  i18n.activate('en');
  activation.activate.mockReset();
});
afterEach(() => vi.restoreAllMocks());
const wrapper = ({ children }: { children: React.ReactNode }) => (
  <LinguiAppProvider>{children}</LinguiAppProvider>
);

it('keeps the latest switch busy and ignores stale provider completions', async () => {
  const es = deferred();
  const fr = deferred();
  activation.activate.mockReturnValueOnce(es.promise).mockReturnValueOnce(fr.promise);
  const { result } = renderHook(useAppLocale, { wrapper });
  let first!: Promise<void>, second!: Promise<void>;
  act(() => {
    first = result.current.setLocale('es');
    second = result.current.setLocale('fr');
  });
  await act(async () => {
    es.resolve();
    await first;
  });
  expect(result.current.isSwitchingLocale).toBe(true);
  expect(result.current.locale).toBe('en');
  await act(async () => {
    fr.resolve();
    await second;
  });
  expect(result.current.isSwitchingLocale).toBe(false);
  expect(result.current.locale).toBe('fr');
});

it('does not roll provider state back when the older switch finishes last', async () => {
  const es = deferred();
  activation.activate.mockReturnValueOnce(es.promise).mockResolvedValueOnce(undefined);
  const { result } = renderHook(useAppLocale, { wrapper });
  let first!: Promise<void>;
  act(() => {
    first = result.current.setLocale('es');
  });
  await act(async () => {
    await result.current.setLocale('fr');
  });
  await act(async () => {
    es.resolve();
    await first;
  });
  expect(result.current.locale).toBe('fr');
});

it('lets a return to the current locale supersede an outstanding switch', async () => {
  const es = deferred();
  activation.activate.mockReturnValueOnce(es.promise).mockResolvedValueOnce(undefined);
  const { result } = renderHook(useAppLocale, { wrapper });
  let first!: Promise<void>;
  act(() => {
    first = result.current.setLocale('es');
  });
  await act(async () => {
    await result.current.setLocale('en');
  });
  expect(activation.activate).toHaveBeenLastCalledWith('en');
  await act(async () => {
    es.resolve();
    await first;
  });
  expect(result.current.locale).toBe('en');
});
