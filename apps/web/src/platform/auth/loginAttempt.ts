const LOGIN_ATTEMPT_KEY = 'velvet.auth.login-attempt';
const LOGIN_ATTEMPT_TTL_MS = 2 * 60 * 1000;

interface LoginAttempt {
  returnTo: string;
  attemptedAt: number;
}

export const readRecentLoginAttempt = (returnTo: string): boolean => {
  try {
    const stored = window.sessionStorage.getItem(LOGIN_ATTEMPT_KEY);
    if (!stored) return false;
    const attempt = JSON.parse(stored) as Partial<LoginAttempt>;
    const age = typeof attempt.attemptedAt === 'number' ? Date.now() - attempt.attemptedAt : NaN;
    return (
      attempt.returnTo === returnTo &&
      Number.isFinite(age) &&
      age >= 0 &&
      age < LOGIN_ATTEMPT_TTL_MS
    );
  } catch {
    return false;
  }
};

export const recordLoginAttempt = (returnTo: string): void => {
  try {
    window.sessionStorage.setItem(
      LOGIN_ATTEMPT_KEY,
      JSON.stringify({ returnTo, attemptedAt: Date.now() } satisfies LoginAttempt)
    );
  } catch {
    // Sign-in still works when storage is unavailable; only loop containment is degraded.
  }
};

export const clearLoginAttempt = (): void => {
  try {
    window.sessionStorage.removeItem(LOGIN_ATTEMPT_KEY);
  } catch {
    // Storage can be unavailable in privacy-restricted browser contexts.
  }
};
