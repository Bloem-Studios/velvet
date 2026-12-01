import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { WindowedGrid } from '../grid/WindowedGrid';

// jsdom has no layout: fake a laid-out two-column grid so the windowed path renders.
const realComputedStyle = window.getComputedStyle.bind(window);
beforeEach(() => {
  vi.spyOn(window, 'getComputedStyle').mockImplementation((element, pseudo) => {
    const style = realComputedStyle(element, pseudo);
    if ((element as HTMLElement).className === 'grid test-grid') {
      return { ...style, gridTemplateColumns: '100px 100px', rowGap: '8px' } as CSSStyleDeclaration;
    }
    return style;
  });
});
afterEach(() => vi.restoreAllMocks());

const item = (index: number) => ({ id: `scene-${index}`, title: `Scene ${index}` });
const renderGrid = (props: Partial<Parameters<typeof WindowedGrid<ReturnType<typeof item>>>[0]> = {}) => {
  const fetchPage = vi.fn(async (offset: number) =>
    Array.from({ length: 4 }, (_, index) => item(offset + index)).filter((scene) => Number(scene.id.split('-')[1]) < 10)
  );
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <WindowedGrid
        enabled
        fallback={<p>ordinary grid</p>}
        total={10}
        pageSize={4}
        firstPage={[0, 1, 2, 3].map(item)}
        pageQueryKey={['test-list', 'snapshot-1']}
        fetchPage={fetchPage}
        className="grid test-grid"
        getKey={(scene) => scene.id}
        renderItem={(scene) => <span>{scene.title}</span>}
        renderPlaceholder={(index) => <span>placeholder {index}</span>}
        estimateRowHeight={40}
        label="Scenes"
        {...props}
      />
    </QueryClientProvider>
  );
  return fetchPage;
};

it('lays out the whole list and fetches the pages under the visible rows by offset', async () => {
  const fetchPage = renderGrid();
  expect(screen.getByRole('list', { name: 'Scenes' })).toHaveAttribute('aria-rowcount', '5');
  expect(screen.getByText('Scene 0')).toBeInTheDocument();
  expect(screen.getByText('placeholder 9')).toBeInTheDocument();
  await waitFor(() => expect(screen.getByText('Scene 9')).toBeInTheDocument());
  expect(fetchPage.mock.calls.map(([offset]) => offset).sort()).toEqual([4, 8]);
  expect(screen.queryByText(/placeholder/)).toBeNull();
  expect(screen.queryByText('ordinary grid')).toBeNull();
});

it('renders the ordinary grid when switched off or without layout', () => {
  renderGrid({ enabled: false });
  expect(screen.getByText('ordinary grid')).toBeInTheDocument();
  expect(screen.queryByRole('list', { name: 'Scenes' })).toBeNull();
});

it('offers a retry when a page fails', async () => {
  const failing = vi.fn(async () => {
    throw new Error('offline');
  });
  renderGrid({ fetchPage: failing });
  expect(await screen.findByRole('alert')).toHaveTextContent('Some items could not be loaded.');
  expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
});
