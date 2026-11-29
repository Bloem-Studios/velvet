import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import BackgroundProcessorAdmin from '../BackgroundProcessorAdmin';
import type { ProcessingMonitor } from '../../../../platform/velvet/generated';

afterEach(() => vi.restoreAllMocks());

it('shows the held queue and saves only a valid processor limit', async () => {
  const monitor: ProcessingMonitor = {
    paused: true,
    mode: 'low',
    queued: 120,
    running: 0,
    failed: 0,
    activeJobs: [],
    backgroundCPUPercent: 50,
    heavyBackground: { mode: 'held', queued: 31 },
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
      return Response.json({ ...monitor, ...patch, heavyBackground: { mode: 'slow', queued: 30 } });
    }
    return Response.json(monitor);
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <BackgroundProcessorAdmin />
    </QueryClientProvider>
  );

  const input = await screen.findByRole('spinbutton', {
    name: 'Background work may use up to 50% of the processor',
  });
  expect(input).toHaveValue(50);
  expect(screen.getByRole('status')).toHaveTextContent(
    'Heavy background work is held until the GPU recovers.'
  );
  expect(screen.getByText('31')).toBeInTheDocument();
  const save = screen.getByRole('button', { name: 'Save' });
  expect(save).toBeDisabled();

  fireEvent.change(input, { target: { value: '9' } });
  expect(input).not.toHaveAttribute('aria-invalid');
  fireEvent.click(save);
  expect(input).toHaveFocus();
  expect(input).toHaveAttribute('aria-invalid', 'true');
  expect(input).toHaveAccessibleDescription('Enter a whole number from 10 to 100.');
  expect(patches).toEqual([]);

  fireEvent.change(input, { target: { value: '35' } });
  fireEvent.click(save);
  expect(await screen.findByText('Saved')).toBeInTheDocument();
  expect(input).toHaveValue(35);
  expect(patches).toEqual([{ backgroundCPUPercent: 35 }]);
  expect(
    screen.getByText(
      'The GPU has been unavailable for 24 hours; heavy VR work is running on the processor slowly'
    )
  ).toBeInTheDocument();
  expect(screen.getByText('30')).toBeInTheDocument();
});
