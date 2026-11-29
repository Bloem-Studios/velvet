import { afterEach, describe, expect, it } from 'vitest';
import { isShortcutSuppressed } from '../performerReview/reviewKeys';

const pressOn = (target: HTMLElement): boolean => {
  let suppressed: boolean | undefined;
  target.addEventListener('keydown', (event) => {
    suppressed = isShortcutSuppressed(event);
  });
  target.dispatchEvent(new KeyboardEvent('keydown', { key: 'j', bubbles: true }));
  return suppressed!;
};

const input = (type: string): HTMLInputElement => {
  const element = document.createElement('input');
  element.type = type;
  return element;
};

describe('isShortcutSuppressed', () => {
  afterEach(() => {
    document.body.replaceChildren();
  });

  // A checkbox or radio keeps its keys wherever it is.
  it('leaves a choice’s keys to it, and a button’s to the queue', () => {
    const choices = [
      input('checkbox'),
      input('radio'),
      input('text'),
      document.createElement('select'),
    ];
    const buttons = [document.createElement('button'), input('button'), input('submit')];
    const heading = document.createElement('h2');
    heading.tabIndex = -1;
    document.body.append(...choices, ...buttons, heading);
    for (const choice of choices) expect(pressOn(choice)).toBe(true);
    for (const button of [...buttons, heading, document.body]) expect(pressOn(button)).toBe(false);
  });

  it('leaves every key in a disclosure or a group of choices to it', () => {
    const details = document.createElement('details');
    const summary = document.createElement('summary');
    const fieldset = document.createElement('fieldset');
    const label = document.createElement('label');
    const button = document.createElement('button');
    fieldset.append(label, button);
    details.append(summary, fieldset);
    document.body.append(details);
    for (const target of [summary, label, button]) expect(pressOn(target)).toBe(true);
  });
});
