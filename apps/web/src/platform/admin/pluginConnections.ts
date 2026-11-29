import type { ExtensionInstallation } from '../velvet/generated';

/** What an installed plugin's manifest asks the connection form for. */
export interface ConnectablePlugin {
  id: string;
  name: string;
  needsAPIKey: boolean;
  needsBaseURL: boolean;
  /** The server's default endpoint for a fixed-host plugin; empty when a base URL is needed. */
  defaultEndpoint: string;
}

/**
 * The enabled metadata provider plugins a plugin connection can use: a plugin that takes an
 * administrator base URL, or one with its own fixed hosts.
 */
export const connectablePlugins = (items: ExtensionInstallation[]): ConnectablePlugin[] =>
  items
    .filter((item) => {
      const broker = item.manifest.httpBroker;
      return (
        item.state === 'enabled' &&
        item.manifest.resources.includes('metadata-provider') &&
        broker !== undefined &&
        (broker.administratorBaseUrl === true ||
          (!broker.providerEndpointHosts && broker.allowedHosts.length > 0))
      );
    })
    .map((item) => ({
      id: item.manifest.id,
      name: item.manifest.name,
      needsAPIKey: (item.manifest.httpBroker?.credentialHandles.length ?? 0) > 0,
      needsBaseURL: item.manifest.httpBroker?.administratorBaseUrl === true,
      defaultEndpoint:
        item.manifest.httpBroker?.administratorBaseUrl === true
          ? ''
          : `https://${item.manifest.httpBroker?.allowedHosts[0] ?? ''}`,
    }))
    .sort((left, right) => left.name.localeCompare(right.name));
