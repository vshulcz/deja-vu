"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { test } = require("node:test");

const { formatStatsCommand, resolveDejaBinary, wellKnown } = require("../resolve.js");

test("resolveDejaBinary searches PATH then wellKnown and skips directories", () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "deja-vscode-resolve-"));
  try {
    const exe = process.platform === "win32" ? "deja.exe" : "deja";
    const dirNamedDeja = path.join(root, "bad-path");
    fs.mkdirSync(path.join(dirNamedDeja, exe), { recursive: true });

    const pathDir = path.join(root, "bin");
    fs.mkdirSync(pathDir, { recursive: true });
    const pathBin = path.join(pathDir, exe);
    fs.writeFileSync(pathBin, "#!/bin/sh\nexit 0\n");
    if (process.platform !== "win32") fs.chmodSync(pathBin, 0o755);

    const home = path.join(root, "home");
    const localBinDir = path.join(home, ".local", "bin");
    fs.mkdirSync(localBinDir, { recursive: true });
    const wkBin = path.join(localBinDir, exe);
    fs.writeFileSync(wkBin, "#!/bin/sh\nexit 0\n");
    if (process.platform !== "win32") fs.chmodSync(wkBin, 0o755);

    const envOverride = path.join(root, "custom", exe);
    fs.mkdirSync(path.dirname(envOverride), { recursive: true });
    fs.writeFileSync(envOverride, "#!/bin/sh\nexit 0\n");
    if (process.platform !== "win32") fs.chmodSync(envOverride, 0o755);

    assert.equal(resolveDejaBinary({ env: { DEJA_BIN: envOverride, PATH: pathDir }, home }), envOverride);
    assert.equal(
      resolveDejaBinary({
        env: {
          DEJA_BIN: path.join(root, "missing", exe),
          PATH: `${dirNamedDeja}${path.delimiter}${pathDir}`,
        },
        home,
      }),
      pathBin,
    );
    assert.equal(resolveDejaBinary({ env: { PATH: dirNamedDeja }, home }), wkBin);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test("wellKnown includes the Windows WinGet and Scoop paths", () => {
  const home = "C:\\Users\\alex";
  const local = "C:\\Users\\alex\\AppData\\Local";
  const scoop = "C:\\Scoop";
  const candidates = wellKnown(home, "win32", {
    LOCALAPPDATA: local,
    SCOOP: scoop,
  });

  assert.ok(candidates.includes(path.win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe")));
  assert.ok(candidates.includes(path.win32.join(scoop, "shims", "deja.exe")));
  assert.ok(candidates.includes(path.win32.join(home, "scoop", "shims", "deja.exe")));
});

test("wellKnown uses the default home Scoop path when SCOOP is not set", () => {
  const home = "C:\\Users\\alex";
  const candidates = wellKnown(home, "win32", {
    LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local",
  });

  assert.ok(candidates.includes(path.win32.join(home, "scoop", "shims", "deja.exe")));
  assert.ok(!candidates.some((candidate) => candidate.includes("\\Scoop\\shims\\deja.exe")));
});

test("wellKnown ignores a blank SCOOP environment variable", () => {
  const home = "C:\\Users\\alex";
  const defaultScoopBin = path.win32.join(home, "scoop", "shims", "deja.exe");
  const candidates = wellKnown(home, "win32", {
    LOCALAPPDATA: path.win32.join(home, "AppData", "Local"),
    SCOOP: "   ",
  });

  assert.ok(candidates.includes(defaultScoopBin));
  assert.equal(
    candidates.filter((candidate) => candidate.toLowerCase().includes("\\shims\\deja.exe")).length,
    1,
  );
});

test("wellKnown deduplicates Scoop paths when SCOOP matches the default home", () => {
  const home = "C:\\Users\\alex";
  const scoopBin = path.win32.join(home, "scoop", "shims", "deja.exe");
  const candidates = wellKnown(home, "win32", {
    LOCALAPPDATA: path.win32.join(home, "AppData", "Local"),
    SCOOP: path.win32.join(home, "scoop"),
  });

  assert.equal(
    candidates.filter((candidate) => candidate.toLowerCase() === scoopBin.toLowerCase()).length,
    1,
  );
});

test("resolveDejaBinary resolves a WinGet installation on Windows", () => {
  const home = "C:\\Users\\alex";
  const local = "C:\\Users\\alex\\AppData\\Local";
  const winGetBin = path.win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe");

  const result = resolveDejaBinary({
    home,
    platform: "win32",
    env: { LOCALAPPDATA: local },
    exists: (candidate) => candidate === winGetBin,
  });

  assert.equal(result, winGetBin);
});

test("resolveDejaBinary resolves a Scoop installation from SCOOP on Windows", () => {
  const home = "C:\\Users\\alex";
  const scoopBin = "C:\\Scoop\\shims\\deja.exe";

  const result = resolveDejaBinary({
    home,
    platform: "win32",
    env: {
      LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local",
      SCOOP: "C:\\Scoop",
    },
    exists: (candidate) => candidate === scoopBin,
  });

  assert.equal(result, scoopBin);
});

test("resolveDejaBinary resolves the default home Scoop installation on Windows", () => {
  const home = "C:\\Users\\alex";
  const scoopBin = path.win32.join(home, "scoop", "shims", "deja.exe");

  const result = resolveDejaBinary({
    home,
    platform: "win32",
    env: { LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local" },
    exists: (candidate) => candidate === scoopBin,
  });

  assert.equal(result, scoopBin);
});

test("formatStatsCommand quotes paths with spaces on POSIX and Windows", () => {
  assert.equal(formatStatsCommand("deja", "linux"), "deja stats");
  assert.equal(formatStatsCommand("deja.exe", "win32"), "deja.exe stats");
  assert.equal(formatStatsCommand("/usr/local/bin/deja", "darwin"), "/usr/local/bin/deja stats");
  assert.equal(formatStatsCommand("/Users/alex/My Tools/deja", "darwin"), "'/Users/alex/My Tools/deja' stats");
  assert.equal(
    formatStatsCommand("C:\\Program Files\\deja\\bin\\deja.exe", "win32"),
    '"C:\\Program Files\\deja\\bin\\deja.exe" stats',
  );
  assert.equal(
    formatStatsCommand("C:\\Users\\alex\\AppData\\Local\\deja\\bin\\deja.exe", "win32"),
    "C:\\Users\\alex\\AppData\\Local\\deja\\bin\\deja.exe stats",
  );
});

test("wellKnown includes Cargo, Linuxbrew and the Unix hook", () => {
  const home = "/home/user";
  const candidates = wellKnown(home, "linux", {});
  assert.ok(candidates.includes(path.join(home, ".cargo", "bin", "deja")));
  assert.ok(candidates.includes("/home/linuxbrew/.linuxbrew/bin/deja"));
  assert.ok(candidates.includes(path.join(home, ".config", "deja", "bin", "deja-hook")));
});

test("wellKnown includes Cargo on Windows", () => {
  const home = "C:\\Users\\user";
  assert.ok(wellKnown(home, "win32", {}).includes(path.win32.join(home, ".cargo", "bin", "deja.exe")));
});
