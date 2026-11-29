import { migrateVisualSettingsToCore } from '../../utils/visualSettings';

export const migrateSettingsForAuthenticatedUser = async (): Promise<boolean> =>
  migrateVisualSettingsToCore();
