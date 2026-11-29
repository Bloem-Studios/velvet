import type { TimedActionAxis } from '../../../platform/velvet/generated';
import type {
  TimedActionDriver,
  TimedActionDriverCapabilities,
  TimedActionDriverContext,
  TimedActionMove,
} from '../timedActionPlugin';

// Buttplug protocol v3 over WebSocket to Intiface Central.
export const INTIFACE_DEFAULT_ADDRESS = 'ws://127.0.0.1:12345';
const SCAN_WAIT_MS = 5_000;
// Stroke speed (position units per second) that maps to full vibration.
const FULL_VIBRATION_SPEED = 400;

interface ButtplugFeature {
  ActuatorType?: string;
  StepCount?: number;
}

interface ButtplugDevice {
  DeviceIndex: number;
  DeviceName?: string;
  DeviceMessages?: {
    LinearCmd?: ButtplugFeature[];
    ScalarCmd?: ButtplugFeature[];
  };
}

type ButtplugMessage = Record<string, Record<string, unknown> & { Id?: number }>;

export interface SocketLike {
  readyState: number;
  send(data: string): void;
  close(): void;
  onopen: ((event: Event) => void) | null;
  onclose: ((event: CloseEvent) => void) | null;
  onerror: ((event: Event) => void) | null;
  onmessage: ((event: MessageEvent) => void) | null;
}

export const intifaceAddress = (value: string | undefined): string => {
  const address = (value ?? '').trim() || INTIFACE_DEFAULT_ADDRESS;
  const parsed = new URL(address);
  if (parsed.protocol !== 'ws:' && parsed.protocol !== 'wss:') {
    throw new Error('The Intiface address must start with ws:// or wss://.');
  }
  return address;
};

export class IntifaceDriver implements TimedActionDriver {
  readonly id = 'app.velvet.interactive.intiface';
  private socket: SocketLike | null = null;
  private nextId = 1;
  private readonly pending = new Map<
    number,
    { resolve: (message: ButtplugMessage) => void; reject: (error: Error) => void }
  >();
  private devices = new Map<number, ButtplugDevice>();
  private lastStroke = new Map<TimedActionAxis, number>();
  private ping: ReturnType<typeof setInterval> | null = null;
  private broken: Error | null = null;
  private readonly address: string;
  private readonly openSocket: (address: string) => SocketLike;

  constructor(
    context: TimedActionDriverContext,
    openSocket: (address: string) => SocketLike = (address) => new WebSocket(address)
  ) {
    this.address = (context.settings.address ?? '').trim();
    this.openSocket = openSocket;
  }

  capabilities(): TimedActionDriverCapabilities {
    const axes = new Set<TimedActionAxis>();
    for (const device of this.devices.values()) {
      if (device.DeviceMessages?.LinearCmd?.length) axes.add('stroke');
      if (this.vibrators(device).length) {
        axes.add('vibrate');
        axes.add('stroke');
      }
    }
    return {
      axes,
      minimumPosition: 0,
      maximumPosition: 100,
      maximumPositionChangePerSecond: 500,
      rateScaling: true,
      timedMoves: true,
    };
  }

  async connect(signal: AbortSignal): Promise<void> {
    const socket = this.openSocket(intifaceAddress(this.address));
    this.socket = socket;
    await new Promise<void>((resolve, reject) => {
      const onAbort = () => reject(new DOMException('Connection canceled.', 'AbortError'));
      signal.addEventListener('abort', onAbort, { once: true });
      socket.onopen = () => {
        signal.removeEventListener('abort', onAbort);
        resolve();
      };
      socket.onerror = () => reject(new Error('Intiface Central is not reachable.'));
    });
    socket.onmessage = (event) => this.receive(String(event.data));
    socket.onclose = () => this.fail(new Error('Intiface Central closed the connection.'));
    socket.onerror = () => this.fail(new Error('The Intiface connection failed.'));
    const info = await this.call('RequestServerInfo', { ClientName: 'Velvet', MessageVersion: 3 });
    const maxPing = Number(info.ServerInfo?.MaxPingTime ?? 0);
    if (maxPing > 0) {
      this.ping = setInterval(() => void this.call('Ping', {}).catch(() => undefined), maxPing / 2);
    }
    await this.refreshDevices();
    if (this.devices.size === 0) {
      await this.call('StartScanning', {});
      await new Promise((resolve) => setTimeout(resolve, SCAN_WAIT_MS));
      await this.call('StopScanning', {}).catch(() => undefined);
      await this.refreshDevices();
    }
    if (signal.aborted) throw new DOMException('Connection canceled.', 'AbortError');
    if (this.capabilities().axes.size === 0)
      throw new Error('No supported device is connected to Intiface.');
  }

  async send(
    axis: TimedActionAxis,
    position: number,
    signal: AbortSignal,
    move?: TimedActionMove
  ): Promise<void> {
    if (signal.aborted) throw new DOMException('Command canceled.', 'AbortError');
    const durationMs = Math.max(1, Math.round(move?.durationMs ?? 100));
    const previous = this.lastStroke.get(axis) ?? position;
    this.lastStroke.set(axis, position);
    const commands: Promise<ButtplugMessage>[] = [];
    for (const device of this.devices.values()) {
      const linear = device.DeviceMessages?.LinearCmd ?? [];
      if (axis === 'stroke' && linear.length) {
        commands.push(
          this.call('LinearCmd', {
            DeviceIndex: device.DeviceIndex,
            Vectors: linear.map((_, Index) => ({
              Index,
              Duration: durationMs,
              Position: position / 100,
            })),
          })
        );
        continue;
      }
      const vibrators = this.vibrators(device);
      if (!vibrators.length || (axis !== 'vibrate' && axis !== 'stroke')) continue;
      const scalar =
        axis === 'vibrate'
          ? position / 100
          : Math.min(1, (Math.abs(position - previous) * 1000) / durationMs / FULL_VIBRATION_SPEED);
      commands.push(
        this.call('ScalarCmd', {
          DeviceIndex: device.DeviceIndex,
          Scalars: vibrators.map((Index) => ({ Index, Scalar: scalar, ActuatorType: 'Vibrate' })),
        })
      );
    }
    await Promise.all(commands);
  }

  async stop(): Promise<void> {
    this.lastStroke.clear();
    if (!this.socket || this.broken) return;
    await this.call('StopAllDevices', {});
  }

  async disconnect(): Promise<void> {
    if (this.ping) clearInterval(this.ping);
    this.ping = null;
    const socket = this.socket;
    this.socket = null;
    if (socket) {
      socket.onclose = null;
      socket.close();
    }
    this.fail(new Error('Disconnected.'));
    this.broken = null;
  }

  private vibrators(device: ButtplugDevice): number[] {
    return (device.DeviceMessages?.ScalarCmd ?? [])
      .map((feature, index) => (feature.ActuatorType === 'Vibrate' ? index : -1))
      .filter((index) => index >= 0);
  }

  private async refreshDevices(): Promise<void> {
    const list = await this.call('RequestDeviceList', {});
    const devices = (list.DeviceList?.Devices as ButtplugDevice[] | undefined) ?? [];
    this.devices = new Map(devices.map((device) => [device.DeviceIndex, device]));
  }

  private call(type: string, fields: Record<string, unknown>): Promise<ButtplugMessage> {
    if (this.broken) return Promise.reject(this.broken);
    const socket = this.socket;
    if (!socket || socket.readyState !== 1) {
      return Promise.reject(new Error('Intiface is not connected.'));
    }
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      socket.send(JSON.stringify([{ [type]: { Id: id, ...fields } }]));
    });
  }

  private receive(data: string): void {
    let messages: ButtplugMessage[];
    try {
      messages = JSON.parse(data) as ButtplugMessage[];
    } catch {
      return;
    }
    if (!Array.isArray(messages)) return;
    for (const message of messages) {
      const [type, body] = Object.entries(message)[0] ?? [];
      if (!type || !body) continue;
      if (type === 'DeviceAdded') {
        const device = body as unknown as ButtplugDevice;
        this.devices.set(device.DeviceIndex, device);
      } else if (type === 'DeviceRemoved') {
        this.devices.delete(Number(body.DeviceIndex));
      }
      const waiter = typeof body.Id === 'number' ? this.pending.get(body.Id) : undefined;
      if (!waiter) continue;
      this.pending.delete(body.Id as number);
      if (type === 'Error') waiter.reject(new Error('Intiface rejected a command.'));
      else waiter.resolve(message);
    }
  }

  private fail(error: Error): void {
    this.broken = error;
    for (const waiter of this.pending.values()) waiter.reject(error);
    this.pending.clear();
  }
}
