import { test } from "node:test"
import assert from "node:assert/strict"
import { win32 } from "node:path"
import { resolveDeja, wellKnown } from "../lib.mjs"

const home = "C:\\Users\\alex"
const local = "C:\\Users\\alex\\AppData\\Local"
const none = () => {
  throw new Error("ENOENT")
}

test("WinGet Links is probed", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local }, none)
  assert.ok(got.includes(`${local}\\Microsoft\\WinGet\\Links\\deja.exe`))
})

test("WinGet packages are searched one level deep, only deja-named, bounded", () => {
  const names = ["Other.Tool_x", ...Array.from({ length: 30 }, (_, i) => `vshulcz.deja-vu_${i}`)]
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local }, () => names)
  const pkgs = got.filter((p) => p.includes("\\Packages\\"))
  assert.equal(pkgs.length, 20)
  assert.ok(pkgs.every((p) => p.endsWith("\\deja.exe") && !p.includes("Other.Tool")))
})

test("SCOOP overrides and USERPROFILE scoop is the fallback", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local, SCOOP: "D:\\scoop", USERPROFILE: "C:\\Users\\bob" }, none)
  assert.ok(got.includes("D:\\scoop\\shims\\deja.exe"))
  assert.ok(got.includes("C:\\Users\\bob\\scoop\\shims\\deja.exe"))
  const fallback = wellKnown(home, "win32", { LOCALAPPDATA: local }, none)
  assert.ok(fallback.includes(`${home}\\scoop\\shims\\deja.exe`))
  assert.ok(!fallback.some((p) => p.startsWith("\\shims")))
})

test("resolveDeja keeps DEJA_BIN, then PATH, ahead of WinGet and Scoop", () => {
  const links = `${local}\\Microsoft\\WinGet\\Links\\deja.exe`
  const shim = `${home}\\scoop\\shims\\deja.exe`
  const onPath = win32.join("C:\\bin", "deja.exe")
  const override = "C:\\custom\\deja.exe"
  const all = new Set([links, shim, onPath, override])
  const base = { home, platform: "win32", exists: (p) => all.has(p), bundledResolve: () => { throw new Error("none") } }
  const env = { LOCALAPPDATA: local, PATH: "C:\\bin" }
  assert.equal(resolveDeja(undefined, { ...base, env: { ...env, DEJA_BIN: override } }), override)
  assert.equal(resolveDeja(undefined, { ...base, env }), onPath)
  assert.equal(resolveDeja(undefined, { ...base, env: { LOCALAPPDATA: local } }), shim)
  all.delete(shim)
  assert.equal(resolveDeja(undefined, { ...base, env: { LOCALAPPDATA: local } }), links)
})
