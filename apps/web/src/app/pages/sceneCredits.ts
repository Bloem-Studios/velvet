import type { SceneCredit } from '../../platform/velvet/generated';

/** The plain Director field shows only when no director credit already names one. */
export const showsDirectorField = (
  director: string | null | undefined,
  credits: ReadonlyArray<SceneCredit> | null | undefined
): boolean => Boolean(director) && !credits?.some((credit) => credit.role === 'director');
