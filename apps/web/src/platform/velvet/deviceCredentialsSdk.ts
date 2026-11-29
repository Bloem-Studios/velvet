import {
  adminRevokeDeviceCredential as sdkAdminRevoke,
  approveQuickConnect as sdkApproveQuickConnect,
  createDeviceCredential as sdkCreate,
  createDevicePairingCode as sdkCreatePairingCode,
  listAllDeviceCredentials as sdkListAll,
  listDeviceCredentials as sdkList,
  revokeAllDeviceCredentials as sdkRevokeAll,
  revokeDeviceCredential as sdkRevoke,
  type DeviceCredentialRequest,
} from './generated';
import { callVelvetSdk, compatibleVelvetSignal } from './sdkTransport';

export type {
  AdminDeviceCredential,
  DeviceCredential,
  DeviceCredentialRequest,
  DevicePairingCode,
  IssuedDeviceCredential,
  QuickConnectApproval,
} from './generated';

/** The signed-in account's media player credentials (Jellyfin/Emby players, DeoVR). */
export const listDeviceCredentials = async (signal?: AbortSignal) =>
  (
    await callVelvetSdk(() =>
      sdkList({ signal: compatibleVelvetSignal(signal), throwOnError: true })
    )
  ).items;

/** Creates a credential; the answer carries the code, which is never shown again. */
export const createDeviceCredential = (body: DeviceCredentialRequest) =>
  callVelvetSdk(() => sdkCreate({ body, throwOnError: true }));

export const revokeDeviceCredential = (credentialId: string) =>
  callVelvetSdk(() => sdkRevoke({ path: { credentialId }, throwOnError: true }));

/** Signs every player of the account out; answers how many were revoked. */
export const revokeAllDeviceCredentials = async () =>
  (await callVelvetSdk(() => sdkRevokeAll({ throwOnError: true }))).revoked;

/** A one-time pairing code; shown once, it expires after 15 minutes. */
export const createDevicePairingCode = () =>
  callVelvetSdk(() => sdkCreatePairingCode({ throwOnError: true }));

/** Approves the six-digit QuickConnect code a player shows, for the signed-in account. */
export const approveQuickConnect = (code: string) =>
  callVelvetSdk(() => sdkApproveQuickConnect({ body: { code }, throwOnError: true }));

/** Every account's media players, for administrators. */
export const listAllDeviceCredentials = async (signal?: AbortSignal) =>
  (
    await callVelvetSdk(() =>
      sdkListAll({ signal: compatibleVelvetSignal(signal), throwOnError: true })
    )
  ).items;

export const adminRevokeDeviceCredential = (credentialId: string) =>
  callVelvetSdk(() => sdkAdminRevoke({ path: { credentialId }, throwOnError: true }));
