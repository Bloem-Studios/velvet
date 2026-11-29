import { queryOptions } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import type {
  ClientDeviceClass,
  ClientPolicyPatch,
  ClientPolicyScope,
} from '../policy/clientPolicy';
import { defineAdminMutation } from './adminMutation';
import {
  listClientPolicyScopes,
  previewClientPolicy,
  updateClientPolicyScope,
} from './clientPolicyApi';

export const clientPolicyScopesQuery = () =>
  queryOptions({
    queryKey: queryKeys.clientPolicyScopes(),
    queryFn: listClientPolicyScopes,
  });

/** The effective policy an ordinary user on this device class receives. */
export const clientPolicyPreviewQuery = (deviceClass: ClientDeviceClass) =>
  queryOptions({
    queryKey: queryKeys.clientPolicyPreview(deviceClass),
    queryFn: () => previewClientPolicy({ roles: ['user'], deviceClass }),
  });

export const updateClientPolicyScopeMutation = defineAdminMutation({
  mutationFn: ({
    kind,
    id,
    policy,
    expectedRevision,
  }: {
    kind: ClientPolicyScope['kind'];
    id: string;
    policy: ClientPolicyPatch;
    expectedRevision: number;
  }) => updateClientPolicyScope(kind, id, policy, expectedRevision),
  // Scopes carry the new revision and every preview may change.
  onSuccess: (client) => client.invalidateQueries({ queryKey: queryKeys.clientPolicyRoot() }),
});
