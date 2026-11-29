import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { useFocusTrap } from '../useFocusTrap';

afterEach(() => vi.unstubAllGlobals());

it('keeps editing focus across polling rerenders while Escape uses the latest close callback', () => {
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
    callback(0);
    return 1;
  });
  const firstClose = vi.fn();
  const nextClose = vi.fn();
  function Fixture({ onClose }: { onClose: () => void }) {
    const { containerRef } = useFocusTrap(true, onClose);
    return (
      <div ref={containerRef}>
        <button type="button">Close</button>
        <input aria-label="Draft" />
      </div>
    );
  }
  const { rerender } = render(<Fixture onClose={firstClose} />);
  screen.getByLabelText('Draft').focus();
  rerender(<Fixture onClose={nextClose} />);
  expect(screen.getByLabelText('Draft')).toHaveFocus();
  fireEvent.keyDown(screen.getByLabelText('Draft'), { key: 'Escape' });
  expect(nextClose).toHaveBeenCalledOnce();
  expect(firstClose).not.toHaveBeenCalled();
});

it('does not pull focus away from a field the user focused before the first frame', () => {
  let pendingFrame: FrameRequestCallback | undefined;
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
    pendingFrame = callback;
    return 1;
  });
  vi.stubGlobal('cancelAnimationFrame', () => undefined);
  function Fixture() {
    const { containerRef } = useFocusTrap(true);
    return (
      <div ref={containerRef}>
        <button type="button">Close</button>
        <input aria-label="Studio" />
      </div>
    );
  }
  render(<Fixture />);
  screen.getByLabelText('Studio').focus();
  pendingFrame?.(0);
  expect(screen.getByLabelText('Studio')).toHaveFocus();
});
