// Serialization-faithful, shared storage contract fixture. Production Redis uses Lua, not this map.
export function sessionBackend() {
  const records = new Map();
  const matches = (key, generation) => {
    const raw = records.get(key);
    if (generation === undefined) return raw === undefined;
    return raw !== undefined && (JSON.parse(raw)._sessionGeneration ?? null) === generation;
  };
  return {
    records,
    isConnected: true,
    get: async (key) => (records.has(key) ? JSON.parse(records.get(key)) : null),
    set: async (key, value) => {
      records.set(key, JSON.stringify(value));
      return true;
    },
    del: async (key) => {
      records.delete(key);
      return true;
    },
    touch: async (key) => records.has(key),
    setSessionIfGeneration: async (key, generation, value) => {
      if (!matches(key, generation)) return false;
      records.set(key, JSON.stringify(value));
      return true;
    },
    touchSessionIfGeneration: async (key, generation) => matches(key, generation),
  };
}
