import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { join, win32 } from "node:path";

import { resolveDeja } from "../lib.js";

const home = "C:\\Users\\me";
const local = "C:\\Users\\me\\AppData\\Local";
const winOpts = (present, env = {}, readdir) => ({
  platform: "win32",
  home,
  env: { LOCALAPPDATA: local, ...env },
  exists: (p) => present.includes(p),
  bundledResolve: () => {
    throw new Error("none");
  },
  readdir,
});
const dirent = (name) => ({ name, isDirectory: () => true });

describe("resolveDeja well-known install paths", () => {
  it("finds WinGet Links", () => {
    const p = win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe");
    assert.equal(resolveDeja("", winOpts([p])), p);
  });

  it("finds nested WinGet Packages", () => {
    const pkgs = win32.join(local, "Microsoft", "WinGet", "Packages");
    const p = win32.join(pkgs, "vshulcz.deja_x", "bin", "deja.exe");
    const readdir = (dir) => {
      if (dir === pkgs) return [dirent("vshulcz.deja_x")];
      if (dir === win32.join(pkgs, "vshulcz.deja_x")) return [dirent("bin")];
      return [];
    };
    assert.equal(resolveDeja("", winOpts([p], {}, readdir)), p);
  });

  it("filters WinGet Packages before slicing", () => {
    const pkgs = win32.join(local, "Microsoft", "WinGet", "Packages");
    const p = win32.join(pkgs, "vshulcz.deja_x", "deja.exe");
    const noise = Array.from({ length: 70 }, (_, i) => dirent(`a.pkg${i}`));
    const readdir = (dir) => (dir === pkgs ? [...noise, dirent("deja-dup.x"), dirent("vshulcz.deja_x")] : []);
    assert.equal(resolveDeja("", winOpts([p], {}, readdir)), p);
    const dup = win32.join(pkgs, "deja-dup.x", "deja.exe");
    assert.notEqual(resolveDeja("", winOpts([dup], {}, readdir)), dup);
  });

  it("honours SCOOP", () => {
    const p = "D:\\scoop\\shims\\deja.exe";
    assert.equal(resolveDeja("", winOpts([p], { SCOOP: "D:\\scoop" })), p);
  });

  it("falls back to USERPROFILE scoop", () => {
    const p = win32.join("C:\\Profile", "scoop", "shims", "deja.exe");
    assert.equal(resolveDeja("", winOpts([p], { USERPROFILE: "C:\\Profile" })), p);
  });

  it("finds Cargo on Windows and POSIX", () => {
    const w = win32.join(home, ".cargo", "bin", "deja.exe");
    assert.equal(resolveDeja("", winOpts([w])), w);
    // lib.js builds the POSIX list with the host's join, so build the
    // expectation the same way to keep this test passing on Windows runners.
    const p = join("/home/u", ".cargo", "bin", "deja");
    const got = resolveDeja("", {
      platform: "linux",
      home: "/home/u",
      env: {},
      exists: (x) => x === p,
      bundledResolve: () => {
        throw new Error("none");
      },
    });
    assert.equal(got, p);
  });

  it("finds Linuxbrew", () => {
    const p = "/home/linuxbrew/.linuxbrew/bin/deja";
    const got = resolveDeja("", {
      platform: "linux",
      home: "/home/u",
      env: {},
      exists: (x) => x === p,
      bundledResolve: () => {
        throw new Error("none");
      },
    });
    assert.equal(got, p);
  });

  it("keeps precedence: setting, DEJA_BIN, PATH, then well-known", () => {
    const links = win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe");
    const onPath = join("C:\\bin", "deja.exe");
    const all = [links, onPath, "C:\\set\\deja.exe", "C:\\env\\deja.exe"];
    const env = { PATH: "C:\\bin", DEJA_BIN: "C:\\env\\deja.exe" };
    assert.equal(resolveDeja("C:\\set\\deja.exe", winOpts(all, env)), "C:\\set\\deja.exe");
    assert.equal(resolveDeja("", winOpts(all, env)), "C:\\env\\deja.exe");
    assert.equal(resolveDeja("", winOpts([links, onPath], { PATH: "C:\\bin" })), onPath);
    assert.equal(resolveDeja("", winOpts([links], { PATH: "C:\\bin" })), links);
  });
});
