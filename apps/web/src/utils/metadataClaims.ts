import type { RelationalMetadataClaim } from '../platform/velvet/generated';

/**
 * Match the catalog's authority, confidence, then recency order for each field. Expired claims
 * are never shown; operator values that no library provider supplies still are.
 */
export const selectProfileClaims = (
  claims: RelationalMetadataClaim[]
): Map<string, RelationalMetadataClaim> => {
  const selected = new Map<string, RelationalMetadataClaim>();
  for (const claim of claims) {
    if (claim.status === 'expired') continue;
    const current = selected.get(claim.field);
    if (
      !current ||
      claim.authority > current.authority ||
      (claim.authority === current.authority && claim.confidence > current.confidence) ||
      (claim.authority === current.authority &&
        claim.confidence === current.confidence &&
        claim.observedAt > current.observedAt)
    )
      selected.set(claim.field, claim);
  }
  return selected;
};
