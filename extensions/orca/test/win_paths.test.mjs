import assert from "node:assert/strict"
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, win32 } from "node:path"
import test from "node:test"

import { resolveDeja, wellKnown } from "../lib.mjs"

const home = "C:\\Users\\u"
const only = (...paths) => (p) => paths.includes(p)

test("resolveDeja reads Windows Path case-insensitively and strips quotes", () => {
  const want = win32.join("C:\\tools", "deja.exe")
  const got = resolveDeja({ Path: '"C:\\tools";C:\\other' }, home, only(want), "win32")
  assert.equal(got, want)
})

test("resolveDeja resolves spawnable PATHEXT entries but not .cmd shims on win32", () => {
  const com = win32.join("C:\\shim", "deja.com")
  const env = { PATH: "C:\\shim", PATHEXT: ".CMD;.COM" }
  assert.equal(resolveDeja(env, home, only(com), "win32"), com)
  assert.equal(resolveDeja(env, home, only(win32.join("C:\\shim", "deja.cmd")), "win32"), "deja.exe")
})

test("wellKnown lists Scoop, Cargo, WinGet Links on win32", () => {
  const local = "C:\\L"
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local, USERPROFILE: home, SCOOP: "D:\\scoop" })
  assert.ok(got.includes(join("D:\\scoop", "shims", "deja.exe")))
  assert.ok(got.includes(join(home, "scoop", "shims", "deja.exe")))
  assert.ok(got.includes(join(home, ".cargo", "bin", "deja.exe")))
  assert.ok(got.includes(join(local, "Microsoft", "WinGet", "Links", "deja.exe")))
  assert.ok(got.includes(join(local, "Programs", "deja", "deja.exe")))
})

test("wellKnown discovers WinGet Packages entries", () => {
  const local = mkdtempSync(join(tmpdir(), "winget-"))
  try {
    const pkg = join(local, "Microsoft", "WinGet", "Packages", "vshulcz.deja_x")
    mkdirSync(pkg, { recursive: true })
    writeFileSync(join(pkg, "deja.exe"), "")
    mkdirSync(join(local, "Microsoft", "WinGet", "Packages", "other.deja-dup_x"), { recursive: true })
    const got = wellKnown(home, "win32", { LOCALAPPDATA: local, USERPROFILE: home })
    assert.ok(got.includes(join(pkg, "deja.exe")))
    assert.ok(!got.some((p) => p.includes("deja-dup")))
  } finally {
    rmSync(local, { recursive: true, force: true })
  }
})

test("wellKnown lists Cargo and Linuxbrew on posix", () => {
  const got = wellKnown("/home/u", "linux", {})
  assert.ok(got.includes(join("/home/u", ".cargo", "bin", "deja")))
  assert.ok(got.includes("/home/linuxbrew/.linuxbrew/bin/deja"))
})

test("precedence: DEJA_BIN, then PATH, then well-known", () => {
  const explicit = "C:\\x\\deja.exe"
  const onPath = win32.join("C:\\p", "deja.exe")
  const known = join(home, "scoop", "shims", "deja.exe")
  const all = only(explicit, onPath, known)
  const env = { DEJA_BIN: explicit, PATH: "C:\\p", USERPROFILE: home, LOCALAPPDATA: "C:\\L" }
  assert.equal(resolveDeja(env, home, all, "win32"), explicit)
  assert.equal(resolveDeja({ ...env, DEJA_BIN: "" }, home, all, "win32"), onPath)
  assert.equal(resolveDeja({ ...env, DEJA_BIN: "", PATH: "" }, home, all, "win32"), known)
})
