import { test } from "node:test"
import assert from "node:assert/strict"
import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { createSessionStore, resolveDeja, wellKnown } from "../lib.mjs"

const none = () => {
  throw new Error("ENOENT")
}
const noBundle = () => {
  throw new Error("none")
}

function resolveWith(setting, { env = {}, present = [], home = "/home/alex", platform = "linux" } = {}) {
  const all = new Set(present)
  return resolveDeja(setting, { env, home, platform, exists: (p) => all.has(p), bundledResolve: noBundle })
}

test("a leading ~/ in the setting expands to the home directory", () => {
  const bin = "/home/alex/bin/deja"
  assert.equal(resolveWith("~/bin/deja", { present: [bin] }), bin)
})

test("a leading ~/ in DEJA_BIN expands to the home directory", () => {
  const bin = "/home/alex/tools/deja"
  assert.equal(resolveWith(undefined, { env: { DEJA_BIN: "~/tools/deja" }, present: [bin] }), bin)
})

test("a leading ~\\ expands on Windows", () => {
  const home = "C:\\Users\\alex"
  const bin = "C:\\Users\\alex\\tools\\deja.exe"
  assert.equal(resolveWith(undefined, { env: { DEJA_BIN: "~\\tools\\deja.exe" }, home, platform: "win32", present: [bin] }), bin)
})

test("matching surrounding quotes are stripped from the setting and DEJA_BIN", () => {
  const bin = "/opt/my tools/deja"
  assert.equal(resolveWith(`"${bin}"`, { present: [bin] }), bin)
  assert.equal(resolveWith(undefined, { env: { DEJA_BIN: `'${bin}'` }, present: [bin] }), bin)
})

test("quotes and ~ combine, and mismatched quotes are left alone", () => {
  const bin = "/home/alex/my tools/deja"
  assert.equal(resolveWith(`"~/my tools/deja"`, { present: [bin] }), bin)
  const odd = `"/opt/deja'`
  assert.equal(resolveWith(odd, { present: [odd] }), odd)
})

test("a quoted bare command name is returned without the quotes", () => {
  assert.equal(resolveWith(`"deja-custom"`), "deja-custom")
})

test("an unexpandable setting still falls through to DEJA_BIN", () => {
  const bin = "/home/alex/env/deja"
  assert.equal(resolveWith("~/missing/deja", { env: { DEJA_BIN: bin }, present: [bin] }), bin)
})

test("wellKnown lists the Cargo and Linuxbrew locations on Unix", () => {
  const got = wellKnown("/home/alex", "linux", {}, none)
  assert.ok(got.includes("/home/alex/.cargo/bin/deja"))
  assert.ok(got.includes("/home/linuxbrew/.linuxbrew/bin/deja"))
})

test("wellKnown lists the Cargo bin under USERPROFILE on Windows", () => {
  const home = "C:\\Users\\alex"
  const got = wellKnown(home, "win32", { LOCALAPPDATA: `${home}\\AppData\\Local`, USERPROFILE: "D:\\profiles\\bob" }, none)
  assert.ok(got.includes("D:\\profiles\\bob\\.cargo\\bin\\deja.exe"))
  const fallback = wellKnown(home, "win32", { LOCALAPPDATA: `${home}\\AppData\\Local` }, none)
  assert.ok(fallback.includes(`${home}\\.cargo\\bin\\deja.exe`))
})

test("resolveDeja finds Cargo and Linuxbrew installs when PATH has no deja", () => {
  const cargo = "/home/alex/.cargo/bin/deja"
  const brew = "/home/linuxbrew/.linuxbrew/bin/deja"
  assert.equal(resolveWith(undefined, { present: [cargo] }), cargo)
  assert.equal(resolveWith(undefined, { present: [brew] }), brew)
})

test("resolveDeja forwards opts.readdir to the WinGet package scan", () => {
  const home = "C:\\Users\\alex"
  const local = `${home}\\AppData\\Local`
  const pkg = `${local}\\Microsoft\\WinGet\\Packages\\vshulcz.deja-vu_abc\\deja.exe`
  const all = new Set([pkg])
  const got = resolveDeja(undefined, {
    env: { LOCALAPPDATA: local },
    home,
    platform: "win32",
    exists: (p) => all.has(p),
    readdir: () => ["vshulcz.deja-vu_abc"],
    bundledResolve: noBundle,
  })
  assert.equal(got, pkg)
})

test("the prompt cache tolerates a UTF-8 BOM", () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-pi-bom-"))
  const file = join(dir, "cache.json")
  const prev = process.env.DEJA_PROMPT_CACHE_FILE
  process.env.DEJA_PROMPT_CACHE_FILE = file
  try {
    const body = { version: 1, sessions: { s1: { epoch: 4, updatedAt: 1, recalled: {}, repairs: {}, told: true, empties: 0 } } }
    writeFileSync(file, "\uFEFF" + JSON.stringify(body), "utf8")
    const { epoch, session } = createSessionStore("bom").read("s1")
    assert.equal(epoch, 4)
    assert.equal(session.told, true)
  } finally {
    if (prev === undefined) delete process.env.DEJA_PROMPT_CACHE_FILE
    else process.env.DEJA_PROMPT_CACHE_FILE = prev
    rmSync(dir, { recursive: true, force: true })
  }
})
