import { t } from '@lingui/core/macro';

import type { CatalogEntity } from '../platform/velvet/canonicalScenesSdk';

/** Where a scene's link to a performer, studio or tag came from. */
export type SceneLinkSource = NonNullable<CatalogEntity['linkSource']>;

const providerDisplayName = (provider: Pick<SceneLinkSource, 'providerName' | 'providerKey'>) =>
  provider.providerName || provider.providerKey || t`a metadata provider`;

/** The providers credited for a link, including the scalar source on older servers. */
const providerSummary = (source: SceneLinkSource) => {
  const [first, second] = source.providers ?? [];
  const provider = providerDisplayName(first ?? source);
  const remaining = (source.providers?.length ?? 0) - 1;
  if (remaining > 1) return t`${provider} +${remaining}`;
  if (second) {
    const otherProvider = providerDisplayName(second);
    return t`${provider} and ${otherProvider}`;
  }
  return provider;
};

/** Only administrators receive a source to display. */
export const linkSourceLabel = (source?: SceneLinkSource): string | null => {
  if (!source) return null;
  if (source.kind === 'manual') return t`Added by hand`;
  if (source.kind === 'imported') return t`Imported`;
  const provider = providerSummary(source);
  return source.noLongerReturned ? t`No longer returned by ${provider}` : t`From ${provider}`;
};

/** Names the current link in Match Review, where another provider's claim can appear beside it. */
export const linkSourceSentence = (name: string, source?: SceneLinkSource): string | null => {
  if (!source) return null;
  if (source.kind === 'manual') return t`${name} was added by hand.`;
  if (source.kind === 'imported') return t`${name} was imported.`;
  const provider = providerSummary(source);
  return source.noLongerReturned
    ? t`${name} came from ${provider}, which no longer returns it.`
    : t`${name} came from ${provider}.`;
};
