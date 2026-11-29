import React from 'react';
import { t } from '@lingui/core/macro';

/** Keeps the compact profile and collection geometry stable while its identity loads. */
const EntityProfileLoading: React.FC<{ kind: 'performer' | 'studio' }> = ({ kind }) => (
  <article aria-busy="true" className="mx-auto min-h-full max-w-7xl px-4 py-6 sm:px-6 lg:px-8">
    <p role="status" className="sr-only">{t`Loading…`}</p>
    <div aria-hidden="true" className="motion-allowed:animate-pulse">
      <div className="flex h-11 items-center">
        <div className="h-4 w-36 rounded bg-noir-800" />
      </div>
      <div className="mt-2 rounded-lg border border-noir-700 bg-noir-900">
        <div
          className={`grid grid-cols-[84px_minmax(0,1fr)] gap-3 p-4 ${kind === 'performer' ? 'md:grid-cols-[144px_minmax(0,1fr)] md:gap-x-6 md:p-6' : 'md:grid-cols-[220px_minmax(0,1fr)] md:gap-5'}`}
        >
          <div
            className={`rounded-lg bg-noir-800 ${kind === 'performer' ? 'h-28 md:row-span-2 md:h-full md:min-h-48' : 'h-[84px] md:h-36'}`}
          />
          <div className="min-w-0 space-y-4 py-1">
            <div className="h-8 w-3/4 max-w-sm rounded bg-noir-800 md:h-10" />
            <div className="h-4 w-1/2 rounded bg-noir-800" />
            <div className="flex gap-2">
              <div className="h-11 w-20 rounded bg-noir-800" />
              <div className="h-11 w-20 rounded bg-noir-800" />
            </div>
          </div>
          {kind === 'performer' && (
            <div className="col-span-2 grid grid-cols-2 gap-x-6 gap-y-4 border-t border-noir-700 pt-4 md:col-span-1 md:col-start-2 md:border-0 md:pt-0 lg:grid-cols-4">
              {[0, 1, 2, 3].map((slot) => (
                <div key={slot} className="space-y-2">
                  <div className="h-3 w-16 rounded bg-noir-800" />
                  <div className="h-4 w-24 max-w-full rounded bg-noir-800" />
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
      <div className="mt-5 flex h-11 gap-6 border-b border-noir-700 px-3">
        {[0, 1, 2].map((slot) => (
          <div key={slot} className="my-3 h-4 w-20 rounded bg-noir-800" />
        ))}
      </div>
      <div className="mt-6 grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
        {[0, 1, 2, 3, 4].map((slot) => (
          <div key={slot} className="space-y-3">
            <div className="aspect-video rounded-lg bg-noir-850" />
            <div className="h-4 w-3/4 rounded bg-noir-800" />
            <div className="h-3 w-1/2 rounded bg-noir-800" />
          </div>
        ))}
      </div>
    </div>
  </article>
);

export default EntityProfileLoading;
