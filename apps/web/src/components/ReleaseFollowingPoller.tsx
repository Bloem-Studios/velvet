import { useEffect } from 'react';
import { useSessionAuth } from '../app/context/SessionAuthProvider';
import { accountSubject } from '../platform/query/accountSubject';
import { checkBrowserReleaseFollowing } from '../modules/user-data/releaseFollowing';
export default function ReleaseFollowingPoller() {
  const { user } = useSessionAuth();
  const account = accountSubject(user);
  useEffect(() => {
    const check = () => {
      void checkBrowserReleaseFollowing().catch(() => undefined);
    };
    check();
    const interval = window.setInterval(check, 60_000);
    document.addEventListener('visibilitychange', check);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener('visibilitychange', check);
    };
  }, [account]);
  return null;
}
