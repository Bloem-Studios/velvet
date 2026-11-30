// Bloem: the gateway tells Core the signed-in user's display name and email, so the play log
// (Now Playing, Play History) can show who watched. Called after sign-in and after each
// successful UserInfo re-check, fire-and-forget: it never rejects, never delays the caller, and
// never logs the name, email or token. Core keeps a stored value when a pushed field is empty.

const PROFILE_PATH = '/api/v1/bloem/account-profile';
const TIMEOUT_MS = 5_000;

const text = (value) => (typeof value === 'string' ? value : '');

const safeLog = (logger, message, fields) => {
  try {
    logger?.warn?.(message, fields);
  } catch {
    // A failing logger must not turn a fire-and-forget push into a rejection.
  }
};

/**
 * PUTs { displayName, email, preferredUsername } to Core as the user, with their access token.
 * Resolves in every case.
 */
export async function pushAccountProfile({
  baseUrl,
  accessToken,
  user,
  fetchImpl = fetch,
  logger,
} = {}) {
  if (typeof baseUrl !== 'string' || !baseUrl.trim()) return;
  if (typeof accessToken !== 'string' || !accessToken.trim()) return;
  if (!user || typeof user !== 'object') return;

  const body = JSON.stringify({
    displayName: text(user.name),
    email: text(user.email),
    preferredUsername: text(user.profile?.preferred_username),
  });
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), TIMEOUT_MS);
  try {
    const url = `${baseUrl.trim().replace(/\/+$/, '')}${PROFILE_PATH}`;
    const response = await fetchImpl(url, {
      method: 'PUT',
      headers: {
        Authorization: `Bearer ${accessToken.trim()}`,
        'Velvet-API-Version': 'v1',
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body,
      signal: controller.signal,
    });
    // The answer body is never read: an error message could echo the profile.
    await response.body?.cancel().catch(() => {});
    if (!response.ok) {
      safeLog(logger, 'Bloem account profile push was refused', { status: response.status });
    }
  } catch (error) {
    safeLog(logger, 'Bloem account profile push failed', {
      reason: controller.signal.aborted ? 'timeout' : error?.name || 'error',
    });
  } finally {
    clearTimeout(timer);
  }
}
