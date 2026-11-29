import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { vi } from 'vitest';
import FeedReasonChip from '../FeedReasonChip';
import { LinguiAppProvider, useAppLocale } from '../../i18n/LinguiAppProvider';
import type { FeedReason } from '../../utils/recommendations';

const reason: FeedReason = { type: 'recommendation', because: 'Earlier scene' };

const cases: Array<[FeedReason, string]> = [
  [{ type: 'new_release' }, 'New Release'],
  [{ type: 'recommendation', because: 'Scene ABC' }, 'Because you watched Scene ABC'],
  [{ type: 'studio_new', studioName: 'Studio One' }, 'New from Studio One'],
  [{ type: 'followed_studio', studioName: 'Studio One' }, 'Because you follow Studio One'],
  [{ type: 'performer_pick', performerName: 'Performer One' }, 'More with Performer One'],
  [{ type: 'discovery' }, 'Discover'],
  [{ type: 'trending' }, 'Trending'],
];

describe('FeedReasonChip', () => {
  it.each(cases)('discloses the supplied %j reason only when opened', async (reason, text) => {
    render(<FeedReasonChip reason={reason} />);
    expect(screen.queryByRole('tooltip')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Why this scene?' }));
    expect(await screen.findByText(text)).toBeVisible();
  });

  it('shows a reason on hover and focus without moving focus into it', () => {
    render(<FeedReasonChip reason={reason} />);
    const trigger = screen.getByRole('button', { name: 'Why this scene?' });
    fireEvent.pointerEnter(trigger, { pointerType: 'mouse' });
    expect(screen.getByRole('tooltip')).toHaveTextContent('Because you watched Earlier scene');
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('tooltip')).toBeNull();
    act(() => trigger.focus());
    expect(trigger).toHaveFocus();
    expect(screen.getByRole('tooltip')).toHaveTextContent('Because you watched Earlier scene');
    expect(screen.queryByRole('region')).toBeNull();
  });

  it('reveals the same reason on a touch hold and a tap', async () => {
    vi.useFakeTimers();
    try {
      render(<FeedReasonChip reason={{ type: 'studio_new', studioName: 'Sailing Studio' }} />);
      const trigger = screen.getByRole('button', { name: 'Why this scene?' });
      fireEvent.pointerDown(trigger, { pointerType: 'touch' });
      act(() => vi.advanceTimersByTime(500));
      expect(screen.getByRole('tooltip')).toHaveTextContent('New from Sailing Studio');
      fireEvent.pointerUp(trigger, { pointerType: 'touch' });
      fireEvent.click(trigger);
      expect(screen.getByRole('region', { name: 'Why this scene?' })).toHaveTextContent(
        'New from Sailing Studio'
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows actual matching factors without claiming personal viewing history', async () => {
    render(
      <FeedReasonChip
        reason={{
          type: 'similar',
          performers: ['Co-star One'],
          studios: ['Studio Two'],
          tags: ['Tag Three'],
        }}
      />
    );
    fireEvent.click(screen.getByRole('button', { name: 'Why this scene?' }));
    const panel = await screen.findByRole('region', { name: 'Why this scene?' });
    expect(panel).toHaveTextContent('Shared co-starsCo-star One');
    expect(panel).toHaveTextContent('Shared studiosStudio Two');
    expect(panel).toHaveTextContent('Shared tagsTag Three');
    expect(panel).not.toHaveTextContent('you watched');
  });

  it('moves focus into the opened panel and closes from its button', async () => {
    render(<FeedReasonChip reason={{ type: 'trending' }} />);
    const trigger = screen.getByRole('button', { name: 'Why this scene?' });
    expect(trigger).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(trigger);
    const panel = await screen.findByRole('region', { name: 'Why this scene?' });
    expect(trigger).toHaveAttribute('aria-expanded', 'true');
    expect(trigger).toHaveAttribute('aria-controls', panel.id);
    expect(document.activeElement).toBe(panel);
    fireEvent.click(trigger);
    expect(screen.queryByRole('region', { name: 'Why this scene?' })).toBeNull();
    expect(trigger).toHaveAttribute('aria-expanded', 'false');
  });

  it('closes on a press outside the button and the panel', async () => {
    render(
      <>
        <button type="button">Elsewhere</button>
        <FeedReasonChip reason={{ type: 'trending' }} />
      </>
    );
    fireEvent.click(screen.getByRole('button', { name: 'Why this scene?' }));
    const panel = await screen.findByRole('region', { name: 'Why this scene?' });
    fireEvent.pointerDown(panel);
    expect(screen.getByRole('region', { name: 'Why this scene?' })).toBeVisible();
    fireEvent.pointerDown(screen.getByRole('button', { name: 'Elsewhere' }));
    expect(screen.queryByRole('region', { name: 'Why this scene?' })).toBeNull();
  });

  it('closes when focus leaves the button and the panel, and keeps it open for its own votes', async () => {
    const onVote = vi.fn();
    render(
      <>
        <button type="button">Elsewhere</button>
        <FeedReasonChip reason={{ type: 'trending' }} onVote={onVote} />
      </>
    );
    fireEvent.click(screen.getByRole('button', { name: 'Why this scene?' }));
    const panel = await screen.findByRole('region', { name: 'Why this scene?' });
    const like = screen.getByRole('button', { name: 'Like this recommendation' });
    fireEvent.blur(panel, { relatedTarget: like });
    fireEvent.click(like);
    expect(onVote).toHaveBeenCalledWith('more');
    expect(screen.getByRole('region', { name: 'Why this scene?' })).toBeVisible();
    fireEvent.blur(like, { relatedTarget: screen.getByRole('button', { name: 'Elsewhere' }) });
    expect(screen.queryByRole('region', { name: 'Why this scene?' })).toBeNull();
  });

  it('updates the memoized disclosure after switching locale', async () => {
    const reason: FeedReason = { type: 'discovery' };
    const LocaleButton = () => {
      const { setLocale } = useAppLocale();
      return <button onClick={() => void setLocale('fr')}>French</button>;
    };
    render(
      <LinguiAppProvider>
        <LocaleButton />
        <FeedReasonChip reason={reason} />
      </LinguiAppProvider>
    );
    expect(screen.getByRole('button', { name: 'Why this scene?' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'French' }));
    expect(await screen.findByRole('button', { name: 'Pourquoi cette scène ?' })).toBeVisible();
  });

  it('renders nothing without recommendation evidence', () => {
    render(<FeedReasonChip />);
    expect(screen.queryByRole('button')).toBeNull();
  });
});
