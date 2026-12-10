import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const npmDir = path.resolve(__dirname, '..');
const wrapperPath = path.join(npmDir, 'bin', 'deja');
const pkgJsonPath = path.join(npmDir, 'package.json');

test('DEJA_BIN forwards argv, stdin, stdout, stderr, and exit code 0', () => {
  const script = `
    let stdin = '';
    process.stdin.setEncoding('utf8');
    process.stdin.on('data', (c) => { stdin += c; });
    process.stdin.on('end', () => {
      process.stdout.write(JSON.stringify({ argv: process.argv.slice(1), stdin }));
      process.stderr.write('stub-err\\n');
    });
  `;

  const res = spawnSync(process.execPath, [wrapperPath, '-e', script, 'search', '--json', 'hello'], {
    input: 'ping-stdin',
    encoding: 'utf8',
    env: { ...process.env, DEJA_BIN: process.execPath },
  });

  assert.equal(res.status, 0);
  const parsed = JSON.parse(res.stdout);
  assert.deepEqual(parsed.argv, ['search', '--json', 'hello']);
  assert.equal(parsed.stdin, 'ping-stdin');
  assert.match(res.stderr, /stub-err/);
});

test('DEJA_BIN propagates non-zero exit codes', () => {
  const res = spawnSync(process.execPath, [wrapperPath, '-e', 'process.exit(42)'], {
    encoding: 'utf8',
    env: { ...process.env, DEJA_BIN: process.execPath },
  });

  assert.equal(res.status, 42);
});

test('DEJA_BIN reports spawn errors for missing executable', () => {
  const missing = path.join(os.tmpdir(), 'definitely-missing-deja-binary-12345');
  const res = spawnSync(process.execPath, [wrapperPath], {
    encoding: 'utf8',
    env: { ...process.env, DEJA_BIN: missing },
  });

  assert.equal(res.status, 1);
  assert.ok(res.stderr.length > 0, 'expected spawn error on stderr');
});

test('child signal termination propagates signal or 128+signum exit code', () => {
  if (process.platform !== 'win32') {
    const res = spawnSync(process.execPath, [wrapperPath, '-e', "process.kill(process.pid, 'SIGTERM')"], {
      encoding: 'utf8',
      env: { ...process.env, DEJA_BIN: process.execPath },
    });

    const sigCode = 128 + os.constants.signals.SIGTERM;
    assert.ok(
      res.signal === 'SIGTERM' || res.status === sigCode,
      `expected SIGTERM or ${sigCode}, got signal=${res.signal} status=${res.status}`,
    );
    return;
  }

  // On Windows, child_process.spawnSync does not surface POSIX signals from
  // child processes, so verify the wrapper's signal-handling branch directly.
  const probe = `
    const Module = require('node:module');
    const os = require('node:os');
    const origLoad = Module._load;
    Module._load = function(request, parent, isMain) {
      if (request === 'node:child_process') {
        return { spawnSync: () => ({ signal: 'SIGTERM', status: null }) };
      }
      return origLoad.apply(this, arguments);
    };
    process.kill = () => { throw new Error('fallback'); };
    process.env.DEJA_BIN = 'stub-bin';
    require(${JSON.stringify(wrapperPath)});
  `;
  const res = spawnSync(process.execPath, ['-e', probe], { encoding: 'utf8' });
  const sigCode = 128 + os.constants.signals.SIGTERM;
  assert.equal(res.status, sigCode);
});

test('missing platform package prints platform, arch, and install hints', () => {
  const env = { ...process.env };
  delete env.DEJA_BIN;

  const res = spawnSync(process.execPath, [wrapperPath], {
    encoding: 'utf8',
    env,
  });

  assert.equal(res.status, 1);
  assert.match(res.stderr, /missing optional binary package @vshulcz\/deja-vu-/);
  assert.match(res.stderr, new RegExp(`platform=${process.platform}`));
  assert.match(res.stderr, new RegExp(`arch=${process.arch}`));
  assert.match(res.stderr, /DEJA_BIN/);
  assert.match(res.stderr, /go install github\.com\/vshulcz\/deja-vu\/cmd\/deja@latest/);
});

test('npm/package.json manifest invariants hold', () => {
  const pkg = JSON.parse(fs.readFileSync(pkgJsonPath, 'utf8'));

  assert.equal(pkg.name, '@vshulcz/deja-vu');
  assert.equal(pkg.engines?.node, '>=18');
  assert.equal(pkg.scripts?.test, 'node --test test/*.test.mjs');
  assert.deepEqual(pkg.bin, { deja: 'bin/deja', 'deja-vu': 'bin/deja' });
  assert.ok(Array.isArray(pkg.files) && pkg.files.includes('bin/deja') && pkg.files.includes('package.json'));
  assert.ok(!pkg.devDependencies || Object.keys(pkg.devDependencies).length === 0, 'zero third-party devDependencies expected');

  const expectedPlatforms = [
    '@vshulcz/deja-vu-darwin-arm64',
    '@vshulcz/deja-vu-darwin-amd64',
    '@vshulcz/deja-vu-linux-arm64',
    '@vshulcz/deja-vu-linux-amd64',
    '@vshulcz/deja-vu-windows-arm64',
    '@vshulcz/deja-vu-windows-amd64',
  ];
  for (const dep of expectedPlatforms) {
    assert.equal(pkg.optionalDependencies?.[dep], pkg.version, `missing or mismatched optionalDependency ${dep}`);
  }
});
