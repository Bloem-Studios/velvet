import fs from 'fs';
import path from 'path';

const DEFAULT_HTTPS_KEY_PATH = './.certs/stash-local.key';
const DEFAULT_HTTPS_CERT_PATH = './.certs/stash-local.crt';

const resolvePath = (cwd, value) => (path.isAbsolute(value) ? value : path.resolve(cwd, value));

const parseHttpsPort = (rawPort) => {
  if (!rawPort) {
    return { port: null, error: 'HTTPS_PORT is not set' };
  }

  const port = Number(rawPort);
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    return {
      port: null,
      error: 'HTTPS_PORT must be a number between 1 and 65535',
    };
  }

  return { port, error: null };
};

export const resolveHttpsServerConfig = ({
  cwd = process.cwd(),
  env = process.env,
  readFileSync = fs.readFileSync,
} = {}) => {
  const { port, error } = parseHttpsPort(env.HTTPS_PORT);
  if (!port) {
    return { enabled: false, reason: error };
  }

  const keyPath = resolvePath(cwd, env.HTTPS_KEY_PATH || DEFAULT_HTTPS_KEY_PATH);
  const certPath = resolvePath(cwd, env.HTTPS_CERT_PATH || DEFAULT_HTTPS_CERT_PATH);

  try {
    return {
      enabled: true,
      port,
      keyPath,
      certPath,
      options: {
        key: readFileSync(keyPath, 'utf8'),
        cert: readFileSync(certPath, 'utf8'),
      },
    };
  } catch (error) {
    return {
      enabled: false,
      reason: `HTTPS certificate could not be loaded: ${error.message}`,
      keyPath,
      certPath,
    };
  }
};
