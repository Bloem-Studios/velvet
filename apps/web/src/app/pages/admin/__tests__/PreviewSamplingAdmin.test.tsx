import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import PreviewSamplingAdmin from '../PreviewSamplingAdmin';
import type { ProcessingMonitor } from '../../../../platform/velvet/generated';

afterEach(() => vi.restoreAllMocks());

it('labels both skips, validates them in their selected units, and saves just preview sampling', async () => {
  const monitor: ProcessingMonitor = {
    paused: true,
    mode: 'low',
    queued: 4,
    running: 0,
    failed: 0,
    activeJobs: [],
    previewSampling: {
      start: { unit: 'seconds', value: 10 },
      end: { unit: 'seconds', value: 10 },
    },
  };
  const patches: unknown[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    expect(new URL(request.url).pathname).toBe('/api/v1/processing');
    if (request.method === 'PATCH') {
      const patch = await request.json();
      patches.push(patch);
      return Response.json({ ...monitor, ...patch });
    }
    return Response.json(monitor);
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <PreviewSamplingAdmin />
    </QueryClientProvider>
  );

  const start = await screen.findByRole('spinbutton', { name: 'Skip at start' });
  const end = screen.getByRole('spinbutton', { name: 'Skip at end' });
  const startUnit = screen.getByRole('combobox', { name: 'Skip at start Unit' });
  expect(screen.getByRole('combobox', { name: 'Skip at end Unit' })).toHaveValue('seconds');
  expect(start).toHaveValue(10);
  expect(end).toHaveValue(10);
  const save = screen.getByRole('button', { name: 'Save' });
  expect(save).toBeDisabled();

  fireEvent.change(startUnit, { target: { value: 'percent' } });
  fireEvent.change(start, { target: { value: '46' } });
  expect(start).not.toHaveAttribute('aria-invalid');
  fireEvent.click(save);
  expect(start).toHaveFocus();
  expect(start).toHaveAttribute('aria-invalid', 'true');
  expect(start).toHaveAccessibleDescription('Enter a whole number from 0 to 45.');
  expect(patches).toEqual([]);

  fireEvent.change(start, { target: { value: '20' } });
  fireEvent.change(end, { target: { value: '' } });
  fireEvent.click(save);
  expect(start).not.toHaveAttribute('aria-invalid');
  expect(end).toHaveAccessibleDescription('Enter a whole number from 0 to 600.');
  expect(patches).toEqual([]);

  fireEvent.change(end, { target: { value: '8' } });
  fireEvent.click(save);
  expect(await screen.findByRole('status')).toHaveTextContent('Saved');
  expect(patches).toEqual([
    {
      previewSampling: {
        start: { unit: 'percent', value: 20 },
        end: { unit: 'seconds', value: 8 },
      },
    },
  ]);
  expect(start).toHaveValue(20);
  expect(end).toHaveValue(8);
});
