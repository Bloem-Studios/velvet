import React from 'react';
import { useQueryErrorResetBoundary } from '@tanstack/react-query';
import { Link, useRouter, type ErrorComponentProps } from '@tanstack/react-router';
import { t } from '@lingui/core/macro';
import LoadErrorState from './LoadErrorState';

/**
 * The router's default error component. It replaces only the failed page, so the app shell's
 * navigation and the persistent mini player stay in place around it.
 */
export const RouteErrorState: React.FC<ErrorComponentProps> = ({ error, reset }) => {
  const router = useRouter();
  const { reset: resetQueryErrors } = useQueryErrorResetBoundary();

  React.useEffect(() => {
    console.error('Route error:', error);
  }, [error]);

  const retry = () => {
    resetQueryErrors();
    reset();
    void router.invalidate();
  };

  return (
    <div className="mx-auto w-full max-w-xl px-4">
      <LoadErrorState
        title={t`We couldn't open this page`}
        description={t`Something went wrong on this page. Try again, or choose another page.`}
        retryLabel={t`Retry`}
        onRetry={retry}
      />
    </div>
  );
};

/** Shown for an address that matches no page, inside the app shell. */
export const RouteNotFound: React.FC = () => (
  <div className="mx-auto flex w-full max-w-xl flex-col items-center gap-4 px-4 py-12 text-center">
    <h1 className="text-lg font-semibold text-pearl-50">{t`Page not found`}</h1>
    <p className="text-sm text-pearl-400">{t`This address doesn't match a page in Velvet.`}</p>
    <Link
      to="/"
      className="rounded-lg bg-noir-800 px-4 py-2 text-sm font-medium text-pearl-100 transition-colors duration-150 hover:bg-noir-700"
    >
      {t`Back to home`}
    </Link>
  </div>
);
