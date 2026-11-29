/**
 * In-app Jellyfin mode session.
 *
 * The Jellyfin access token is the device credential itself (`username:code`), so it is kept in
 * sessionStorage only — it disappears with the tab/WebView session and is never persisted in
 * localStorage. Values written to localStorage by earlier builds are removed on first use.
 */

const ACCESS_TOKEN_KEY = 'jellyfin_access_token';
const USER_ID_KEY = 'jellyfin_user_id';
const MODE_KEY = 'jellyfin_mode';
const KEYS = [ACCESS_TOKEN_KEY, USER_ID_KEY, MODE_KEY];

const readSession = (key: string): string | null => {
  try {
    return sessionStorage.getItem(key);
  } catch {
    return null;
  }
};

/** Remove credentials persisted in localStorage by earlier builds. */
export function purgeLegacyJellyfinStorage(): void {
  try {
    for (const key of KEYS) localStorage.removeItem(key);
  } catch {
    // Ignore unavailable storage.
  }
}

export function setJellyfinSession({
  accessToken,
  userId,
}: {
  accessToken: string;
  userId: string;
}): void {
  purgeLegacyJellyfinStorage();
  try {
    sessionStorage.setItem(ACCESS_TOKEN_KEY, accessToken);
    sessionStorage.setItem(USER_ID_KEY, userId);
    sessionStorage.setItem(MODE_KEY, 'true');
  } catch {
    // Without session storage the in-app Jellyfin mode cannot persist across navigations.
  }
}

export function clearJellyfinSession(): void {
  purgeLegacyJellyfinStorage();
  try {
    for (const key of KEYS) sessionStorage.removeItem(key);
  } catch {
    // Ignore unavailable storage.
  }
}

export function getJellyfinAccessToken(): string | null {
  return readSession(ACCESS_TOKEN_KEY);
}

export function getJellyfinSessionUserId(): string | null {
  return readSession(USER_ID_KEY);
}

export function isJellyfinSessionMode(): boolean {
  return readSession(MODE_KEY) === 'true';
}
