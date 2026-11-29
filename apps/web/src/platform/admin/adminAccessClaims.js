const isRecord = (value) => typeof value === 'object' && value !== null;

const containsAdminRole = (value) =>
  Array.isArray(value) && value.some((role) => typeof role === 'string' && role.trim() === 'admin');

const recordContainsAdminRole = (record) => {
  if (!isRecord(record)) return false;
  // Match Core's trimmed, case-sensitive role predicate. Web receives these claims from
  // trusted UserInfo; Core reads its independently verified access token.
  if (containsAdminRole(record.roles)) return true;
  return isRecord(record.realm_access) && containsAdminRole(record.realm_access.roles);
};

export const hasVelvetAdministratorClaim = (user) =>
  recordContainsAdminRole(user) ||
  (isRecord(user?.profile) && recordContainsAdminRole(user.profile));
