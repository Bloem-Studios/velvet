import {
  editExcludedEntities,
  getVisualSettingsForAccount,
  getVisualSettingsSync,
  loadVisualSettings,
  loadVisualSettingsState,
  saveVisualSettings,
  type ExcludedEntitiesEdit,
  type VisualSettings,
  type VisualSettingsState,
  type VisualSettingsWrite,
} from '../../utils/visualSettings';

export type { ExcludedEntitiesEdit, VisualSettingsState, VisualSettingsWrite };

export const getInitialVisualSettings = (): VisualSettings => getVisualSettingsSync();

/** What to show for an account (its subject) before its load answers. */
export const getInitialVisualSettingsFor = (subject: string | null): VisualSettings =>
  getVisualSettingsForAccount(subject);

/** Null when nothing usable loaded; keep what is shown. */
export const loadPersistedVisualSettings = async (
  options: { signal?: AbortSignal } = {}
): Promise<VisualSettings | null> => loadVisualSettings(options);

/** The confirmed settings and the journal's changes, kept apart; null keeps what is shown. */
export const loadPersistedVisualSettingsState = (
  options: { signal?: AbortSignal } = {}
): Promise<VisualSettingsState | null> => loadVisualSettingsState(options);

export const savePersistedVisualSettings = async (
  settings: Partial<VisualSettings>
): Promise<VisualSettingsWrite> => saveVisualSettings(settings);

/** Adds or removes one excluded entity, over the list the account holds when written. */
export const editPersistedExcludedEntities = (
  edit: ExcludedEntitiesEdit
): Promise<VisualSettingsWrite> => editExcludedEntities(edit);
