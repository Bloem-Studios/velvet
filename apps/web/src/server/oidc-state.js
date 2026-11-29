const MAX_PENDING_OIDC_STATES = 5;

const normalizePendingStates = (session) => {
  if (!session || typeof session !== 'object') {
    return [];
  }

  if (Array.isArray(session.oidcStates)) {
    return session.oidcStates.filter((entry) => entry && typeof entry.state === 'string');
  }

  if (session.oidc && typeof session.oidc.state === 'string') {
    return [session.oidc];
  }

  return [];
};

export const rememberOidcLoginState = (session, loginState) => {
  if (!session || typeof session !== 'object') {
    return;
  }

  const pendingStates = normalizePendingStates(session).filter(
    (entry) => entry.state !== loginState.state
  );

  pendingStates.push(loginState);
  session.oidcStates = pendingStates.slice(-MAX_PENDING_OIDC_STATES);
  session.oidc = loginState;
};

export const consumeOidcLoginState = (session, state) => {
  if (!session || typeof session !== 'object' || typeof state !== 'string') {
    return null;
  }

  const pendingStates = normalizePendingStates(session);
  const matchingState = pendingStates.find((entry) => entry.state === state) || null;

  if (!matchingState) {
    return null;
  }

  session.oidcStates = pendingStates.filter((entry) => entry.state !== state);
  session.oidc = session.oidcStates.at(-1) || null;

  return matchingState;
};
