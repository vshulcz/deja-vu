import { test } from "node:test"
import assert from "node:assert/strict"
import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, win32 } from "node:path"

import { resolveDeja, wellKnown } from "../lib.mjs"

test("wellKnown includes WinGet Links and Scoop locations on Windows", () => {
  const home = "C:\\Users\\alex"
  const local = "C:\\Users\\alex\\AppData\\Local"
  const scoop = "D:\\Scoop"
  const candidates = wellKnown(home, "win32", {
    LOCALAPPDATA: local,
    SCOOP: scoop,
    USERPROFILE: home,
  })

  assert.ok(candidates.includes(win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe")))
  assert.ok(candidates.includes(win32.join(scoop, "shims", "deja.exe")))
  assert.ok(candidates.includes(win32.join(home, "scoop", "shims", "deja.exe")))
})

test("resolveDeja prefers DEJA_BIN and config override before WinGet/Scoop well-known paths", () => {
  const home = "C:\\Users\\alex"
  const local = "C:\\Users\\alex\\AppData\\Local"
  const winget = win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe")
  const scoop = win32.join("C:\\Scoop", "shims", "deja.exe")
  const envBin = "C:\\custom\\deja.exe"

  const byEnv = resolveDeja(undefined, {
    env: { DEJA_BIN: envBin, LOCALAPPDATA: local, SCOOP: "C:\\Scoop", USERPROFILE: home, PATH: "" },
    home,
    platform: "win32",
    exists: (p) => [envBin, winget, scoop].includes(p),
  })
  assert.equal(byEnv, envBin)

  const bySetting = resolveDeja("C:\\from-setting\\deja.exe", {
    env: { DEJA_BIN: envBin, LOCALAPPDATA: local, SCOOP: "C:\\Scoop", USERPROFILE: home, PATH: "" },
    home,
    platform: "win32",
    exists: (p) => [envBin, winget, scoop, "C:\\from-setting\\deja.exe"].includes(p),
  })
  assert.equal(bySetting, "C:\\from-setting\\deja.exe")
})

test("resolveDeja prefers PATH before WinGet/Scoop well-known paths", () => {
  const root = mkdtempSync(join(tmpdir(), "pi-path-"))
  try {
    const pathBin = join(root, process.platform === "win32" ? "deja.exe" : "deja")
    writeFileSync(pathBin, "")
    const home = "C:\\Users\\alex"
    const local = "C:\\Users\\alex\\AppData\\Local"
    const winget = win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe")
    const scoop = win32.join("C:\\Scoop", "shims", "deja.exe")

    const result = resolveDeja(undefined, {
      env: { PATH: root, LOCALAPPDATA: local, SCOOP: "C:\\Scoop", USERPROFILE: home },
      home,
      platform: process.platform,
      exists: (p) => p === pathBin || p === winget || p === scoop,
    })
    assert.equal(result, pathBin)
  } finally {
    rmSync(root, { recursive: true, force: true })
  }
})

test("resolveDeja discovers WinGet Links on Windows", () => {
  const home = "C:\\Users\\alex"
  const local = "C:\\Users\\alex\\AppData\\Local"
  const winget = win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe")

  const result = resolveDeja(undefined, {
    env: { LOCALAPPDATA: local, USERPROFILE: home, PATH: "" },
    home,
    platform: "win32",
    exists: (p) => p === winget,
  })

  assert.equal(result, winget)
})

test("resolveDeja discovers Scoop shim via SCOOP override and USERPROFILE fallback on Windows", () => {
  const home = "C:\\Users\\alex"
  const local = "C:\\Users\\alex\\AppData\\Local"
  const scoopDir = "C:\\Scoop"
  const scoopBin = win32.join(scoopDir, "shims", "deja.exe")
  const profileBin = win32.join(home, "scoop", "shims", "deja.exe")

  const byScoop = resolveDeja(undefined, {
    env: { LOCALAPPDATA: local, SCOOP: scoopDir, USERPROFILE: home, PATH: "" },
    home,
    platform: "win32",
    exists: (p) => p === scoopBin || p === profileBin,
  })
  assert.equal(byScoop, scoopBin)

  const byProfile = resolveDeja(undefined, {
    env: { LOCALAPPDATA: local, USERPROFILE: home, PATH: "" },
    home,
    platform: "win32",
    exists: (p) => p === profileBin,
  })
  assert.equal(byProfile, profileBin)
})

test("resolveDeja discovers WinGet Packages nested binary with bounded search", () => {
  const home = "C:\\Users\\alex"
  const local = "C:\\Users\\alex\\AppData\\Local"
  const pkgRoot = win32.join(local, "Microsoft", "WinGet", "Packages")
  const pkgBin = win32.join(pkgRoot, "Acme.Deja_Microsoft.Winget.Source_8wekyb3d8bbwe", "deja.exe")
  const nestedBin = win32.join(pkgRoot, "Other.Deja_Microsoft.Winget.Source_8wekyb3d8bbwe", "bin", "deja.exe")

  const dir = (name) => ({ name, isDirectory: () => true })
  const fakeReaddir = (p, opts) => {
    if (!opts?.withFileTypes) throw new Error("expected withFileTypes")
    if (p === pkgRoot) return [dir("Acme.Deja_Microsoft.Winget.Source_8wekyb3d8bbwe"), dir("Other.Deja_Microsoft.Winget.Source_8wekyb3d8bbwe")]
    if (p === win32.join(pkgRoot, "Other.Deja_Microsoft.Winget.Source_8wekyb3d8bbwe")) return [dir("bin")]
    return []
  }

  const candidates = wellKnown(home, "win32", { LOCALAPPDATA: local, USERPROFILE: home, PATH: "" }, { readdir: fakeReaddir })
  assert.ok(candidates.includes(pkgBin))
  assert.ok(candidates.includes(nestedBin))

  const result = resolveDeja(undefined, {
    env: { LOCALAPPDATA: local, USERPROFILE: home, PATH: "" },
    home,
    platform: "win32",
    exists: (p) => p === nestedBin,
    readdir: fakeReaddir,
  })
  assert.equal(result, nestedBin)
})
