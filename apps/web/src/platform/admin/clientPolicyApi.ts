import {
  listClientPolicyScopes as sdkListClientPolicyScopes,
  previewEffectiveClientPolicy as sdkPreviewEffectiveClientPolicy,
  updateClientPolicyScope as sdkUpdateClientPolicyScope,
  type ClientPolicyPreviewRequest,
} from '../velvet/generated';
import { callVelvetSdk } from '../velvet/sdkTransport';
import {
  parseEffectiveClientPolicy,
  type ClientPolicyPatch,
  type ClientPolicyScope,
  type EffectiveClientPolicy,
} from '../policy/clientPolicy';

export const listClientPolicyScopes = async (): Promise<ClientPolicyScope[]> =>
  (await callVelvetSdk(() => sdkListClientPolicyScopes({ throwOnError: true }))).items;

export const updateClientPolicyScope = async (
  kind: ClientPolicyScope['kind'],
  id: string,
  policy: ClientPolicyPatch,
  expectedRevision: number
): Promise<ClientPolicyScope> =>
  callVelvetSdk(() =>
    sdkUpdateClientPolicyScope({
      path: { scopeKind: kind, scopeId: id },
      body: { expectedRevision, policy },
      throwOnError: true,
    })
  );

export const previewClientPolicy = async (
  input: ClientPolicyPreviewRequest
): Promise<EffectiveClientPolicy> =>
  parseEffectiveClientPolicy(
    await callVelvetSdk(() => sdkPreviewEffectiveClientPolicy({ body: input, throwOnError: true }))
  );
