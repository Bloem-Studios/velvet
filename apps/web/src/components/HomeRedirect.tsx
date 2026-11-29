import { useEffect } from 'react';
import { useNavigate } from '@tanstack/react-router';

// Keep navigation independent of location updates while the rejected page unmounts.
const HomeRedirect = () => {
  const navigate = useNavigate();
  useEffect(() => {
    void navigate({ to: '/', replace: true });
  }, [navigate]);
  return null;
};

export default HomeRedirect;
