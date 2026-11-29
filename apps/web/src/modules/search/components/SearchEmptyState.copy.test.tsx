import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import SearchEmptyState from './SearchEmptyState';

describe('SearchEmptyState copy', () => {
  it('guides people to search across all major content types', () => {
    render(
      <SearchEmptyState
        recentSearches={[]}
        onSelectRecent={vi.fn()}
        onRemoveRecent={vi.fn()}
        onClearRecent={vi.fn()}
      />
    );

    expect(
      screen.getByText('Search for scenes, performers, studios, or tags to get started.')
    ).toBeTruthy();
  });
});
