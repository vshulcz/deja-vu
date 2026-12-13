import { test } from "node:test"
import assert from "node:assert/strict"
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, win32 } from "node:path"
import { mcpWired, resolveDeja, stripJSONComments, wellKnown } from "../lib.mjs"

const home = "C:\\Users\\alex"
const local = "C:\\Users\\alex\\AppData\\Local"
const none = () => {
  throw new Error("ENOENT")
}
const noBundle = () => {
  throw new Error("not installed")
}

test("a BOM-prefixed openclaw.json with comments still counts as wired", () => {
  const root = mkdtempSync(join(tmpdir(), "deja-claw-bom-"))
  try {
    const file = join(root, "openclaw.json")
    const body = '// written by a Windows editor\n{"mcp":{"servers":{"deja":{"command":"deja","args":["mcp"]}}}}\n'
    writeFileSync(file, Buffer.concat([Buffer.from([0xef, 0xbb, 0xbf]), Buffer.from(body, "utf8")]))
    // index.mjs reads the config this way, and Node keeps the BOM.
    const text = readFileSync(file, "utf8")
    assert.equal(text.charCodeAt(0), 0xfeff)
    assert.equal(mcpWired(text), true)
  } finally {
    rmSync(root, { recursive: true, force: true })
  }
})

test("only a leading BOM is stripped; one inside a string survives", () => {
  assert.equal(stripJSONComments('\uFEFF/* c */{"a":"\uFEFFx"}'), '{"a":"\uFEFFx"}')
  assert.equal(mcpWired('\uFEFF{"mcp":{"servers":{"other":{}}}}'), false)
})

test("WinGet Links is probed", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local }, none)
  assert.ok(got.includes("C:\\Users\\alex\\AppData\\Local\\Microsoft\\WinGet\\Links\\deja.exe"))
})

test("WinGet packages are searched one level deep, only deja-named, bounded", () => {
  const names = ["Other.Tool_x", ...Array.from({ length: 30 }, (_, i) => `vshulcz.deja-vu_${String(i).padStart(2, "0")}`)]
  let root = ""
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local }, (dir) => {
    root = dir
    return names
  })
  assert.equal(root, "C:\\Users\\alex\\AppData\\Local\\Microsoft\\WinGet\\Packages")
  const pkgs = got.filter((p) => p.includes("\\Packages\\"))
  assert.equal(pkgs.length, 20)
  assert.equal(pkgs[0], "C:\\Users\\alex\\AppData\\Local\\Microsoft\\WinGet\\Packages\\vshulcz.deja-vu_00\\deja.exe")
  assert.ok(pkgs.every((p) => p.endsWith("\\deja.exe") && !p.includes("Other.Tool")))
})

test("an unreadable WinGet Packages directory adds nothing", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local }, none)
  assert.ok(!got.some((p) => p.includes("\\Packages\\")))
})

test("SCOOP is probed first and USERPROFILE scoop is the fallback", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local, SCOOP: "D:\\scoop", USERPROFILE: "C:\\Users\\bob" }, none)
  assert.ok(got.includes("D:\\scoop\\shims\\deja.exe"))
  assert.ok(got.includes("C:\\Users\\bob\\scoop\\shims\\deja.exe"))
  assert.ok(got.indexOf("D:\\scoop\\shims\\deja.exe") < got.indexOf("C:\\Users\\bob\\scoop\\shims\\deja.exe"))
  const fallback = wellKnown(home, "win32", { LOCALAPPDATA: local }, none)
  assert.ok(fallback.includes("C:\\Users\\alex\\scoop\\shims\\deja.exe"))
  assert.ok(!fallback.some((p) => p.startsWith("\\shims") || p.startsWith("shims")))
})

test("Cargo's bin is probed on Windows, under the home and USERPROFILE", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local, USERPROFILE: "C:\\Users\\bob" }, none)
  assert.ok(got.includes("C:\\Users\\alex\\.cargo\\bin\\deja.exe"))
  assert.ok(got.includes("C:\\Users\\bob\\.cargo\\bin\\deja.exe"))
  const custom = wellKnown(home, "win32", { LOCALAPPDATA: local, CARGO_HOME: "D:\\cargo" }, none)
  assert.ok(custom.includes("D:\\cargo\\bin\\deja.exe"))
})

test("Cargo and Linuxbrew are probed off Windows", () => {
  // Off Windows, home-relative paths are joined with the host's separator.
  const got = wellKnown("/home/alex", "linux", {})
  assert.ok(got.includes(join("/home/alex", ".cargo", "bin", "deja")))
  assert.ok(got.includes("/home/linuxbrew/.linuxbrew/bin/deja"))
  const custom = wellKnown("/home/alex", "linux", { CARGO_HOME: "/opt/cargo" })
  assert.ok(custom.includes(join("/opt/cargo", "bin", "deja")))
})

test("no candidate is listed twice when USERPROFILE is the home", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local, USERPROFILE: home }, none)
  assert.equal(new Set(got).size, got.length)
})

test("resolveDeja keeps setting, DEJA_BIN and PATH ahead of Scoop, WinGet and Cargo", () => {
  const links = "C:\\Users\\alex\\AppData\\Local\\Microsoft\\WinGet\\Links\\deja.exe"
  const shim = "C:\\Users\\alex\\scoop\\shims\\deja.exe"
  const cargo = "C:\\Users\\alex\\.cargo\\bin\\deja.exe"
  const onPath = win32.join("C:\\bin", "deja.exe")
  const override = "C:\\custom\\deja.exe"
  const setting = "C:\\from-config\\deja.exe"
  const all = new Set([links, shim, cargo, onPath, override, setting])
  const base = { home, platform: "win32", exists: (p) => all.has(p), bundledResolve: noBundle }
  const env = { LOCALAPPDATA: local, PATH: "C:\\bin" }
  assert.equal(resolveDeja(setting, { ...base, env: { ...env, DEJA_BIN: override } }), setting)
  assert.equal(resolveDeja(undefined, { ...base, env: { ...env, DEJA_BIN: override } }), override)
  assert.equal(resolveDeja(undefined, { ...base, env }), onPath)
  assert.equal(resolveDeja(undefined, { ...base, env: { LOCALAPPDATA: local } }), cargo)
  all.delete(cargo)
  assert.equal(resolveDeja(undefined, { ...base, env: { LOCALAPPDATA: local } }), shim)
  all.delete(shim)
  assert.equal(resolveDeja(undefined, { ...base, env: { LOCALAPPDATA: local } }), links)
})

test("resolveDeja finds Linuxbrew and Cargo only after PATH", () => {
  const brew = "/home/linuxbrew/.linuxbrew/bin/deja"
  const cargo = join("/home/alex", ".cargo", "bin", "deja")
  const onPath = join("/usr/opt/bin", "deja")
  const all = new Set([brew, cargo, onPath])
  const base = { home: "/home/alex", platform: "linux", exists: (p) => all.has(p), bundledResolve: noBundle }
  assert.equal(resolveDeja(undefined, { ...base, env: { PATH: "/usr/opt/bin" } }), onPath)
  assert.equal(resolveDeja(undefined, { ...base, env: { PATH: "" } }), brew)
  all.delete(brew)
  assert.equal(resolveDeja(undefined, { ...base, env: { PATH: "" } }), cargo)
})
