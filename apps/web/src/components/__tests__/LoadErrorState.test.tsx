import React from 'react';
import { i18n } from '@lingui/core';
import { generateMessageId } from '@lingui/message-utils/generateMessageId';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import LoadErrorState from '../LoadErrorState';

describe('LoadErrorState', () => {
  it('renders a title, body copy, and retry button', () => {
    render(
      <LoadErrorState
        title="Couldn’t load galleries — try refreshing."
        description="Check your connection and try again."
        onRetry={vi.fn()}
      />
    );

    expect(screen.getByText('Couldn’t load galleries — try refreshing.')).toBeTruthy();
    expect(screen.getByText('Check your connection and try again.')).toBeTruthy();
    expect(screen.getByRole('button', { name: /try again/i })).toBeTruthy();
    expect(screen.getByRole('alert')).toBeTruthy();
  });

  it('calls retry handler when the button is clicked', () => {
    const onRetry = vi.fn();
    render(<LoadErrorState title="Couldn’t load data." onRetry={onRetry} />);

    fireEvent.click(screen.getByRole('button', { name: /try again/i }));

    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('localizes its default copy and keeps a visible keyboard focus ring on retry', () => {
    i18n.load('xx', {
      [generateMessageId('Check your connection and try again.')]: 'Verbindung prüfen.',
      [generateMessageId('Try Again')]: 'Erneut versuchen',
    });
    i18n.activate('xx');
    try {
      const onRetry = vi.fn();
      render(<LoadErrorState title="Fehler" onRetry={onRetry} />);

      expect(screen.getByText('Verbindung prüfen.')).toBeTruthy();
      const retry = screen.getByRole('button', { name: 'Erneut versuchen' });
      expect(retry.getAttribute('type')).toBe('button');
      expect(retry.className).toContain('focus-visible:ring-2');
      expect(retry.className).toContain('focus-visible:ring-crimson-500');
      retry.focus();
      fireEvent.keyDown(retry, { key: 'Enter' });
      fireEvent.click(retry);
      expect(onRetry).toHaveBeenCalledTimes(1);
      expect(document.activeElement).toBe(retry);
    } finally {
      i18n.activate('en');
    }
  });

  it('renders an optional secondary action next to retry', () => {
    render(
      <LoadErrorState
        title="Couldn’t load data."
        onRetry={vi.fn()}
        secondaryAction={<a href="/scenes">Back to scenes</a>}
      />
    );

    expect(screen.getByRole('link', { name: 'Back to scenes' })).toBeTruthy();
  });
});
