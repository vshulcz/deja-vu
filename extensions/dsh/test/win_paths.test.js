import test from "node:test";
import assert from "node:assert/strict";
import { join } from "node:path";
import { mkdtempSync, mkdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { listDirs, resolveDeja } from "../lib.js";

const W = "win32";
const home = "C:\\Users\\u";
const local = "C:\\Users\\u\\AppData\\Local";

function resolve(found, platform, extra = {}) {
  const set = new Set(found);
  return resolveDeja("", {
    platform,
    home: platform === W ? home : "/home/u",
    env: { ...(platform === W ? { LOCALAPPDATA: local, USERPROFILE: home } : {}), ...(extra.env || {}) },
    exists: (p) => set.has(p),
    bundledResolve: () => {
      throw new Error("none");
    },
    readDirs: extra.readDirs,
  });
}

test("win32 well-known locations", async (t) => {
  const pkgs = `${local}\\Microsoft\\WinGet\\Packages`;
  const cases = [
    ["WinGet Links", {}, `${local}\\Microsoft\\WinGet\\Links\\deja.exe`],
    [
      "WinGet Packages",
      { readDirs: (d) => (d === pkgs ? ["vshulcz.deja_x"] : []) },
      `${pkgs}\\vshulcz.deja_x\\deja.exe`,
    ],
    ["SCOOP override", { env: { SCOOP: "D:\\scoop" } }, "D:\\scoop\\shims\\deja.exe"],
    ["USERPROFILE scoop", {}, `${home}\\scoop\\shims\\deja.exe`],
    ["cargo", {}, `${home}\\.cargo\\bin\\deja.exe`],
  ];
  for (const [name, extra, want] of cases) {
    await t.test(name, () => assert.equal(resolve([want], W, extra), want));
  }
});

test("posix cargo and linuxbrew", () => {
  assert.equal(resolve(["/home/u/.cargo/bin/deja"], "linux"), "/home/u/.cargo/bin/deja");
  const brew = "/home/linuxbrew/.linuxbrew/bin/deja";
  assert.equal(resolve([brew], "linux"), brew);
});

test("precedence: setting, PATH, then well-known", () => {
  const links = `${local}\\Microsoft\\WinGet\\Links\\deja.exe`;
  const onPath = join("C:\\bin", "deja.exe");
  assert.equal(resolveDeja("custom", { platform: W, home, env: { LOCALAPPDATA: local }, exists: () => true }), "custom");
  const env = { LOCALAPPDATA: local, PATH: "C:\\bin" };
  const exists = (p) => p === links || p === onPath;
  assert.equal(resolveDeja("", { platform: W, home, env, exists }), onPath);
  assert.equal(resolveDeja("", { platform: W, home, env: { LOCALAPPDATA: local }, exists }), links);
});

test("WinGet Packages scan filters to deja packages before the bound", () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-pkgs-"));
  try {
    for (let i = 0; i < 250; i++) mkdirSync(join(dir, `a.unrelated${String(i).padStart(3, "0")}`));
    mkdirSync(join(dir, "vshulcz.deja_x"));
    mkdirSync(join(dir, "Foo.deja-dup_y"));
    assert.deepEqual(listDirs(dir), ["vshulcz.deja_x"]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
