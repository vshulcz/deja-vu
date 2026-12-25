import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { expandTilde, isExecutableFile, locateDeja } from "../src/lib/locate.ts";

const home = "/Users/test";

test("expandTilde strips matching surrounding quotes", () => {
  assert.equal(expandTilde('"~/bin/deja"', home), "/Users/test/bin/deja");
  assert.equal(expandTilde("'~/bin/deja'", home), "/Users/test/bin/deja");
  assert.equal(expandTilde('  "/opt/my tools/deja"  ', home), "/opt/my tools/deja");
  assert.equal(expandTilde('"~"', home), home);
});

test("expandTilde leaves mismatched or lone quotes alone", () => {
  assert.equal(expandTilde(`"/opt/deja'`, home), `"/opt/deja'`);
  assert.equal(expandTilde('"', home), '"');
  assert.equal(expandTilde("/plain/deja", home), "/plain/deja");
});

test("locateDeja accepts a quoted preference path", () => {
  const found = locateDeja('"~/custom/deja"', "", home, (p) => p === "/Users/test/custom/deja", undefined);
  assert.equal(found, "/Users/test/custom/deja");
});

test("locateDeja honors DEJA_BIN after the preference and before PATH", () => {
  const all = new Set(["/Users/test/pref/deja", "/Users/test/env/deja", "/usr/bin/deja"]);
  const has = (p: string) => all.has(p);
  assert.equal(locateDeja("~/pref/deja", "/usr/bin", home, has, "~/env/deja"), "/Users/test/pref/deja");
  assert.equal(locateDeja("", "/usr/bin", home, has, "~/env/deja"), "/Users/test/env/deja");
  assert.equal(locateDeja("", "/usr/bin", home, has, '"~/missing/deja"'), "/usr/bin/deja");
  assert.equal(locateDeja("", "/usr/bin", home, has, "  "), "/usr/bin/deja");
});

test("locateDeja reads DEJA_BIN from the environment by default", () => {
  const prev = process.env.DEJA_BIN;
  process.env.DEJA_BIN = "/from/env/deja";
  try {
    assert.equal(locateDeja("", "", home, (p) => p === "/from/env/deja"), "/from/env/deja");
  } finally {
    if (prev === undefined) delete process.env.DEJA_BIN;
    else process.env.DEJA_BIN = prev;
  }
});

test("locateDeja probes the Cargo and MacPorts locations", () => {
  assert.equal(locateDeja("", "", home, (p) => p === "/Users/test/.cargo/bin/deja", undefined), "/Users/test/.cargo/bin/deja");
  assert.equal(locateDeja("", "", home, (p) => p === "/opt/local/bin/deja", undefined), "/opt/local/bin/deja");
});

test("the existing call signature still works without DEJA_BIN", () => {
  const prev = process.env.DEJA_BIN;
  delete process.env.DEJA_BIN;
  try {
    assert.equal(locateDeja("", "/usr/bin", home, (p) => p === "/opt/homebrew/bin/deja"), "/opt/homebrew/bin/deja");
    assert.equal(locateDeja("", "/usr/bin", home, () => false), null);
  } finally {
    if (prev !== undefined) process.env.DEJA_BIN = prev;
  }
});

test("the default check requires an executable regular file on POSIX", { skip: process.platform === "win32" }, () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "deja-locate-"));
  try {
    const plain = path.join(dir, "plain", "deja");
    const exec = path.join(dir, "exec", "deja");
    fs.mkdirSync(path.dirname(plain));
    fs.mkdirSync(path.dirname(exec));
    fs.writeFileSync(plain, "#!/bin/sh\n", { mode: 0o644 });
    fs.writeFileSync(exec, "#!/bin/sh\n", { mode: 0o755 });
    fs.chmodSync(plain, 0o644);
    fs.chmodSync(exec, 0o755);

    assert.equal(isExecutableFile(plain), false);
    assert.equal(isExecutableFile(exec), true);
    assert.equal(isExecutableFile(path.dirname(exec)), false);
    assert.equal(isExecutableFile(path.join(dir, "missing")), false);

    const envPath = [path.dirname(plain), path.dirname(exec)].join(path.delimiter);
    assert.equal(locateDeja("", envPath, dir, undefined, undefined), exec);
    assert.equal(locateDeja(plain, "", dir, undefined, undefined), null);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test("the default check ignores the execute bit on Windows", () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "deja-locate-"));
  try {
    const file = path.join(dir, "deja.exe");
    fs.writeFileSync(file, "", { mode: 0o644 });
    fs.chmodSync(file, 0o644);
    assert.equal(isExecutableFile(file, "win32"), true);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
