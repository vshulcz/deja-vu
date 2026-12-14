import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { createHash } from "node:crypto"
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, join, resolve, win32 } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"

import { resolveDeja, wellKnown } from "../lib.mjs"

const home = "C:\\Users\\alex"
const local = "D:\\LocalAppData"
const noPackages = () => []
const limit = 32 * 1024 * 1024
const launcher = fileURLToPath(new URL("../hooks/recall.mjs", import.meta.url))

test("Windows discovery uses the injected environment", () => {
  const profile = "C:\\Users\\profile"
  const paths = wellKnown(home, "win32", { LOCALAPPDATA: local, USERPROFILE: profile, SCOOP: "D:\\Scoop" }, noPackages)
  for (const expected of [
    win32.join(local, "Programs", "deja", "deja.exe"),
    win32.join(profile, "go", "bin", "deja.exe"),
    win32.join(profile, ".cargo", "bin", "deja.exe"),
    "D:\\Scoop\\shims\\deja.exe",
    win32.join(profile, "scoop", "shims", "deja.exe"),
    win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe"),
  ]) assert.ok(paths.includes(expected), `missing ${expected}`)
  assert.equal(paths[0], win32.join(local, "deja", "bin", "deja.exe"))
  assert.equal(paths[1], win32.join(home, ".local", "bin", "deja.exe"))
})

test("Windows defaults include Scoop without an empty root", () => {
  const paths = wellKnown(home, "win32", {}, noPackages)
  assert.ok(paths.includes(win32.join(home, "AppData", "Local", "Programs", "deja", "deja.exe")))
  assert.ok(paths.includes(win32.join(home, "scoop", "shims", "deja.exe")))
  assert.ok(!paths.includes("\\shims\\deja.exe"))
})

test("WinGet package lookup is deterministic and bounded to 20 deja packages", () => {
  const names = ["Other.Tool_x", ...Array.from({ length: 30 }, (_, i) => `vshulcz.deja-vu_${String(i).padStart(2, "0")}`).reverse()]
  const root = win32.join(local, "Microsoft", "WinGet", "Packages")
  const list = (directory) => { assert.equal(directory, root); return names }
  const packages = wellKnown(home, "win32", { LOCALAPPDATA: local }, list).filter((p) => p.includes("\\Packages\\"))
  assert.equal(packages.length, 20)
  assert.equal(packages[0], win32.join(root, "vshulcz.deja-vu_00", "deja.exe"))
  assert.equal(packages[19], win32.join(root, "vshulcz.deja-vu_19", "deja.exe"))
  assert.ok(packages.every((p) => !p.includes("Other.Tool")))
  const executable = packages[0]
  assert.equal(resolveDeja({ LOCALAPPDATA: local }, home, (p) => p === executable, "win32", list), executable)
})

test("unreadable WinGet packages leave other install paths usable", () => {
  const executable = win32.join(home, "scoop", "shims", "deja.exe")
  assert.equal(resolveDeja({}, home, (p) => p === executable, "win32", () => { throw new Error("EACCES") }), executable)
})

test("explicit binary and PATH win before automatic install paths", () => {
  const explicit = "C:\\custom\\deja.exe"
  const onPath = "C:\\bin\\deja.exe"
  const installed = win32.join(local, "deja", "bin", "deja.exe")
  const available = new Set([explicit, onPath, installed])
  const env = { LOCALAPPDATA: local, Path: '"C:\\bin";C:\\other', DEJA_BIN: explicit }
  const exists = (p) => available.has(p)
  assert.equal(resolveDeja(env, home, exists, "win32", noPackages), explicit)
  assert.equal(resolveDeja({ ...env, DEJA_BIN: "missing" }, home, exists, "win32", noPackages), onPath)
  assert.equal(resolveDeja({ LOCALAPPDATA: local }, home, exists, "win32", noPackages), installed)
  assert.equal(resolveDeja({}, home, () => false, "win32", noPackages), "deja.exe")
})

test("Unix discovery includes Cargo and Linuxbrew and preserves PATH precedence", () => {
  const paths = wellKnown("/home/alex", "linux", {}, noPackages)
  assert.ok(paths.includes("/home/alex/.cargo/bin/deja"))
  assert.ok(paths.includes("/home/linuxbrew/.linuxbrew/bin/deja"))
  assert.equal(resolveDeja({ PATH: "/custom/bin:/usr/bin" }, "/home/alex", () => true, "linux", noPackages), "/custom/bin/deja")
  assert.equal(resolveDeja({}, "/home/alex", () => false, "linux", noPackages), "deja")
})

function fixture(t, mode, size = 0, unicode = false, keepAlive = false) {
  const dir = mkdtempSync(join(tmpdir(), "deja-grok-bounds-"))
  const pidFile = join(dir, "child.pid")
  const parents = []
  const ownHome = join(dir, "home")
  mkdirSync(ownHome)
  writeFileSync(join(dir, "package.json"), '{"type":"commonjs"}')
  writeFileSync(join(dir, "hook-prompt"), `
    const fs = require("node:fs")
    fs.writeFileSync(process.env.TEST_DEJA_PID, String(process.pid))
    let inputBytes = 0
    process.stdin.on("data", chunk => { inputBytes += chunk.length })
    process.stdin.on("end", () => {
      if (process.env.TEST_DEJA_MODE === "count") {
        process.stdout.write(JSON.stringify({ bytes: inputBytes }))
      } else {
        const size = Number(process.env.TEST_DEJA_SIZE)
        const data = process.env.TEST_DEJA_UNICODE === "1"
          ? Buffer.from("界".repeat(Math.ceil(size / 3)))
          : Buffer.alloc(size, "x")
        if (process.env.TEST_DEJA_KEEP_ALIVE === "1") setInterval(() => {}, 1000)
        process.stdout.write(data)
      }
    })
  `)
  t.after(() => {
    for (const parent of parents) if (parent.exitCode === null && parent.signalCode === null) parent.kill("SIGKILL")
    if (existsSync(pidFile)) {
      try { process.kill(Number(readFileSync(pidFile, "utf8")), "SIGKILL") } catch (error) { if (error.code !== "ESRCH") throw error }
    }
    assert.equal(dirname(dir), resolve(tmpdir()))
    rmSync(dir, { recursive: true, force: true })
  })
  return {
    dir, pidFile, parents,
    env: { ...process.env, NODE_OPTIONS: "", HOME: ownHome, USERPROFILE: ownHome, GROK_HOME: join(dir, "grok"), DEJA_BIN: process.execPath,
      TEST_DEJA_PID: pidFile, TEST_DEJA_MODE: mode, TEST_DEJA_SIZE: String(size), TEST_DEJA_UNICODE: unicode ? "1" : "0", TEST_DEJA_KEEP_ALIVE: keepAlive ? "1" : "0" },
  }
}

function runHook(f, input, leaveOpen = false) {
  return new Promise((resolveResult, reject) => {
    const parent = spawn(process.execPath, [launcher], { cwd: f.dir, env: f.env, windowsHide: true, stdio: ["pipe", "pipe", "pipe"] })
    f.parents.push(parent)
    let bytes = 0, prefix = "", errors = ""
    const hash = createHash("sha256")
    const timer = setTimeout(() => { parent.kill("SIGKILL"); reject(new Error("hook did not finish promptly")) }, 10000)
    parent.stdout.on("data", (chunk) => { bytes += chunk.length; hash.update(chunk); if (prefix.length < 1024) prefix += chunk.toString("utf8").slice(0, 1024 - prefix.length) })
    parent.stderr.on("data", (chunk) => { errors += chunk.toString("utf8") })
    parent.stdin.on("error", () => {})
    parent.on("error", (error) => { clearTimeout(timer); reject(error) })
    parent.on("close", (code, signal) => { clearTimeout(timer); resolveResult({ code, signal, bytes, prefix, errors, digest: hash.digest("hex") }) })
    if (leaveOpen) parent.stdin.write(input)
    else parent.stdin.end(input)
  })
}

test("ordinary hook input reaches the child intact", async (t) => {
  const f = fixture(t, "count")
  const input = Buffer.from('{"prompt":"界"}')
  const result = await runHook(f, input)
  assert.equal(result.code, 0)
  assert.deepEqual(JSON.parse(result.prefix), { bytes: input.length })
  assert.equal(result.errors, "")
})

test("exactly 32 MiB of stdin is accepted", async (t) => {
  const f = fixture(t, "count")
  const input = Buffer.concat([Buffer.from("界".repeat(Math.floor(limit / 3))), Buffer.from("ab")])
  assert.equal(input.length, limit)
  const result = await runHook(f, input)
  assert.equal(result.code, 0)
  assert.deepEqual(JSON.parse(result.prefix), { bytes: limit })
})

test("oversized stdin exits silently without waiting for EOF or spawning a child", async (t) => {
  const f = fixture(t, "count")
  const result = await runHook(f, Buffer.alloc(limit + 1, "a"), true)
  assert.equal(result.code, 0)
  assert.equal(result.bytes, 0)
  assert.equal(result.errors, "")
  assert.equal(existsSync(f.pidFile), false)
})

test("the stdin limit counts UTF-8 bytes rather than characters", async (t) => {
  const f = fixture(t, "count")
  const input = Buffer.from("界".repeat(Math.floor(limit / 3) + 1))
  const result = await runHook(f, input)
  assert.equal(result.code, 0)
  assert.equal(result.bytes, 0)
  assert.equal(existsSync(f.pidFile), false)
})

test("exactly 32 MiB of stdout is passed through intact", async (t) => {
  const f = fixture(t, "output", limit)
  const result = await runHook(f, Buffer.from("payload"))
  assert.equal(result.code, 0)
  assert.equal(result.bytes, limit)
  assert.equal(result.digest, createHash("sha256").update(Buffer.alloc(limit, "x")).digest("hex"))
})

test("oversized stdout kills a live child and discards all output", async (t) => {
  const f = fixture(t, "output", limit + 1, false, true)
  const result = await runHook(f, Buffer.from("payload"))
  assert.equal(result.code, 0)
  assert.equal(result.bytes, 0)
  assert.equal(result.errors, "")
  const pid = Number(readFileSync(f.pidFile, "utf8"))
  assert.throws(() => process.kill(pid, 0), { code: "ESRCH" })
})

test("the stdout limit counts UTF-8 bytes rather than characters", async (t) => {
  const f = fixture(t, "output", limit + 1, true)
  const result = await runHook(f, Buffer.from("payload"))
  assert.equal(result.code, 0)
  assert.equal(result.bytes, 0)
  assert.equal(result.errors, "")
})
