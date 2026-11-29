import { afterEach, describe, expect, it, vi } from 'vitest';

import { LOGOUT_PATH, submitLogout } from '../logout';

describe('browser sign-out', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    document.body.innerHTML = '';
  });

  it('signs out with a same-origin form POST, never a GET navigation', () => {
    const submitted: HTMLFormElement[] = [];
    vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (
      this: HTMLFormElement
    ) {
      submitted.push(this);
    });

    submitLogout();

    expect(submitted).toHaveLength(1);
    const [form] = submitted;
    expect(form.method).toBe('post');
    expect(new URL(form.action).pathname).toBe(LOGOUT_PATH);
    expect(LOGOUT_PATH).toBe('/auth/logout');
    expect(form.isConnected).toBe(true);
  });
});
