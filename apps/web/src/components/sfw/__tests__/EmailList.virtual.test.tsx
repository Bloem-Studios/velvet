import { render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import EmailList from '../EmailList';

vi.mock('@tanstack/react-virtual', () => ({
  useVirtualizer: () => ({
    getTotalSize: () => 1680,
    getVirtualItems: () => [
      { index: 0, key: 'row-0', start: 0, size: 56 },
      { index: 10, key: 'row-10', start: 560, size: 56 },
    ],
    measureElement: vi.fn(),
  }),
}));

describe('EmailList virtualization', () => {
  it('renders only the visible virtualized mail rows', () => {
    const rows = Array.from({ length: 30 }, (_, index) => (
      <div data-testid="email-row" key={index}>
        Message {index + 1}
      </div>
    ));

    render(
      <EmailList totalCount={30} currentPage={1} pageSize={30} folderLabel="Primary">
        {rows}
      </EmailList>
    );

    const virtualList = screen.getByTestId('virtual-email-list');

    expect(within(virtualList).getAllByTestId('email-row')).toHaveLength(2);
    expect(within(virtualList).getByText('Message 1')).toBeInTheDocument();
    expect(within(virtualList).queryByText('Message 2')).not.toBeInTheDocument();
    expect(within(virtualList).getByText('Message 11')).toBeInTheDocument();
  });
});
