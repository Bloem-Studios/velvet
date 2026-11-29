export const ACCOUNT_CHECK_EVENT = 'velvet-account-check';

/** Account-change evidence requires a session answer from a lookup made after this signal. */
export const requestSessionCheck = (reason: 'check' | 'account-change'): void => {
  window.dispatchEvent(new CustomEvent(ACCOUNT_CHECK_EVENT, { detail: reason }));
};
