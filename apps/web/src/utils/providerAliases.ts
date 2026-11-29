import type { ProviderAliasDetail } from '../platform/velvet/generated';

/**
 * A saved provider ID. On administrator answers Core sends, beside the plain
 * aliases, what the record behind each one is (status, name, provider page).
 */
export type SavedProviderAlias = Pick<ProviderAliasDetail, 'namespace' | 'externalId'> &
  Partial<Omit<ProviderAliasDetail, 'namespace' | 'externalId'>> & {
    /** The current ID this one was merged into on the provider. */
    retiredInto?: string;
  };

/**
 * Whether a saved ID is retired: the provider merged it into another (Core marks it, or the
 * provider redirects it). It stays for matching old references and is shown as a quiet line, not
 * as another identity.
 */
export const isRetiredProviderAlias = (alias: SavedProviderAlias): boolean =>
  Boolean(alias.retiredInto) || (alias.status !== 'current' && Boolean(alias.mergedIntoExternalId));

/** Core's retired marks, from the plain aliases, added to the described ones. */
export const withRetiredMarks = (
  aliases: SavedProviderAlias[],
  marked: SavedProviderAlias[]
): SavedProviderAlias[] => {
  const retired = new Map(
    marked
      .filter((alias) => alias.retiredInto)
      .map((alias) => [`${alias.namespace}\u0000${alias.externalId}`, alias.retiredInto])
  );
  return aliases.map((alias) => {
    const into = retired.get(`${alias.namespace}\u0000${alias.externalId}`);
    return into && !alias.retiredInto ? { ...alias, retiredInto: into } : alias;
  });
};

/** Whether Core described any of the saved IDs. */
export const hasProviderIdDetails = (aliases: SavedProviderAlias[]): boolean =>
  aliases.some((alias) => Boolean(alias.status));

/** One entry per provider ID, keeping the described entry when an ID is saved twice. */
export const uniqueProviderAliases = (aliases: SavedProviderAlias[]): SavedProviderAlias[] => {
  const byId = new Map<string, SavedProviderAlias>();
  for (const alias of aliases) {
    const saved = byId.get(alias.externalId);
    if (!saved || (!saved.status && alias.status)) byId.set(alias.externalId, alias);
  }
  return Array.from(byId.values());
};
