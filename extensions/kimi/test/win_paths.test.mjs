import { test } from "node:test"
import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, dirname } from "node:path"
import { fileURLToPath } from "node:url"
import { resolveDeja, wellKnown } from "../lib.mjs"

const home = "C:\\Users\\alex"
const local = "C:\\Users\\alex\\AppData\\Local"
const none = () => {
  throw new Error("ENOENT")
}

test("WinGet Links is probed", () => {
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local }, none)
  assert.ok(got.includes(`${local}\\Microsoft\\WinGet\\Links\\deja.exe`))
  assert.ok(got.includes(`${local}\\Programs\\deja\\deja.exe`))
  assert.ok(got.includes(`${home}\\go\\bin\\deja.exe`))
  assert.ok(got.includes(`${home}\\.cargo\\bin\\deja.exe`))
})

test("WinGet packages are searched one level deep, only deja-named, bounded", () => {
  const names = ["Other.Tool_x", ...Array.from({ length: 30 }, (_, i) => `vshulcz.deja-vu_${i}`)]
  const root = `${local}\\Microsoft\\WinGet\\Packages`
  const got = wellKnown(home, "win32", { LOCALAPPDATA: local }, (directory) => directory === root ? names : [])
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
})

test("Linuxbrew and Cargo are probed on unix", () => {
  const got = wellKnown("/home/x", "linux", {}, none)
  assert.ok(got.includes("/home/linuxbrew/.linuxbrew/bin/deja"))
  assert.ok(got.includes(join("/home/x", ".cargo", "bin", "deja")))
})

test("resolveDeja keeps DEJA_BIN ahead of the user's install, which beats WinGet", () => {
  const links = `${local}\\Microsoft\\WinGet\\Links\\deja.exe`
  const shim = `${home}\\scoop\\shims\\deja.exe`
  const own = `${local}\\deja\\bin\\deja.exe`
  const override = "C:\\custom\\deja.exe"
  const all = new Set([links, shim, own, override])
  const run = (env) => resolveDeja({ LOCALAPPDATA: local, ...env }, home, (p) => all.has(p), "win32", none)
  assert.equal(run({ DEJA_BIN: override }), override)
  assert.equal(run({}), own)
  all.delete(own)
  assert.equal(run({}), shim)
  all.delete(shim)
  assert.equal(run({}), links)
})

test("the hook exits 0 and prints nothing when stdin exceeds the cap", () => {
  const dir = mkdtempSync(join(tmpdir(), "kimi-cap-"))
  try {
    const script = join(dirname(fileURLToPath(import.meta.url)), "..", "hooks", "recall.mjs")
    const r = spawnSync(process.execPath, [script], {
      input: Buffer.alloc(33 * 1024 * 1024, "a"),
      env: { ...process.env, KIMI_CODE_HOME: dir, DEJA_BIN: join(dir, "missing") },
      maxBuffer: 1 << 20,
    })
    assert.equal(r.status, 0)
    assert.equal(r.stdout.length, 0)
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

test("the hook exits 0, prints nothing and kills the child when its stdout exceeds the cap", { skip: process.platform === "win32" }, () => {
  const dir = mkdtempSync(join(tmpdir(), "kimi-cap-"))
  try {
    const pidFile = join(dir, "pid")
    const bin = join(dir, "deja")
    writeFileSync(
      bin,
      `#!${process.execPath}\nconst fs = require("node:fs")\nprocess.on("SIGTERM", () => { fs.writeFileSync(${JSON.stringify(pidFile)}, "killed"); process.exit(0) })\n` +
        `const chunk = "a".repeat(1 << 20)\nlet n = 0\nconst w = () => { while (n < 40) { n++; if (!process.stdout.write(chunk)) return process.stdout.once("drain", w) } setInterval(() => {}, 1000) }\nw()\n`,
      { mode: 0o755 },
    )
    const script = join(dirname(fileURLToPath(import.meta.url)), "..", "hooks", "recall.mjs")
    const r = spawnSync(process.execPath, [script], {
      input: "{}",
      env: { ...process.env, KIMI_CODE_HOME: dir, DEJA_BIN: bin },
      maxBuffer: 1 << 20,
      timeout: 15000,
    })
    assert.equal(r.status, 0)
    assert.equal(r.stdout.length, 0)
    let killed = false
    for (let i = 0; i < 50 && !killed; i++) {
      killed = existsSync(pidFile)
      if (!killed) spawnSync(process.execPath, ["-e", "setTimeout(()=>{},100)"])
    }
    assert.equal(readFileSync(pidFile, "utf8"), "killed")
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})


test("Kimi WinGet follow-up finds nested binaries without unbounded recursion", () => {
  const root = `${local}\\Microsoft\\WinGet\\Packages`
  const pkg = `${root}\\vshulcz.deja-vu_source`
  const nested = `${pkg}\\deja-vu_windows_amd64\\deja.exe`
  const outsideLimit = `${pkg}\\release-29\\deja.exe`
  const readdir = (directory) => {
    if (directory === root) return [...Array.from({ length: 80 }, (_, i) => `Other.Tool_${i}`), "vshulcz.deja-vu_source"]
    if (directory === pkg) return ["deja-vu_windows_amd64", ...Array.from({ length: 30 }, (_, i) => `release-${String(i).padStart(2, "0")}`)]
    throw new Error("must not descend beyond extraction directories")
  }
  const env = { LOCALAPPDATA: local }
  assert.equal(resolveDeja(env, home, (p) => p === nested, "win32", readdir), nested)
  assert.equal(resolveDeja(env, home, (p) => p === outsideLimit, "win32", readdir), process.platform === "win32" ? "deja.exe" : "deja")
})

test("Kimi WinGet follow-up excludes deja-dup packages before the candidate cap", () => {
  const root = `${local}\\Microsoft\\WinGet\\Packages`
  const expected = `${root}\\vshulcz.deja-vu_source\\deja.exe`
  const unrelated = `${root}\\Other.deja-dup_00\\deja.exe`
  const names = [...Array.from({ length: 30 }, (_, i) => `Other.deja-dup_${String(i).padStart(2, "0")}`), "vshulcz.deja-vu_source"]
  const readdir = (directory) => directory === root ? names : []
  assert.equal(resolveDeja({ LOCALAPPDATA: local }, home, (p) => p === expected || p === unrelated, "win32", readdir), expected)
})

test("Kimi WinGet follow-up keeps a flat binary when package listing is unreadable", () => {
  const root = `${local}\\Microsoft\\WinGet\\Packages`
  const flat = `${root}\\vshulcz.deja-vu_source\\deja.exe`
  const readdir = (directory) => {
    if (directory === root) return ["vshulcz.deja-vu_source"]
    throw new Error("EACCES")
  }
  assert.equal(resolveDeja({ LOCALAPPDATA: local }, home, (p) => p === flat, "win32", readdir), flat)
})
