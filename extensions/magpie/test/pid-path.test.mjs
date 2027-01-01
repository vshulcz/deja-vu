// Regression: the Windows PID Deja child must see homedir()/.local/bin on its
// own PATH when sqlite3.exe is a regular file there, without mutating parent
// env or changing any other agent/origin source.
import test, { after, beforeEach } from "node:test";
import assert from "node:assert/strict";
import fs, { mkdirSync, writeFileSync, rmSync } from "node:fs";
import { syncBuiltinESMExports } from "node:module";
import { join, win32 } from "node:path";
import { onRequest } from "../deja.hooks.mjs";
import { reset } from "../deja.lib.mjs";
import * as pidScope from "../pid-scope.mjs";
import {
  cleanup,
  createPidDb,
  makeTempRoot,
  sqliteAvailable,
  writeStorageConfig,
} from "./helpers.mjs";

const isWin = process.platform === "win32";
const root = makeTempRoot("deja-pid-path-");
const home = join(root, "home");
const appdata = join(root, "appdata");
const dataDir = join(root, "data");
const binDir = join(root, "bin");
const projectDir = join(root, "project");
const explicitCwd = join(root, "explicit");
const cacheFile = join(root, "cache", "magpie-cache.json");
const sqliteDir = join(home, ".local", "bin");
const sqliteExe = join(sqliteDir, "sqlite3.exe");
for (const dir of [home, appdata, dataDir, binDir, projectDir, explicitCwd, sqliteDir]) {
  mkdirSync(dir, { recursive: true });
}
writeFileSync(sqliteExe, "fixture-sqlite3");
// Fake deja executable: prints only whether its own child PATH contains the
// expected Windows directory.
writeFileSync(
  join(binDir, "hook-prompt"),
  `const path = require("path");
let input = "";
process.stdin.on("data", (d) => { input += d; });
process.stdin.on("end", () => {
  const clean = (s) => String(s).trim().replace(/^"(.*)"$/, "$1").replace(/\\//g, "\\\\").replace(/\\\\+$/, "").toLowerCase();
  const target = clean(path.join(process.env.USERPROFILE || process.env.HOME || "", ".local", "bin"));
  const entries = Object.keys(process.env)
    .filter((k) => k.toLowerCase() === "path")
    .flatMap((k) => String(process.env[k] || "").split(";"));
  const has = entries.some((e) => clean(e) === target);
  process.stdout.write("<deja-recall>PATH_HAS=" + has + "</deja-recall>");
});`,
);
writeStorageConfig(appdata, dataDir);
const uid = (n) => `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`;
const dbPath = join(dataDir, "pi.sqlite");
if (sqliteAvailable) createPidDb(dbPath, [[1, projectDir]], [[uid(1), 1]]).close();

const envKeys = ["HOME", "USERPROFILE", "APPDATA", "DEJA_PROMPT_CACHE_FILE", "DEJA_PI_DESKTOP_ROOT", "PI_DESKTOP_DATA_DIR"];
const oldEnv = {};
for (const key of envKeys) oldEnv[key] = process.env[key];
const oldCwd = process.cwd();
process.env.HOME = home;
process.env.USERPROFILE = home;
process.env.APPDATA = appdata;
process.env.DEJA_PROMPT_CACHE_FILE = cacheFile;
delete process.env.DEJA_PI_DESKTOP_ROOT;
delete process.env.PI_DESKTOP_DATA_DIR;
process.chdir(binDir);
after(() => {
  for (const [key, value] of Object.entries(oldEnv)) {
    if (value === undefined) delete process.env[key];
    else process.env[key] = value;
  }
  process.chdir(oldCwd);
  cleanup(root);
});

const PROMPT = "synthetic path fixture beta";
const bodyWith = (content = PROMPT) => ({ model: "fixture", messages: [{ role: "user", content }] });
function baseCtx() {
  return {
    agent: "pi-desktop",
    origin: "local",
    session: uid(1),
    protocol: "chat",
    query: PROMPT,
    options: {
      bin: process.execPath,
      allowUnscoped: false,
      recallRemote: false,
      requestTimeoutMs: 4000,
      gatewayTimeoutMs: 5000,
      maxBytes: 4000,
    },
  };
}
async function call(body = bodyWith(), overrides = {}, { keepCache = false } = {}) {
  const base = baseCtx();
  const ctx = { ...base, ...overrides, options: { ...base.options, ...(overrides.options || {}) } };
  if (!keepCache) reset();
  let outcome;
  const result = await onRequest(body, { ...ctx, report: (o) => { outcome = o; } });
  return { outcome, result, content: result?.messages?.[0]?.content || "" };
}
beforeEach(() => {
  rmSync(cacheFile, { force: true });
});

function unitHome(name, setup) {
  const dir = join(root, `unit-${name}`);
  const bin = join(dir, ".local", "bin");
  mkdirSync(bin, { recursive: true });
  setup?.(join(bin, "sqlite3.exe"));
  return dir;
}
const pidCtx = (overrides = {}) => ({ agent: "pi-desktop", origin: "local", ...overrides });
const winOpts = (h, env) => ({ platform: "win32", home: h, env });

test("pidDejaEnv only applies to Windows local/magpie-key pi-desktop", { skip: !isWin }, () => {
  const h = unitHome("apply", (p) => writeFileSync(p, "x"));
  const env = { PATH: "C:\\Windows" };
  const dir = win32.join(h, ".local", "bin");
  for (const platform of ["linux", "darwin", "freebsd"]) {
    assert.equal(pidScope.pidDejaEnv(pidCtx(), { platform, home: h, env }), undefined, platform);
  }
  for (const agent of ["codex", "pi-cli", "", undefined, "pi-desktop-other", "other"]) {
    assert.equal(pidScope.pidDejaEnv(pidCtx({ agent }), winOpts(h, env)), undefined, String(agent));
  }
  for (const origin of ["remote", "gateway-key", undefined, "other", ""]) {
    assert.equal(pidScope.pidDejaEnv(pidCtx({ origin }), winOpts(h, env)), undefined, String(origin));
  }
  for (const ctx of [
    { agent: "pi-desktop", origin: "local" },
    { agent: "pi-desktop", origin: "magpie-key" },
    { agent: " PI-Desktop ", origin: "local" },
  ]) {
    const out = pidScope.pidDejaEnv(ctx, winOpts(h, env));
    assert.equal(out.PATH, `C:\\Windows;${dir}`);
  }
});

test("pidDejaEnv requires sqlite3.exe to be a regular file", { skip: !isWin }, () => {
  const missing = unitHome("missing");
  const fileHome = unitHome("file", (p) => writeFileSync(p, "x"));
  const dirHome = unitHome("dir", (p) => mkdirSync(p));
  const env = { PATH: "C:\\Windows" };
  assert.equal(pidScope.pidDejaEnv(pidCtx(), winOpts(missing, env)), undefined);
  assert.equal(pidScope.pidDejaEnv(pidCtx(), winOpts(dirHome, env)), undefined);
  const out = pidScope.pidDejaEnv(pidCtx(), winOpts(fileHome, env));
  assert.equal(out.PATH, `C:\\Windows;${win32.join(fileHome, ".local", "bin")}`);
});

test("pidDejaEnv appends at the end once and never mutates the input env", { skip: !isWin }, () => {
  const h = unitHome("append", (p) => writeFileSync(p, "x"));
  const dir = win32.join(h, ".local", "bin");
  const base = { PATH: "C:\\Windows;C:\\Tools", TEMP: "keep" };
  const snapshot = { ...base };
  const out = pidScope.pidDejaEnv(pidCtx(), winOpts(h, base));
  assert.deepEqual(base, snapshot);
  assert.notEqual(out, base);
  assert.deepEqual(out, { ...base, PATH: `C:\\Windows;C:\\Tools;${dir}` });
  assert.equal(out.PATH.split(";").at(-1), dir);
  assert.equal(out.PATH.split(";")[0], "C:\\Windows");
  assert.equal(pidScope.pidDejaEnv(pidCtx(), winOpts(h, { PATH: "C:\\Windows;" })).PATH, `C:\\Windows;${dir}`);
  assert.equal(pidScope.pidDejaEnv(pidCtx(), winOpts(h, { PATH: "" })).PATH, dir);
  assert.deepEqual(pidScope.pidDejaEnv(pidCtx(), winOpts(h, { TEMP: "keep" })), { TEMP: "keep", PATH: dir });
  const caseless = pidScope.pidDejaEnv(pidCtx(), winOpts(h, { Path: "C:\\Windows" }));
  assert.deepEqual(caseless, { Path: `C:\\Windows;${dir}` });
  assert.equal(Object.keys(caseless).includes("PATH"), false);
});

test("pidDejaEnv merges duplicate Windows Path/PATH keys into one", { skip: !isWin }, () => {
  const h = unitHome("dupkeys", (p) => writeFileSync(p, "x"));
  const dir = win32.join(h, ".local", "bin");
  const out = pidScope.pidDejaEnv(pidCtx(), winOpts(h, { Path: "C:\\A", PATH: "C:\\B" }));
  const keys = Object.keys(out).filter((k) => k.toLowerCase() === "path");
  assert.equal(keys.length, 1);
  assert.equal(out[keys[0]], `C:\\A;C:\\B;${dir}`);
  assert.equal(out[keys[0]].split(dir).length - 1, 1);
  assert.equal(
    pidScope.pidDejaEnv(pidCtx(), winOpts(h, { Path: "C:\\A", PATH: `C:\\B;${dir}` })),
    undefined,
  );
});

test("pidDejaEnv does not duplicate an entry already on PATH in any spelling", { skip: !isWin }, () => {
  const h = unitHome("present", (p) => writeFileSync(p, "x"));
  const dir = win32.join(h, ".local", "bin");
  const variants = [
    dir,
    dir.toUpperCase(),
    dir.replace(/\\/g, "/"),
    `${dir.replace(/\\/g, "/")}/`,
    `${dir}\\`,
    `"${dir}"`,
    `C:\\Windows;${dir};C:\\Other`,
    `C:\\Windows;${dir};`,
    `C:\\Windows; ${dir} `,
  ];
  for (const PATH of variants) {
    assert.equal(pidScope.pidDejaEnv(pidCtx(), winOpts(h, { PATH })), undefined, PATH);
    assert.equal(pidScope.pidDejaEnv(pidCtx(), winOpts(h, { Path: PATH })), undefined, PATH);
  }
});

test("pidDejaEnv default env copies process.env without mutating it", { skip: !isWin }, () => {
  const h = unitHome("default-env", (p) => writeFileSync(p, "x"));
  const dir = win32.join(h, ".local", "bin").toLowerCase();
  const before = process.env.PATH;
  const keysBefore = Object.keys(process.env).sort();
  const out = pidScope.pidDejaEnv(pidCtx(), { platform: "win32", home: h });
  assert.equal(process.env.PATH, before);
  assert.deepEqual(Object.keys(process.env).sort(), keysBefore);
  const pathKey = Object.keys(out).find((k) => k.toLowerCase() === "path");
  assert.ok(pathKey);
  assert.equal(out[pathKey].split(";").filter((e) => e.toLowerCase() === dir).length, 1);
  assert.equal(out[pathKey].toLowerCase().endsWith(dir), true);
});

test("Windows PID Deja child PATH gains homedir .local bin for local and magpie-key", { skip: !isWin || !sqliteAvailable }, async () => {
  const before = process.env.PATH;
  for (const overrides of [
    { origin: "local" },
    { origin: "local", cwd: explicitCwd },
    { origin: "magpie-key" },
  ]) {
    const r = await call(bodyWith(), overrides);
    assert.equal(r.outcome, "ready", JSON.stringify(overrides));
    assert.ok(r.content.includes("PATH_HAS=true"), `${JSON.stringify(overrides)} -> ${r.content}`);
  }
  assert.equal(process.env.PATH, before);
  const entries = String(process.env.PATH).split(";");
  assert.equal(
    entries.some((e) => e.trim().replace(/^"(.*)"$/, "$1").replace(/\//g, "\\").replace(/\\+$/, "").toLowerCase() === sqliteDir.toLowerCase()),
    false,
  );
});

test("other agents, remote origins and non-file sqlite3 keep child PATH unchanged", { skip: !isWin || !sqliteAvailable }, async () => {
  for (const overrides of [
    { agent: "codex", cwd: explicitCwd },
    { agent: "pi-cli", cwd: explicitCwd },
    { agent: "pi-desktop", origin: "remote", recallRemote: true, cwd: explicitCwd, options: { recallRemote: true } },
    { agent: "pi-desktop", origin: "gateway-key", recallRemote: true, cwd: explicitCwd, options: { recallRemote: true } },
  ]) {
    const r = await call(bodyWith(), overrides);
    assert.equal(r.outcome, "ready", JSON.stringify(overrides));
    assert.ok(r.content.includes("PATH_HAS=false"), `${JSON.stringify(overrides)} -> ${r.content}`);
  }
  rmSync(sqliteExe);
  let r = await call(bodyWith(), { cwd: explicitCwd });
  assert.equal(r.outcome, "ready");
  assert.ok(r.content.includes("PATH_HAS=false"), `missing sqlite3 -> ${r.content}`);
  mkdirSync(sqliteExe);
  try {
    r = await call(bodyWith(), { cwd: explicitCwd });
    assert.equal(r.outcome, "ready");
    assert.ok(r.content.includes("PATH_HAS=false"), `directory sqlite3 -> ${r.content}`);
  } finally {
    rmSync(sqliteExe, { recursive: true, force: true });
    writeFileSync(sqliteExe, "fixture-sqlite3");
  }
});

test("cached sticky turns do not stat sqlite3.exe or respawn deja", { skip: !isWin || !sqliteAvailable }, async () => {
  const body = bodyWith();
  const target = sqliteExe.toLowerCase();
  const orig = fs.statSync;
  const hits = [];
  fs.statSync = function (p, ...rest) {
    if (String(p).toLowerCase() === target) hits.push(String(p));
    return orig.call(fs, p, ...rest);
  };
  syncBuiltinESMExports();
  try {
    const first = await call(body, { cwd: explicitCwd });
    assert.equal(first.outcome, "ready");
    assert.ok(first.content.includes("PATH_HAS=true"));
    assert.equal(hits.length, 1);
    const second = await call(body, { cwd: explicitCwd }, { keepCache: true });
    assert.equal(second.outcome, "ready");
    assert.equal(second.content, first.content);
    assert.equal(hits.length, 1);
  } finally {
    fs.statSync = orig;
    syncBuiltinESMExports();
  }
});

test("PID-specific Windows PATH adjustment is absent on other platforms", () => {
  for (const platform of ["linux", "darwin", "freebsd"]) {
    assert.equal(pidScope.pidDejaEnv(pidCtx(), { platform, home, env: { PATH: "/usr/bin" } }), undefined);
  }
});
