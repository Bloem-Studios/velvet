import React, { useState } from 'react';
import { useHaptics } from '../../../app/context/HapticProvider';
import { t } from '@lingui/core/macro';

type PendingDevice = 'handy' | 'lovense' | null;

const HANDY_DEVICE_NAME = 'Handy';
const LOVENSE_DEVICE_NAME = 'Lovense';

const inputClass =
  'bg-noir-900 border border-noir-700 rounded-lg px-3 py-2 text-pearl-100 text-sm placeholder:text-pearl-500 w-full min-w-0 focus:outline-none focus:border-crimson-600 transition-colors duration-150';
const buttonClass =
  'bg-crimson-600 hover:bg-crimson-500 disabled:bg-noir-700 disabled:text-pearl-500 text-pearl-50 px-4 py-2 rounded-lg text-sm transition-colors duration-150 disabled:cursor-not-allowed whitespace-nowrap';

const getStatusTone = (state: string) => {
  if (state === 'connected') return 'bg-emerald-400';
  if (state === 'connecting') return 'bg-amber-400';
  if (state === 'error') return 'bg-crimson-400';
  return 'bg-pearl-600';
};

const getStatusLabel = (state: string) => {
  switch (state) {
    case 'connected':
      return t`Connected`;
    case 'connecting':
      return t`Connecting...`;
    case 'error':
      return t`Connection failed`;
    default:
      return t`Disconnected`;
  }
};

const HapticSettings: React.FC = () => {
  const { state, connectHandy, connectLovense, disconnectAll } = useHaptics();
  const [handyKey, setHandyKey] = useState('');
  const [lovenseDomain, setLovenseDomain] = useState('');
  const [lovensePort, setLovensePort] = useState('34568');
  const [pendingDevice, setPendingDevice] = useState<PendingDevice>(null);
  const [message, setMessage] = useState('');

  const anyConnected = state.handy.connected || state.lovense.connected;
  const handyState = pendingDevice === 'handy' ? 'connecting' : state.handy.state;
  const lovenseState = pendingDevice === 'lovense' ? 'connecting' : state.lovense.state;

  const handleHandyConnect = async () => {
    const key = handyKey.trim();
    if (!key || pendingDevice) return;

    setPendingDevice('handy');
    setMessage('');
    const connected = await connectHandy(key);
    setPendingDevice(null);
    setMessage(
      connected
        ? t`${HANDY_DEVICE_NAME} connected.`
        : t`Couldn’t connect ${HANDY_DEVICE_NAME}. Check the connection key and try again.`
    );
  };

  const handleLovenseConnect = async () => {
    const domain = lovenseDomain.trim();
    const httpsPort = lovensePort.trim();
    if (!domain || !httpsPort || pendingDevice) return;

    setPendingDevice('lovense');
    setMessage('');
    const connected = await connectLovense({
      domain,
      httpsPort,
      platform: 'velvet',
    });
    setPendingDevice(null);
    setMessage(
      connected
        ? t`${LOVENSE_DEVICE_NAME} connected.`
        : t`Couldn’t connect ${LOVENSE_DEVICE_NAME}. Check the local app address and try again.`
    );
  };

  const handleDisconnectAll = () => {
    disconnectAll();
    setMessage(t`Devices disconnected.`);
  };

  return (
    <section className="space-y-2">
      <div className="flex items-center justify-between gap-3 px-1">
        <h3 className="text-sm font-medium text-pearl-300">{t`Haptic devices`}</h3>
        {anyConnected && (
          <button
            type="button"
            onClick={handleDisconnectAll}
            className="text-xs text-pearl-400 hover:text-pearl-100 transition-colors duration-150"
          >
            {t`Disconnect all`}
          </button>
        )}
      </div>

      <div className="bg-noir-850 border border-noir-700 rounded-lg p-4 space-y-4">
        <DeviceStatusRow
          name={HANDY_DEVICE_NAME}
          state={handyState}
          detail={state.handy.deviceInfo?.hardwareModel}
        />
        <div className="flex items-center gap-2">
          <input
            type="text"
            value={handyKey}
            onChange={(event) => setHandyKey(event.target.value)}
            placeholder={t`Enter connection key`}
            aria-label={t`${HANDY_DEVICE_NAME} connection key`}
            className={inputClass}
            autoComplete="off"
          />

          <button
            type="button"
            disabled={!handyKey.trim() || pendingDevice !== null}
            onClick={() => void handleHandyConnect()}
            className={buttonClass}
          >
            {pendingDevice === 'handy' ? t`Connecting...` : t`Connect`}
          </button>
        </div>

        <div className="border-t border-noir-700" />

        <DeviceStatusRow name={LOVENSE_DEVICE_NAME} state={lovenseState} />
        <input
          type="text"
          value={lovenseDomain}
          onChange={(event) => setLovenseDomain(event.target.value)}
          placeholder="192-168-1-x.lovense.club"
          aria-label={t`${LOVENSE_DEVICE_NAME} local address`}
          className={inputClass}
          autoComplete="off"
        />

        <div className="flex items-center gap-2">
          <input
            type="text"
            value={lovensePort}
            onChange={(event) => setLovensePort(event.target.value)}
            placeholder="34568"
            aria-label={t`${LOVENSE_DEVICE_NAME} HTTPS port`}
            className={inputClass}
            autoComplete="off"
          />
          <button
            type="button"
            disabled={!lovenseDomain.trim() || !lovensePort.trim() || pendingDevice !== null}
            onClick={() => void handleLovenseConnect()}
            className={buttonClass}
          >
            {pendingDevice === 'lovense' ? t`Connecting...` : t`Connect`}
          </button>
        </div>

        {state.lovense.toys.length > 0 && (
          <div className="rounded-lg border border-noir-700 bg-noir-900/70 p-3">
            <p className="text-xs font-medium text-pearl-300">{t`${LOVENSE_DEVICE_NAME} toys`}</p>
            <ul className="mt-2 space-y-1 text-xs text-pearl-500">
              {state.lovense.toys.map((toy) => (
                <li key={toy.id} className="flex justify-between gap-3">
                  <span className="truncate">{toy.name}</span>
                  <span className="text-pearl-500">{toy.type}</span>
                </li>
              ))}
            </ul>
          </div>
        )}

        {message && (
          <p className="text-xs text-pearl-400" role="status" aria-live="polite">
            {message}
          </p>
        )}

        <p className="text-pearl-500 text-xs">
          {t`Connect your ${HANDY_DEVICE_NAME} or ${LOVENSE_DEVICE_NAME} device to sync funscripts automatically during playback.`}
        </p>
      </div>
    </section>
  );
};

const DeviceStatusRow: React.FC<{
  name: string;
  state: string;
  detail?: string;
}> = ({ name, state, detail }) => (
  <div className="space-y-2">
    <p className="text-xs text-pearl-500">{name}</p>
    <div className="flex items-center gap-2">
      <span className={`inline-block h-2 w-2 rounded-full flex-shrink-0 ${getStatusTone(state)}`} />
      <span className="text-xs text-pearl-500">{getStatusLabel(state)}</span>
      {detail && <span className="text-xs text-pearl-500 truncate">{detail}</span>}
    </div>
  </div>
);

export default HapticSettings;
