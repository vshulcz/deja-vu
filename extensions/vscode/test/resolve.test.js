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
      resolveDejaBinary({ env: { DEJA_BIN: path.join(root, "missing", exe), PATH: `${dirNamedDeja}${path.delimiter}${pathDir}` }, home }),
      pathBin,
    );
    assert.equal(resolveDejaBinary({ env: { PATH: dirNamedDeja }, home }), wkBin);

    const winCandidates = wellKnown("C:\\Users\\alex", "win32", {
      LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local",
      SCOOP: "D:\\Scoop",
    });
    assert.ok(winCandidates.includes("C:\\Users\\alex\\AppData\\Local\\deja\\bin\\deja.exe"));
    assert.ok(winCandidates.includes("C:\\Users\\alex\\AppData\\Local\\Microsoft\\WinGet\\Links\\deja.exe"));
    assert.ok(winCandidates.includes("D:\\Scoop\\shims\\deja.exe"));
    assert.ok(winCandidates.includes("C:\\Users\\alex\\scoop\\shims\\deja.exe"));

    const winDefaultScoop = wellKnown("C:\\Users\\alex", "win32", {
      LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local",
      SCOOP: "C:\\Users\\alex\\scoop",
    });
    assert.equal(
      winDefaultScoop.filter((p) => p === "C:\\Users\\alex\\scoop\\shims\\deja.exe").length,
      1,
    );

    const winNoScoop = wellKnown("C:\\Users\\alex", "win32", {
      LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local",
      SCOOP: "   ",
    });
    assert.ok(!winNoScoop.includes("shims\\deja.exe"));
    assert.ok(winNoScoop.includes("C:\\Users\\alex\\scoop\\shims\\deja.exe"));

    const wingetBin = "C:\\Users\\alex\\AppData\\Local\\Microsoft\\WinGet\\Links\\deja.exe";
    assert.equal(
      resolveDejaBinary({
        env: { LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local", PATH: "" },
        home: "C:\\Users\\alex",
        platform: "win32",
        exists: (p) => p === wingetBin,
      }),
      wingetBin,
    );

    const scoopEnvBin = "D:\\Scoop\\shims\\deja.exe";
    assert.equal(
      resolveDejaBinary({
        env: { LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local", SCOOP: "D:\\Scoop", PATH: "" },
        home: "C:\\Users\\alex",
        platform: "win32",
        exists: (p) => p === scoopEnvBin,
      }),
      scoopEnvBin,
    );

    const scoopHomeBin = "C:\\Users\\alex\\scoop\\shims\\deja.exe";
    assert.equal(
      resolveDejaBinary({
        env: { LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local", PATH: "" },
        home: "C:\\Users\\alex",
        platform: "win32",
        exists: (p) => p === scoopHomeBin,
      }),
      scoopHomeBin,
    );
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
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
