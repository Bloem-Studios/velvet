import {
  getComponentHealth,
  getSystemInfo,
  listAuthorizationAuditEvents,
  type AuthorizationAuditEvent,
  type ComponentHealth,
  type LegacyPluginRetirementManifest,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';

export const readComponentHealth = async (signal?: AbortSignal): Promise<ComponentHealth> =>
  callVelvetSdk(() =>
    getComponentHealth({ signal: compatibleVelvetSignal(signal), throwOnError: true })
  );

export const listRecentAuthorizationEvents = async (
  signal?: AbortSignal
): Promise<AuthorizationAuditEvent[]> =>
  (
    await callVelvetSdk(() =>
      listAuthorizationAuditEvents({
        query: { limit: 50 },
        signal: compatibleVelvetSignal(signal),
        throwOnError: true,
      })
    )
  ).items;

export const readPluginRetirement = async (
  signal?: AbortSignal
): Promise<LegacyPluginRetirementManifest> =>
  (
    await callVelvetSdk(() =>
      getSystemInfo({ signal: compatibleVelvetSignal(signal), throwOnError: true })
    )
  ).legacyPluginRetirement;
