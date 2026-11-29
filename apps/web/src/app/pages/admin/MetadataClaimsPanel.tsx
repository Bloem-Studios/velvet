import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';

import AdminErrorNotice from './AdminErrorNotice';

import { useAdminMutation } from '../../../platform/admin/adminMutation';
import type { MetadataClaim } from '../../../platform/admin/metadataApi';
import {
  clearMetadataOverrideMutation,
  metadataComparisonQuery,
  setMetadataOverrideMutation,
} from '../../../platform/admin/metadataQueries';
import { formatShortDate } from '../../../utils/formatting';

interface MetadataClaimsPanelProps {
  libraryId: string;
  entityId: string;
}

const displayValue = (value: unknown): string =>
  typeof value === 'string' ? value : JSON.stringify(value);

/** Why a listed claim cannot resolve the field, or nothing when it can. */
const ClaimStatus: React.FC<{ claim: MetadataClaim }> = ({ claim }) => {
  if (claim.status === 'expired') {
    return (
      <span className="text-amber-300">
        Expired{' '}
        {claim.expiredAt && (
          <time dateTime={claim.expiredAt}>{formatShortDate(claim.expiredAt)}</time>
        )}
      </span>
    );
  }
  if (claim.status === 'no_provider') {
    return <span className="text-pearl-500">No provider in this library</span>;
  }
  return null;
};

const MetadataClaimsPanel: React.FC<MetadataClaimsPanelProps> = ({ libraryId, entityId }) => {
  const [field, setField] = useState('name');
  const [overrideValue, setOverrideValue] = useState('');
  const comparison = useQuery(metadataComparisonQuery(libraryId, entityId, field));
  useEffect(() => {
    setOverrideValue(
      comparison.data?.resolution?.source === 'user_override'
        ? displayValue(comparison.data.resolution.value)
        : ''
    );
  }, [comparison.data?.resolution?.source, comparison.data?.resolution?.value]);

  const setOverride = useAdminMutation(setMetadataOverrideMutation);
  const clearOverride = useAdminMutation(clearMetadataOverrideMutation);
  const error = comparison.error || setOverride.error || clearOverride.error;

  return (
    <div className="mt-5 border-t border-noir-700 pt-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div>
          <h4 className="text-xs font-medium text-pearl-300">Metadata evidence</h4>
          <p className="mt-1 text-xs text-pearl-500">
            Claims remain intact when an operator override is applied or cleared.
          </p>
        </div>
        <label className="text-xs font-medium text-pearl-400">
          Field
          <input
            aria-label="Metadata field"
            value={field}
            maxLength={80}
            onChange={(event) => setField(event.target.value.trimStart())}
            className="mt-1 min-h-[44px] rounded-md border border-noir-600 bg-noir-850 px-3 text-sm text-pearl-100"
          />
        </label>
      </div>

      {error ? (
        <div className="mt-3">
          <AdminErrorNotice
            summary="Metadata claims could not be loaded. Try again."
            detail={error.message}
          />
        </div>
      ) : comparison.isPending ? (
        <p role="status" className="mt-3 text-sm text-pearl-500">
          Loading metadata evidence…
        </p>
      ) : comparison.data ? (
        comparison.data.resolution || comparison.data.claims.length > 0 ? (
          <>
            {comparison.data.resolution ? (
              <div className="mt-4 rounded-md border border-noir-600 bg-noir-850 p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-sm font-medium text-pearl-100">
                    Resolved: {displayValue(comparison.data.resolution.value)}
                  </span>
                  <span className="text-xs text-pearl-500">
                    {comparison.data.resolution.source === 'user_override'
                      ? 'Operator override'
                      : `${comparison.data.resolution.providerKey} ${comparison.data.resolution.providerVersion}`}
                  </span>
                </div>
                <p className="mt-2 text-xs leading-5 text-pearl-400">
                  {comparison.data.resolution.reason}
                </p>
              </div>
            ) : (
              <p className="mt-4 text-sm text-pearl-500">No claim currently resolves this field.</p>
            )}
            <ul className="mt-3 divide-y divide-noir-700 border-y border-noir-700">
              {comparison.data.claims.map((claim) => (
                <li key={claim.id} className="grid gap-1 py-3 text-xs sm:grid-cols-[1fr_auto]">
                  <span
                    className={
                      claim.status === 'eligible'
                        ? 'text-sm text-pearl-200'
                        : 'text-sm text-pearl-400 line-through'
                    }
                  >
                    {displayValue(claim.value)}
                  </span>
                  <span className="text-pearl-500">
                    {claim.provider} {claim.providerVersion}
                  </span>
                  <span className="text-pearl-500">
                    confidence {Math.round(claim.confidence * 100)}% · authority {claim.authority}
                  </span>
                  <ClaimStatus claim={claim} />
                </li>
              ))}
            </ul>
            <div className="mt-4 flex flex-col gap-2 sm:flex-row">
              <input
                aria-label="Override value"
                value={overrideValue}
                onChange={(event) => setOverrideValue(event.target.value)}
                placeholder="Operator value"
                className="min-h-[44px] min-w-0 flex-1 rounded-md border border-noir-600 bg-noir-850 px-3 text-sm text-pearl-100"
              />
              <button
                type="button"
                onClick={() =>
                  setOverride.mutate({ libraryId, entityId, field, value: overrideValue })
                }
                disabled={!overrideValue || setOverride.isPending}
                className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-200 hover:bg-noir-800 disabled:opacity-50"
              >
                Apply override
              </button>
              {comparison.data.resolution?.source === 'user_override' && (
                <button
                  type="button"
                  onClick={() => clearOverride.mutate({ libraryId, entityId, field })}
                  disabled={clearOverride.isPending}
                  className="min-h-[44px] rounded-md px-4 text-sm text-crimson-300 hover:bg-noir-800 disabled:opacity-50"
                >
                  Clear override
                </button>
              )}
            </div>
          </>
        ) : (
          <p className="mt-4 text-sm text-pearl-500">No provider evidence for this field.</p>
        )
      ) : null}
    </div>
  );
};

export default MetadataClaimsPanel;
