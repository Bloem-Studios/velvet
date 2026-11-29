import React from 'react';

/** Holds the Continue Watching hero geometry while its chunk or data is still expected. */
const HomepageContinueWatchingSkeleton: React.FC = () => (
  <div
    aria-hidden="true"
    data-testid="continue-watching-skeleton"
    className="relative mb-6 w-full overflow-hidden rounded-xl bg-noir-900"
  >
    <div className="aspect-[21/9] sm:aspect-[3/1] lg:aspect-[4/1] motion-allowed:animate-pulse">
      <div className="flex h-full flex-col justify-end gap-3 p-4 sm:p-6 lg:p-8">
        <div className="h-3 w-28 rounded bg-noir-800" />
        <div className="h-6 w-2/3 max-w-md rounded bg-noir-800" />
        <div className="h-11 w-48 rounded-lg bg-noir-800" />
      </div>
    </div>
  </div>
);

export default HomepageContinueWatchingSkeleton;
