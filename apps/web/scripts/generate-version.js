#!/usr/bin/env node

/**
 * Generate version string in format YYYY.MM.DD.XXYY
 * Where XX is hour (00-23) and YY is minute (00-59) in UTC
 */

const now = new Date();

// Get UTC components
const year = now.getUTCFullYear();
const month = String(now.getUTCMonth() + 1).padStart(2, '0');
const day = String(now.getUTCDate()).padStart(2, '0');
const hour = String(now.getUTCHours()).padStart(2, '0');
const minute = String(now.getUTCMinutes()).padStart(2, '0');

// Generate version in format YYYY.MM.DD.XXYY
const version = `${year}.${month}.${day}.${hour}${minute}`;

// Generate Docker tag in format YYYY.MM.DD
const dockerTag = `${year}.${month}.${day}`;

// Output as JSON for easy parsing in scripts
if (process.argv.includes('--json')) {
  console.log(JSON.stringify({
    version,
    dockerTag,
    buildTime: now.toISOString()
  }));
} else if (process.argv.includes('--docker-tag')) {
  console.log(dockerTag);
} else {
  console.log(version);
}