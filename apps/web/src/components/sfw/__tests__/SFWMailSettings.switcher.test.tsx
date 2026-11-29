import React from 'react';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import SFWMailSettings from '../SFWMailSettings';

// The hidden mode switcher is a native modal dialog: it takes focus, keeps the page
// behind it inert, and closes on Escape. A browser without showModal() still shows it, as the
// overlay it was before.

const navigate = vi.hoisted(() => vi.fn());
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }));
vi.mock('../../../hooks/useVersion', () => ({
  useVersion: () => ({ versionInfo: { version: '2.4.1' }, loading: false, error: null }),
}));

type DialogPrototype = {
  showModal?: (this: HTMLDialogElement) => void;
  close?: (this: HTMLDialogElement) => void;
};
const dialogPrototype = HTMLDialogElement.prototype as unknown as DialogPrototype;
const original = { showModal: dialogPrototype.showModal, close: dialogPrototype.close };

const openSwitcher = () => {
  const version = screen.getByText('Version').parentElement!;
  for (let tap = 0; tap < 5; tap += 1) fireEvent.click(version);
};

describe('SFW mode switcher dialog', () => {
  beforeEach(() => {
    navigate.mockReset();
    localStorage.clear();
  });

  afterEach(() => {
    dialogPrototype.showModal = original.showModal;
    dialogPrototype.close = original.close;
  });

  it('opens as a modal dialog, named by its heading, when showModal() exists', () => {
    const showModal = vi.fn(function (this: HTMLDialogElement) {
      this.setAttribute('open', '');
    });
    dialogPrototype.showModal = showModal;
    dialogPrototype.close = vi.fn(function (this: HTMLDialogElement) {
      this.removeAttribute('open');
      this.dispatchEvent(new Event('close'));
    });
    render(<SFWMailSettings />);

    openSwitcher();

    expect(showModal).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('dialog', { name: 'Switch Mode' })).toBeTruthy();
  });

  it('closes on Escape (the dialog cancel event)', () => {
    dialogPrototype.showModal = vi.fn(function (this: HTMLDialogElement) {
      this.setAttribute('open', '');
    });
    dialogPrototype.close = vi.fn(function (this: HTMLDialogElement) {
      this.removeAttribute('open');
    });
    render(<SFWMailSettings />);
    openSwitcher();

    act(() => {
      screen.getByRole('dialog').dispatchEvent(new Event('cancel', { cancelable: true }));
    });

    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('still shows the switcher without showModal(), and switching still works', () => {
    dialogPrototype.showModal = undefined;
    dialogPrototype.close = undefined;
    render(<SFWMailSettings />);

    openSwitcher();
    const dialog = screen.getByRole('dialog', { name: 'Switch Mode' });
    expect(dialog.hasAttribute('open')).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: 'Desktop' }));
    expect(localStorage.getItem('surfaceMode')).toBe('desktop');
    expect(navigate).toHaveBeenCalledWith({ to: '/' });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('offers no Big Screen mode', () => {
    render(<SFWMailSettings />);
    openSwitcher();
    expect(screen.queryByRole('button', { name: /Big Screen/i })).toBeNull();
  });

  // Closing must happen while the dialog is still in the document, and focus
  // returns to a real opener button rather than falling to <body>.
  const versionButton = () => screen.getByRole('button', { name: /Version/ });

  const installModalDialog = (closedWhileConnected: boolean[]) => {
    dialogPrototype.showModal = vi.fn(function (this: HTMLDialogElement) {
      this.setAttribute('open', '');
      this.querySelector('button')?.focus();
    });
    dialogPrototype.close = vi.fn(function (this: HTMLDialogElement) {
      closedWhileConnected.push(this.isConnected);
      this.removeAttribute('open');
    });
  };

  it('opens from a focusable Version button', () => {
    render(<SFWMailSettings />);
    expect(versionButton().tagName).toBe('BUTTON');
  });

  it.each([
    ['Escape (the cancel event)', () => fireCancel()],
    ['Cancel', () => fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))],
  ])('closes the modal dialog while connected and refocuses the opener: %s', (_name, close) => {
    const closedWhileConnected: boolean[] = [];
    installModalDialog(closedWhileConnected);
    render(<SFWMailSettings />);
    openSwitcher();
    expect(screen.getByRole('dialog').contains(document.activeElement)).toBe(true);

    act(() => close());

    expect(screen.queryByRole('dialog')).toBeNull();
    expect(closedWhileConnected).toEqual([true]);
    expect(document.activeElement).toBe(versionButton());
  });

  it('without showModal(), takes focus, closes on Escape and refocuses the opener', () => {
    dialogPrototype.showModal = undefined;
    dialogPrototype.close = undefined;
    render(<SFWMailSettings />);
    openSwitcher();
    const dialog = screen.getByRole('dialog');
    expect(dialog.contains(document.activeElement)).toBe(true);

    fireEvent.keyDown(document.activeElement!, { key: 'Escape', code: 'Escape' });

    expect(screen.queryByRole('dialog')).toBeNull();
    expect(document.activeElement).toBe(versionButton());
  });
});

const fireCancel = () =>
  screen.getByRole('dialog').dispatchEvent(new Event('cancel', { cancelable: true }));
