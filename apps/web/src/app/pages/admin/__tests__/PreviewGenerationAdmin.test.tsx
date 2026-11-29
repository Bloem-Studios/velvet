import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import PreviewGenerationAdmin from '../PreviewGenerationAdmin';
import type { ProcessingMonitor } from '../../../../platform/velvet/generated';

afterEach(() => vi.restoreAllMocks());

const monitor: ProcessingMonitor = {
  paused: false,
  mode: 'standard',
  queued: 900,
  running: 0,
  failed: 0,
  activeJobs: [],
  previewGeneration: { mode: 'trickle', tricklePerHour: 6, backgroundGPU: false },
  previewBacklog: { previews: 412, stereoPreviews: 17, scrubbers: 1834 },
};

function renderWith(initial: ProcessingMonitor, patches: unknown[] = []) {
  let body = initial;
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    expect(new URL(request.url).pathname).toBe('/api/v1/processing');
    if (request.method === 'PATCH') {
      const patch = (await request.json()) as { previewGeneration: object };
      patches.push(patch);
      // Absent fields keep the stored values, as Core does.
      body = { ...body, previewGeneration: { ...body.previewGeneration!, ...patch.previewGeneration } };
      return Response.json(body);
    }
    return Response.json(body);
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <PreviewGenerationAdmin />
    </QueryClientProvider>
  );
}

it('shows the backlog and the configured trickle, and saves only a valid policy', async () => {
  const patches: unknown[] = [];
  renderWith(monitor, patches);

  const trickle = await screen.findByRole('radio', { name: /Slow trickle/ });
  expect(trickle).toBeChecked();
  expect(screen.getByText('Configured trickle: 6 an hour of each kind')).toBeInTheDocument();
  expect(screen.getByText((1834).toLocaleString())).toBeInTheDocument();
  expect(screen.getByText('412')).toBeInTheDocument();
  expect(screen.getByText('17')).toBeInTheDocument();
  const rate = screen.getByRole('spinbutton', { name: 'Trickle starts an hour, of each kind' });
  const gpu = screen.getByRole('checkbox', { name: 'Let the trickle use the GPU' });
  expect(rate).toHaveValue(6);
  expect(gpu).not.toBeChecked();
  const save = screen.getByRole('button', { name: 'Save' });
  expect(save).toBeDisabled();

  fireEvent.change(rate, { target: { value: '0' } });
  fireEvent.click(save);
  expect(rate).toHaveFocus();
  expect(rate).toHaveAttribute('aria-invalid', 'true');
  expect(rate).toHaveAccessibleDescription('Enter a whole number from 1 to 600.');
  expect(patches).toEqual([]);

  fireEvent.change(rate, { target: { value: '12' } });
  fireEvent.click(gpu);
  fireEvent.click(save);
  expect(await screen.findByText('Saved')).toBeInTheDocument();
  expect(patches).toEqual([
    { previewGeneration: { mode: 'trickle', tricklePerHour: 12, backgroundGPU: true } },
  ]);
  expect(screen.getByText('Configured trickle: 12 an hour of each kind')).toBeInTheDocument();
});

it('switches to on-demand only and back without losing the trickle settings', async () => {
  const patches: unknown[] = [];
  renderWith(
    { ...monitor, previewGeneration: { mode: 'trickle', tricklePerHour: 30, backgroundGPU: true } },
    patches
  );

  fireEvent.click(await screen.findByRole('radio', { name: /On demand only/ }));
  const rate = screen.getByRole('spinbutton', { name: 'Trickle starts an hour, of each kind' });
  expect(rate).toBeDisabled();
  expect(screen.getByRole('checkbox', { name: 'Let the trickle use the GPU' })).toBeDisabled();
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  expect(await screen.findByText('Saved')).toBeInTheDocument();
  expect(screen.getByRole('radio', { name: /On demand only/ })).toBeChecked();

  fireEvent.click(screen.getByRole('radio', { name: /Run the whole backlog/ }));
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  await vi.waitFor(() => expect(patches).toHaveLength(2));
  expect(await screen.findByText('Saved')).toBeInTheDocument();
  expect(screen.getByRole('radio', { name: /Run the whole backlog/ })).toBeChecked();
  expect(patches).toEqual([
    { previewGeneration: { mode: 'on_demand_only', tricklePerHour: 30, backgroundGPU: true } },
    { previewGeneration: { mode: 'background', tricklePerHour: 30, backgroundGPU: true } },
  ]);
});

it('saves another mode while the trickle rate is blank or invalid, keeping the stored rate', async () => {
  const patches: unknown[] = [];
  renderWith(monitor, patches);

  const rate = await screen.findByRole('spinbutton', { name: 'Trickle starts an hour, of each kind' });
  fireEvent.change(rate, { target: { value: '' } });
  fireEvent.click(screen.getByRole('radio', { name: /On demand only/ }));
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  expect(await screen.findByText('Saved')).toBeInTheDocument();
  expect(screen.getByRole('radio', { name: /On demand only/ })).toBeChecked();
  expect(rate).not.toHaveAttribute('aria-invalid');

  fireEvent.click(screen.getByRole('radio', { name: /Slow trickle/ }));
  fireEvent.change(rate, { target: { value: '0' } });
  fireEvent.click(screen.getByRole('radio', { name: /Run the whole backlog/ }));
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  await vi.waitFor(() => expect(patches).toHaveLength(2));
  expect(await screen.findByText('Saved')).toBeInTheDocument();
  expect(patches).toEqual([
    { previewGeneration: { mode: 'on_demand_only', backgroundGPU: false } },
    { previewGeneration: { mode: 'background', backgroundGPU: false } },
  ]);
  expect(screen.getByText('Configured trickle: 6 an hour of each kind')).toBeInTheDocument();
  expect(rate).toHaveValue(6);
});

it('renders nothing for a server without the policy', async () => {
  const { container } = renderWith({ ...monitor, previewGeneration: undefined, previewBacklog: undefined });
  await vi.waitFor(() => expect(globalThis.fetch).toHaveBeenCalled());
  expect(container).toBeEmptyDOMElement();
});
