import React, { useState } from 'react';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { AppScrollSurfaceProvider } from '../../app/context/AppScrollSurfaceProvider';
import EditorPageActions, { type EditorPageActionsProps } from '../EditorPageActions';
import UnsavedChangesBar from '../UnsavedChangesBar';

// A full-page editor's unsaved-changes bar shows only while there are changes and the header's
// actions are scrolled out of view, and repeats those actions. Each test drives a
// fake IntersectionObserver explicitly; nothing waits on time.

interface DrivenObserver {
  callback: IntersectionObserverCallback;
  options: IntersectionObserverInit | undefined;
  targets: Set<Element>;
}
const observers: DrivenObserver[] = [];
class DrivenIntersectionObserver {
  private readonly record: DrivenObserver;
  constructor(callback: IntersectionObserverCallback, options?: IntersectionObserverInit) {
    this.record = { callback, options, targets: new Set() };
    observers.push(this.record);
  }
  observe(target: Element) {
    this.record.targets.add(target);
  }
  unobserve(target: Element) {
    this.record.targets.delete(target);
  }
  disconnect() {
    this.record.targets.clear();
  }
  takeRecords() {
    return [];
  }
}

/** Reports `ratio` of every observed header-actions element as visible. */
const scrollHeaderTo = (ratio: number) =>
  act(() => {
    for (const observer of observers) {
      for (const target of observer.targets) {
        observer.callback(
          [
            {
              target,
              isIntersecting: ratio > 0,
              intersectionRatio: ratio,
            } as IntersectionObserverEntry,
          ],
          {} as IntersectionObserver
        );
      }
    }
  });

const surface = document.createElement('main');

type EditorProps = Omit<EditorPageActionsProps, 'formId'> & { onSubmit?: () => void };

/** A minimal editor laid out as the three full-page editors are: header actions, form, bar. */
const Editor: React.FC<EditorProps> = ({ onSubmit, ...rest }) => {
  const [headerActions, setHeaderActions] = useState<HTMLDivElement | null>(null);
  const actions: EditorPageActionsProps = { formId: 'editor-form', ...rest };
  return (
    <AppScrollSurfaceProvider scrollElement={surface}>
      <article aria-label="Editor">
        <header>
          <div ref={setHeaderActions}>
            <EditorPageActions {...actions} />
          </div>
        </header>
        <form
          id="editor-form"
          onSubmit={(event) => {
            event.preventDefault();
            onSubmit?.();
          }}
        >
          <label>
            Last field
            <input />
          </label>
        </form>
        <UnsavedChangesBar {...actions} headerActions={headerActions} />
      </article>
    </AppScrollSurfaceProvider>
  );
};

const baseProps = (): EditorProps => ({
  dirty: true,
  saving: false,
  canSave: true,
  onClose: vi.fn(),
  onSave: vi.fn(),
  onSubmit: vi.fn(),
});

const bar = () => document.querySelector<HTMLElement>('[data-unsaved-changes-bar]');
const header = () => screen.getByRole('article').querySelector('header') as HTMLElement;

describe('UnsavedChangesBar', () => {
  beforeEach(() => {
    observers.length = 0;
    vi.stubGlobal('IntersectionObserver', DrivenIntersectionObserver);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  /**
   * Catches the bar sticking under the fixed mobile tab bar: below `lg` it
   * sticks the tab bar's own shared height above the scroll surface's edge, read from the one
   * --mobile-tab-bar-height the tab bar uses, plus the safe-area inset; from `lg` on the edge
   * itself. jsdom lays nothing out, so this pins the rule; the layout is checked in a browser.
   * One render, ~10 ms.
   */
  it('sticks above the mobile tab bar by its shared height, and on the edge from lg', () => {
    render(<Editor {...baseProps()} />);
    scrollHeaderTo(0);
    const classes = (bar() as HTMLElement).className.split(/\s+/);
    expect(classes).toContain(
      'bottom-[calc(var(--mobile-tab-bar-height)+env(safe-area-inset-bottom,0px))]'
    );
    expect(classes).toContain('lg:bottom-0');
    expect(classes.some((name) => name.includes('66px'))).toBe(false);
  });

  /** Catches a bar shown with nothing to save. One render and an observer report, ~10 ms. */
  it('stays hidden while the editor has no changes, even with the header scrolled away', () => {
    render(<Editor {...baseProps()} dirty={false} />);
    scrollHeaderTo(0);
    expect(bar()).toBeNull();
  });

  /** Catches a bar duplicating header actions the viewer can see. One render, ~10 ms. */
  it('stays hidden while there are changes but the header actions are in view', () => {
    render(<Editor {...baseProps()} />);
    expect(bar()).toBeNull();
    scrollHeaderTo(1);
    expect(bar()).toBeNull();
    // Mostly visible still counts as in view.
    scrollHeaderTo(0.6);
    expect(bar()).toBeNull();
  });

  /**
   * Catches the bar not showing once the header scrolls away, or observing the wrong element or
   * scroll root. One render and two observer reports, ~15 ms.
   */
  it('shows once there are changes and the header actions are scrolled out of view', () => {
    render(<Editor {...baseProps()} />);
    const observer = observers.at(-1);
    expect(observer?.options?.root).toBe(surface);
    expect([...(observer?.targets ?? [])]).toEqual([header().firstElementChild]);
    scrollHeaderTo(0);
    const shown = bar();
    expect(shown).not.toBeNull();
    expect(within(shown as HTMLElement).getByText('Unsaved changes')).toBeTruthy();
    expect(within(shown as HTMLElement).getByRole('button', { name: 'Cancel' })).toBeTruthy();
    expect(within(shown as HTMLElement).getByRole('button', { name: 'Save changes' })).toBeTruthy();
    // Barely visible still counts as out of view.
    scrollHeaderTo(0.2);
    expect(bar()).not.toBeNull();
  });

  /**
   * Catches a bar left behind after the reason for it goes: saved, cancelled (discarded) or
   * the header scrolled back. Three renders and observer reports, ~30 ms.
   */
  it('goes away after save, after cancel, and when the header scrolls back', () => {
    const props = baseProps();
    const view = render(<Editor {...props} />);
    scrollHeaderTo(0);
    expect(bar()).not.toBeNull();
    scrollHeaderTo(1);
    expect(bar()).toBeNull();

    scrollHeaderTo(0);
    expect(bar()).not.toBeNull();
    fireEvent.click(within(bar() as HTMLElement).getByRole('button', { name: 'Save changes' }));
    view.rerender(<Editor {...props} saving />);
    expect(bar()).not.toBeNull();
    view.rerender(<Editor {...props} dirty={false} />);
    expect(bar()).toBeNull();

    view.rerender(<Editor {...props} />);
    expect(bar()).not.toBeNull();
    fireEvent.click(within(bar() as HTMLElement).getByRole('button', { name: 'Cancel' }));
    expect(props.onClose).toHaveBeenCalledTimes(1);
    view.rerender(<Editor {...props} dirty={false} />);
    expect(bar()).toBeNull();
  });

  /**
   * Catches the bar's buttons drifting from the header's: other handlers, another form, or
   * different disabled states. A few renders and clicks, ~30 ms.
   */
  it('runs the header actions: the same Cancel, Save and disabled state', () => {
    const props = baseProps();
    const view = render(<Editor {...props} />);
    scrollHeaderTo(0);
    const inBar = within(bar() as HTMLElement);
    const inHeader = within(header());

    fireEvent.click(inBar.getByRole('button', { name: 'Save changes' }));
    expect(props.onSave).toHaveBeenCalledTimes(1);
    expect(props.onSubmit).toHaveBeenCalledTimes(1);
    fireEvent.click(inHeader.getByRole('button', { name: 'Save changes' }));
    expect(props.onSave).toHaveBeenCalledTimes(2);
    expect(props.onSubmit).toHaveBeenCalledTimes(2);
    expect(inBar.getByRole('button', { name: 'Save changes' })).toHaveAttribute(
      'form',
      'editor-form'
    );

    fireEvent.click(inBar.getByRole('button', { name: 'Cancel' }));
    fireEvent.click(inHeader.getByRole('button', { name: 'Cancel' }));
    expect(props.onClose).toHaveBeenCalledTimes(2);

    view.rerender(<Editor {...props} canSave={false} />);
    expect(
      within(bar() as HTMLElement).getByRole('button', { name: 'Save changes' })
    ).toBeDisabled();
    expect(inHeader.getByRole('button', { name: 'Save changes' })).toBeDisabled();

    view.rerender(<Editor {...props} saving />);
    const barButtons = within(bar() as HTMLElement);
    expect(barButtons.getByRole('button', { name: 'Saving…' })).toBeDisabled();
    expect(barButtons.getByRole('button', { name: 'Cancel' })).toBeDisabled();
    expect(inHeader.getByRole('button', { name: 'Saving…' })).toBeDisabled();
  });

  /**
   * Catches a bar laid over the editor's end (fixed or absolute) instead of keeping its own
   * height of room there after the last field, and a bar that takes focus. One render, ~10 ms.
   */
  it('keeps its own room at the editor end while shown, and does not take focus', () => {
    render(<Editor {...baseProps()} />);
    const field = screen.getByLabelText('Last field');
    field.focus();
    scrollHeaderTo(0);
    const shown = bar() as HTMLElement;
    const article = screen.getByRole('article');
    // Last in the editor and in its flow: sticky, never fixed or absolute, so its height is
    // reserved after the form and the last field scrolls fully into view above it.
    expect(article.lastElementChild).toBe(shown);
    expect(shown.className).toMatch(/\bsticky\b/);
    expect(shown.className).not.toMatch(/(^|\s)(fixed|absolute)(\s|$)/);
    // At phone width Cancel and Save wrap together, below Unsaved changes, never apart.
    const inBar = within(shown);
    expect(inBar.getByRole('button', { name: 'Cancel' }).parentElement).toBe(
      inBar.getByRole('button', { name: 'Save changes' }).parentElement
    );
    // Reduced motion drops the entrance.
    expect(shown.className).toMatch(/\bmotion-reduced:animate-none\b/);
    expect(document.activeElement).toBe(field);
    scrollHeaderTo(1);
    expect(article.lastElementChild?.tagName).toBe('FORM');
  });

  /**
   * Catches a focused field left hidden behind the bar, and focus dropped to the page when the
   * bar goes. Fixed rectangles stand in for layout. One render and two focus moves, ~20 ms.
   */
  it('scrolls a covered focused field above it, and hands its own focus back to the header', () => {
    const scrollBy = vi.fn();
    surface.scrollBy = scrollBy as unknown as typeof surface.scrollBy;
    const rect = (top: number, bottom: number) => ({ top, bottom }) as DOMRect;
    vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue(rect(0, 800));
    const props = baseProps();
    const view = render(<Editor {...props} />);
    scrollHeaderTo(0);
    vi.spyOn(bar() as HTMLElement, 'getBoundingClientRect').mockReturnValue(rect(700, 760));
    const field = screen.getByLabelText('Last field');
    vi.spyOn(field, 'getBoundingClientRect').mockReturnValue(rect(690, 730));

    act(() => field.focus());
    // 730 + 8 clearance - 700 = 38px up, so the field sits wholly above the bar.
    expect(scrollBy).toHaveBeenCalledWith({ top: 38 });

    const save = within(bar() as HTMLElement).getByRole('button', { name: 'Save changes' });
    act(() => save.focus());
    view.rerender(<Editor {...props} dirty={false} />);
    expect(bar()).toBeNull();
    expect(document.activeElement).toBe(within(header()).getByRole('button', { name: 'Done' }));
  });
});
