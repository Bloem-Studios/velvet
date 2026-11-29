import React from 'react';
import { t } from '@lingui/core/macro';
import { useQuery } from '@tanstack/react-query';

import {
  authorizationAuditQuery,
  componentHealthQuery,
  pluginRetirementQuery,
} from '../../../platform/admin/operationsHealthQueries';
import type {
  ComponentHealthItem,
  LegacyPluginRetirementBehavior,
} from '../../../platform/velvet/generated';

const componentName = (name: ComponentHealthItem['name']): string => {
  switch (name) {
    case 'liveness':
      return t`Server process`;
    case 'database':
      return t`Database`;
    case 'catalog':
      return t`Catalog`;
    case 'scanner':
      return t`Scanner`;
    case 'media_runtime':
      return t`Media runtime`;
    case 'accelerators':
      return t`Hardware accelerators`;
    case 'stash_adapter':
      return t`Stash migration adapter`;
    case 'outbound_metadata':
      return t`Outbound metadata`;
  }
};

const componentStatus = (status: ComponentHealthItem['status']): string => {
  switch (status) {
    case 'ready':
      return t`Ready`;
    case 'unavailable':
      return t`Unavailable`;
    case 'not_configured':
      return t`Not configured`;
    case 'disabled':
      return t`Disabled`;
  }
};

const retirementDisposition = (
  disposition: LegacyPluginRetirementBehavior['disposition']
): string => {
  switch (disposition) {
    case 'native':
      return t`Native Velvet workflow`;
    case 'extension':
      return t`Permissioned extension`;
    case 'retired':
      return t`Retired mechanism`;
  }
};

const OperationsHealthAdmin: React.FC = () => {
  const health = useQuery(componentHealthQuery());
  const audit = useQuery(authorizationAuditQuery());
  const pluginRetirement = useQuery(pluginRetirementQuery());

  return (
    <section id="operations-health" className="mt-10 border-t border-noir-700 pt-8">
      <h2 className="text-lg font-semibold text-pearl-50">{t`Operations health and audit`}</h2>
      <p className="mt-1 max-w-3xl text-sm text-pearl-500">
        {t`Review the live component state and the newest redacted authorization outcomes. Raw subjects, credentials, and media paths are never shown.`}
      </p>

      {health.isPending ? (
        <p role="status" className="mt-5 text-sm text-pearl-500">{t`Loading component health…`}</p>
      ) : null}
      {health.isError ? (
        <div role="alert" className="mt-5 text-sm text-crimson-300">
          {t`Component health could not be loaded.`}{' '}
          <button
            type="button"
            className="underline"
            onClick={() => void health.refetch()}
          >{t`Try again`}</button>
        </div>
      ) : null}
      {health.data ? (
        <div className="mt-5 overflow-hidden rounded-md border border-noir-700">
          {health.data.components.map((component) => (
            <div
              key={component.name}
              className="flex min-h-[44px] items-center justify-between gap-4 border-b border-noir-700 px-3 text-sm last:border-0"
            >
              <span className="text-pearl-200">{componentName(component.name)}</span>
              <span
                className={component.status === 'ready' ? 'text-emerald-300' : 'text-amber-300'}
              >
                {componentStatus(component.status)}
                {component.required ? ` · ${t`required`}` : ''}
              </span>
            </div>
          ))}
        </div>
      ) : null}

      <h3 className="mt-6 text-sm font-medium text-pearl-100">{t`Recent authorization outcomes`}</h3>
      {audit.isPending ? (
        <p role="status" className="mt-3 text-sm text-pearl-500">{t`Loading audit events…`}</p>
      ) : null}
      {audit.isError ? (
        <div role="alert" className="mt-3 text-sm text-crimson-300">
          {t`Authorization events could not be loaded.`}{' '}
          <button
            type="button"
            className="underline"
            onClick={() => void audit.refetch()}
          >{t`Try again`}</button>
        </div>
      ) : null}
      {audit.data?.length === 0 ? (
        <p className="mt-3 text-sm text-pearl-500">{t`No authorization events have been recorded yet.`}</p>
      ) : null}
      {audit.data?.length ? (
        <div className="mt-3 max-h-72 overflow-auto rounded-md border border-noir-700">
          {audit.data.map((event) => (
            <div
              key={event.id}
              className="border-b border-noir-700 px-3 py-2 text-xs last:border-0"
            >
              <p className="text-pearl-200">
                {event.action} · {event.outcome}
              </p>
              <p className="mt-1 font-mono text-pearl-500">{event.requestId}</p>
            </div>
          ))}
        </div>
      ) : null}

      <h3 className="mt-6 text-sm font-medium text-pearl-100">{t`Retired Stash workflows`}</h3>
      <p className="mt-2 text-sm text-pearl-500">
        {t`Velvet does not execute installed Stash plugins. Every observed behavior has a native, permissioned-extension, or explicitly retired replacement.`}
      </p>
      {pluginRetirement.isPending ? (
        <p
          role="status"
          className="mt-3 text-sm text-pearl-500"
        >{t`Loading replacement report…`}</p>
      ) : null}
      {pluginRetirement.isError ? (
        <div role="alert" className="mt-3 text-sm text-crimson-300">
          {t`The replacement report could not be loaded.`}{' '}
          <button
            type="button"
            className="underline"
            onClick={() => void pluginRetirement.refetch()}
          >{t`Try again`}</button>
        </div>
      ) : null}
      {pluginRetirement.data ? (
        <div className="mt-3 max-h-80 overflow-auto rounded-md border border-noir-700">
          {pluginRetirement.data.behaviors.map((behavior) => (
            <div key={behavior.id} className="border-b border-noir-700 px-3 py-3 last:border-0">
              <p className="text-sm text-pearl-200">
                {behavior.label} · {retirementDisposition(behavior.disposition)}
              </p>
              <p className="mt-1 text-xs text-pearl-500">{behavior.replacement}</p>
            </div>
          ))}
        </div>
      ) : null}

      <div className="mt-6 rounded-md border border-noir-700 bg-noir-850 p-4">
        <h3 className="text-sm font-medium text-pearl-100">{t`Backups and restore`}</h3>
        <p className="mt-2 text-sm text-pearl-400">
          {t`Backups are stored under /data/backups. Restore remains a maintenance-mode operator action so a live process cannot partially replace the catalog.`}
        </p>
      </div>
    </section>
  );
};

export default OperationsHealthAdmin;
