export const SESSION_MODES = {
  GHOST: 'ghost',
  LOCAL: 'local',
  FOREVER: 'forever',
} as const;

export type SessionMode = (typeof SESSION_MODES)[keyof typeof SESSION_MODES];

export const getSessionMode = (): SessionMode => {
  return (localStorage.getItem('sessionMode') as SessionMode) || SESSION_MODES.LOCAL;
};

export const setSessionMode = (mode: SessionMode) => {
  localStorage.setItem('sessionMode', mode);
};
