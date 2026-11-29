import { plural, t } from '@lingui/core/macro';

export interface MetadataRefreshReason {
  /** The row's short state: Unavailable for a provider to try again later, Error otherwise. */
  label: string;
  message: string;
}

const UNAVAILABLE_CODES = new Set([
  'upstream_unavailable',
  'provider_unavailable',
  'metadata_provider_unreachable',
  'timeout',
  'rate_limited',
  'plugin_unavailable',
  'metadata_plugin_unavailable',
]);

/**
 * Why one provider's refresh did not complete, by the code Core recorded for its job or run event.
 * The generic text stays only for a code this client does not know. A rate-limited
 * provider says when to retry while Core holds it (`holdUntil`).
 */
export const metadataRefreshReason = (
  code: string,
  providerName: string,
  holdUntil: string | null | undefined,
  now = Date.now()
): MetadataRefreshReason => {
  const label = UNAVAILABLE_CODES.has(code) ? t`Unavailable` : t`Error`;
  switch (code) {
    case 'upstream_unavailable':
    case 'provider_unavailable':
      return { label, message: t`${providerName} is temporarily unavailable. Try again later.` };
    case 'metadata_provider_unreachable':
    case 'timeout':
      return {
        label,
        message: t`Couldn't reach ${providerName}. Check the endpoint and the server's network, then try again.`,
      };
    case 'authentication_failed':
    case 'permission_denied':
    case 'metadata_credentials_rejected':
      return {
        label,
        message: t`${providerName} rejected the credentials. Check them in Administration, Metadata providers.`,
      };
    case 'rate_limited': {
      const until = holdUntil ? Date.parse(holdUntil) : NaN;
      const minutes = Number.isFinite(until) ? Math.ceil((until - now) / 60_000) : 0;
      return {
        label,
        message:
          minutes > 0
            ? plural(minutes, {
                one: `${providerName} is limiting requests. Try again in # minute.`,
                other: `${providerName} is limiting requests. Try again in # minutes.`,
              })
            : t`${providerName} is limiting requests. Try again in a few minutes.`,
      };
    }
    case 'plugin_update_required':
    case 'metadata_plugin_update_required':
      // The saved API Key needs the plugin's update the administrator has not approved yet:
      // approving it in Plugins is the fix, not new credentials.
      return { label, message: t`Approve the ${providerName} plugin update to use an API Key.` };
    case 'plugin_unavailable':
    case 'metadata_plugin_unavailable':
      return {
        label,
        message: t`${providerName} needs its plugin. Install and enable it in Plugins.`,
      };
    case 'invalid_result':
    case 'result_too_large':
      return {
        label,
        message: t`${providerName} returned data Velvet could not use. Try refreshing later.`,
      };
    case 'request_invalid':
      return {
        label,
        message: t`${providerName} refused the request. Check the provider's settings, then try again.`,
      };
    case 'provider_failed':
      return {
        label,
        message: t`${providerName} could not complete the request. Try again later.`,
      };
    default:
      return { label, message: t`Refresh could not be completed. Check Activity before retrying.` };
  }
};

/** Activity, opened on one job when it is known. */
export const activityLink = (libraryId: string, jobId?: string | null): string =>
  jobId
    ? `/admin?library=${encodeURIComponent(libraryId)}&job=${encodeURIComponent(jobId)}#operational-jobs`
    : '/admin#operational-jobs';
