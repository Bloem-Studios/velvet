import React, { useState } from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import CatalogRelationshipField from '../CatalogRelationshipField';

const entities = [
  { id: 'one', name: 'First tag' },
  { id: 'two', name: 'Second tag' },
];

function Fixture({ disabled = false, isError = false, onRetry = vi.fn(), multiple = true }) {
  const [ids, setIds] = useState(['one']);
  const [search, setSearch] = useState('');
  return (
    <CatalogRelationshipField
      label="Tags"
      multiple={multiple}
      selectedIds={ids}
      entities={entities}
      results={entities}
      search={search}
      isLoading={false}
      isError={isError}
      disabled={disabled}
      onSearch={setSearch}
      onChange={setIds}
      onRetry={onRetry}
    />
  );
}

it('puts chips in the input container and supports keyboard selection without duplicate tags', async () => {
  const user = userEvent.setup();
  render(<Fixture />);
  const input = screen.getByRole('combobox', { name: 'Search Tags' });
  expect(
    within(input.parentElement!).getByRole('button', { name: 'Remove First tag' })
  ).toBeVisible();
  await user.click(input);
  expect(screen.queryByRole('option', { name: 'First tag' })).not.toBeInTheDocument();
  await user.keyboard('{ArrowDown}{Enter}');
  expect(screen.getByRole('button', { name: 'Remove Second tag' })).toBeVisible();
  expect(screen.queryByRole('option', { name: 'Second tag' })).not.toBeInTheDocument();
  await user.click(screen.getByRole('button', { name: 'Remove First tag' }));
  expect(screen.queryByRole('button', { name: 'Remove First tag' })).not.toBeInTheDocument();
  expect(input).toHaveFocus();
});

it('preserves removable selections when searching fails and offers a targeted retry', async () => {
  const user = userEvent.setup();
  const retry = vi.fn();
  render(<Fixture isError onRetry={retry} />);
  await user.click(screen.getByRole('combobox'));
  await user.type(screen.getByRole('combobox'), 'retry this search');
  expect(screen.getByRole('alert')).toHaveTextContent('Options could not be loaded.');
  expect(screen.getByRole('button', { name: 'Remove First tag' })).toBeVisible();
  await user.click(screen.getByRole('button', { name: 'Try again' }));
  expect(retry).toHaveBeenCalledOnce();
  expect(screen.getByRole('combobox')).toHaveValue('retry this search');
});

it('disables search and removal while a save is in progress', () => {
  render(<Fixture disabled />);
  expect(screen.getByRole('combobox')).toBeDisabled();
  expect(screen.getByRole('button', { name: 'Remove First tag' })).toBeDisabled();
});

it('preserves a single selected relationship when only the search text is cleared', async () => {
  const user = userEvent.setup();
  render(<Fixture multiple={false} />);
  const input = screen.getByRole('combobox');
  await user.type(input, 'x');
  await user.clear(input);
  expect(screen.getByRole('button', { name: 'Remove First tag' })).toBeVisible();
  await user.click(screen.getByRole('button', { name: 'Remove First tag' }));
  expect(screen.queryByRole('button', { name: 'Remove First tag' })).not.toBeInTheDocument();
});
