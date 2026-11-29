import { afterEach, describe, expect, it, vi } from 'vitest';
import { i18n } from '@lingui/core';
import { getDefaultHelpTourSteps, resolveHelpTourSteps, startHelpTour } from '../helpTour';

describe('help tour loader', () => {
  afterEach(() => {
    delete document.documentElement.dataset.motion;
  });

  it('keeps Standard Surface Basics to the agreed app-shell sequence', () => {
    expect(getDefaultHelpTourSteps().map((step) => step.id)).toEqual([
      'home',
      'primary-nav',
      'search',
      'content-category',
      'video-type',
      'quick-settings',
      'help',
    ]);
  });

  it('does not import Driver.js when help is disabled', async () => {
    const importDriver = vi.fn();

    const didStart = await startHelpTour({
      enabled: false,
      importDriver,
    });

    expect(didStart).toBe(false);
    expect(importDriver).not.toHaveBeenCalled();
  });

  it('starts the tour without motion and follows the live app policy', async () => {
    document.body.innerHTML = '<button data-help-tour="home">Home</button>';
    document.documentElement.dataset.motion = 'reduce';
    const drive = vi.fn();
    const setConfig = vi.fn();
    const driver = vi.fn(() => ({ drive, setConfig }));

    const didStart = await startHelpTour({
      enabled: true,
      importDriver: async () => ({ driver }),
      steps: [
        {
          id: 'home',
          element: '[data-help-tour="home"]',
          title: 'Home',
          description: 'Return to the main screen.',
        },
      ],
    });

    expect(didStart).toBe(true);
    expect(driver).toHaveBeenCalledWith(
      expect.objectContaining({ showProgress: true, animate: false, smoothScroll: false })
    );
    expect(drive).toHaveBeenCalledTimes(1);

    document.documentElement.dataset.motion = 'allow';
    await Promise.resolve();
    expect(setConfig).toHaveBeenCalledWith(
      expect.objectContaining({ animate: true, smoothScroll: true })
    );

    setConfig.mock.calls[0][0].onDestroyed();
    document.documentElement.dataset.motion = 'reduce';
    await Promise.resolve();
    expect(setConfig).toHaveBeenCalledTimes(1);
  });

  it('resolves the first available selector for each step', () => {
    document.body.innerHTML = '<button data-help-tour="fallback">Fallback</button>';

    const steps = resolveHelpTourSteps([
      {
        id: 'fallback',
        element: ['[data-help-tour="missing"]', '[data-help-tour="fallback"]'],
        title: 'Fallback',
        description: 'Uses the selector that exists.',
      },
    ]);

    expect(steps).toHaveLength(1);
    expect(steps[0].element).toBe(document.querySelector('[data-help-tour="fallback"]'));
  });

  it('uses the active Lingui catalog for default tour copy', () => {
    const translate = vi.spyOn(i18n, '_').mockImplementation((descriptor: unknown) => {
      const message =
        typeof descriptor === 'object' && descriptor !== null && 'message' in descriptor
          ? String((descriptor as { message?: string }).message)
          : String(descriptor);

      if (message === 'Home') {
        return 'Inicio';
      }

      if (
        message === 'Start here to get back to your main recommendations and library entry points.'
      ) {
        return 'Vuelve a tus recomendaciones principales y puntos de entrada de biblioteca.';
      }

      return message;
    });

    const [homeStep] = getDefaultHelpTourSteps();

    expect(homeStep.title).toBe('Inicio');
    expect(homeStep.description).toBe(
      'Vuelve a tus recomendaciones principales y puntos de entrada de biblioteca.'
    );

    translate.mockRestore();
  });
});
