import React from 'react';
import { t } from '@lingui/core/macro';
import { setDiscreetMode, useDiscreetMode } from '../../modules/discreet/discreetMode';
import { SettingsSwitchRow } from './SettingsControls';

/** The per-device discreet mode switch, saved in this browser only. */
const DiscreetModeSettings: React.FC = () => {
  const enabled = useDiscreetMode();
  return (
    <SettingsSwitchRow
      label={t`Discreet mode`}
      description={
        <>
          <p>
            {t`Covers Velvet with a plain screen and pauses video when you switch tabs or apps, and keeps the tab title neutral. Saved on this device only.`}
          </p>
          <p>
            {t`Browsers can't block screenshots or screen recording. For that, use the Velvet app for Android or Apple devices.`}
          </p>
        </>
      }
      checked={enabled}
      onChange={setDiscreetMode}
    />
  );
};

export default DiscreetModeSettings;
