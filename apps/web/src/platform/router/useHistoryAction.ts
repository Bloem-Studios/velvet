import { useEffect, useState } from 'react';
import { useRouter } from '@tanstack/react-router';

export type HistoryAction = 'POP' | 'PUSH' | 'REPLACE';

export const useHistoryAction = (): HistoryAction => {
  const router = useRouter();
  const [action, setAction] = useState<HistoryAction>('POP');

  useEffect(() => {
    return router.history.subscribe(({ action: nextAction }) => {
      setAction(
        nextAction.type === 'PUSH' ? 'PUSH' : nextAction.type === 'REPLACE' ? 'REPLACE' : 'POP'
      );
    });
  }, [router]);

  return action;
};
