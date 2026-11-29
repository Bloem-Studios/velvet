#!/usr/bin/env node
import { spawnSync } from 'node:child_process';
import {
  createArchitectureRegressionCommands,
  findMissingArchitecturePaths,
} from './architecture-regression-plan.js';

const includeDockerRuntime = process.env.RUN_DOCKER_RUNTIME === '1';
const skipDocker = process.env.SKIP_DOCKER === '1';
const commands = createArchitectureRegressionCommands({ includeDockerRuntime });

const missing = findMissingArchitecturePaths(process.cwd());
if (missing.length > 0) {
  console.error(`Architecture regression plan lists missing files:\n  ${missing.join('\n  ')}`);
  process.exit(1);
}

for (const { label, command, env = {} } of commands) {
  if (skipDocker && label.startsWith('Docker compose')) {
    console.log(`\\n[skip] ${label} (SKIP_DOCKER=1)`);
    continue;
  }

  console.log(`\\n[run] ${label}`);
  console.log(`$ ${Object.entries(env).map(([key, value]) => `${key}=${value} `).join('')}${command}`);

  const result = spawnSync(command, {
    cwd: process.cwd(),
    env: { ...process.env, ...env },
    shell: true,
    stdio: 'inherit',
  });

  if (result.status !== 0) {
    process.exit(result.status ?? 1);
  }
}
