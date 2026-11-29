import React, { useEffect, useRef } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { t } from '@lingui/core/macro';

const Callback: React.FC = () => {
  const navigate = useNavigate();
  const navigated = useRef(false);

  useEffect(() => {
    // The backend handles the OIDC callback, but if we end up here,
    // it means the process completed successfully, so redirect to home
    if (navigated.current) return;
    navigated.current = true;
    void navigate({ to: '/', replace: true });
  }, [navigate]);

  return (
    <div className="min-h-screen bg-noir-900 flex items-center justify-center">
      <div role="status" className="text-pearl-100 text-center">
        <div
          aria-hidden="true"
          className="animate-spin rounded-full h-12 w-12 border-b-2 border-pearl-100 mb-4 mx-auto"
        ></div>
        <p>{t`Completing sign in...`}</p>
      </div>
    </div>
  );
};

export default Callback;
