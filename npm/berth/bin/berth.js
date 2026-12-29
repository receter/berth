#!/usr/bin/env node
// Runs the berth program for this machine. The program is a single binary
// that npm installs as one of this package's optional dependencies, picked
// by operating system and processor. Nothing runs at install time.
'use strict';

const { spawnSync } = require('node:child_process');

const name = `@receter/berth-${process.platform}-${process.arch}`;
const file = process.platform === 'win32' ? 'berth.exe' : 'berth';

let binary;
try {
  binary = require.resolve(`${name}/bin/${file}`);
} catch {
  console.error(
    `berth: the package ${name} is not installed.\n` +
      `Either Berth has no build for ${process.platform} on ${process.arch}, ` +
      'or npm was told to leave out optional dependencies.'
  );
  process.exit(1);
}

const result = spawnSync(binary, process.argv.slice(2), { stdio: 'inherit' });
if (result.error) {
  console.error(`berth: could not start ${binary}: ${result.error.message}`);
  process.exit(1);
}
if (result.signal) {
  // End the way the program ended, so that a shell sees Ctrl+C as Ctrl+C.
  process.kill(process.pid, result.signal);
}
process.exit(result.status ?? 1);
