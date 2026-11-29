import React, { useEffect, useRef } from 'react';
import { useLocation, useNavigate } from '@tanstack/react-router';
import { useSessionAuth } from '../app/context/SessionAuthProvider';
import { configService } from '../config/runtime';
import { hasAdminAccess } from '../platform/admin/access';
import HomeRedirect from './HomeRedirect';
import { t } from '@lingui/core/macro';

interface PrivateRouteProps {
  children: React.ReactNode;
  requireAdmin?: boolean;
}

const LoginRedirect: React.FC<{ returnTo: string }> = ({ returnTo }) => {
  const navigate = useNavigate();
  const originalDestination = useRef(returnTo);
  useEffect(() => {
    void navigate({ to: '/login', search: { returnTo: originalDestination.current } });
  }, [navigate]);
  return null;
};

const PrivateRoute: React.FC<PrivateRouteProps> = ({ children, requireAdmin = false }) => {
  const { user, isAuthenticated, isLoading } = useSessionAuth();
  const location = useLocation();

  // Check if auth is disabled in frontend
  const authDisabled = configService.getConfigSync().VITE_DISABLE_AUTH === 'true';

  // If auth is disabled, always allow access
  if (authDisabled) {
    return <>{children}</>;
  }

  if (isLoading) {
    return (
      <div role="status" className="flex flex-col items-center justify-center gap-3 min-h-screen">
        <div
          aria-hidden="true"
          className="animate-spin rounded-full h-12 w-12 border-b-2 border-pearl-50"
        ></div>
        {/* Reduced motion freezes the spinner, so the status text becomes visible instead. */}
        <span className="sr-only motion-reduced:not-sr-only text-sm text-pearl-400">
          {t`Loading…`}
        </span>
      </div>
    );
  }

  const returnTo = `${location.pathname}${location.searchStr || ''}`;

  if (!isAuthenticated) return <LoginRedirect returnTo={returnTo} />;
  if (requireAdmin && !hasAdminAccess(user)) return <HomeRedirect />;
  return <>{children}</>;
};

export default PrivateRoute;
