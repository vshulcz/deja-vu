#!/usr/bin/env node
// Runs one deja hook with Kimi's payload on stdin, the same hooks
// `deja install kimi-auto` writes into config.toml: the digest on the first
// prompt (hook-context --once), recall on every prompt (hook-prompt), and the
// compaction capture (hook-precompact --harness kimi), and the end of the
// session (hook-session-end, which drops its live stamp). The manifest names the
// subcommand; with none it is hook-prompt, which is what this file ran before
// it took arguments. Kimi appends a UserPromptSubmit hook's stdout to the
// turn's context, which is the whole mechanism — its structured output only
// carries permission decisions.
//
// Silence is the normal case. Nothing here may cost the user a turn: every
// failure exits 0 with no output, which Kimi treats as "nothing to add".

import { spawn } from "node:child_process"
import { hookArgs, installerOwns, resolveDeja } from "../lib.mjs"

const TIMEOUT_MS = 20000
const MAX_BYTES = 32 * 1024 * 1024

async function main() {
  // `deja install kimi-auto` writes the same hook into config.toml. Kimi runs
  // both, and the user would read the same recall twice, every prompt.
  if (installerOwns("hook")) return

  const payload = await readStdin()
  if (!payload.trim()) return

  const out = await run(resolveDeja(), hookArgs(process.argv.slice(2)), payload)
  if (out.trim()) process.stdout.write(out)
}

function readStdin() {
  return new Promise((resolve) => {
    let chunks = []
    let bytes = 0
    let settled = false
    const done = (value) => {
      if (settled) return
      settled = true
      chunks = []
      resolve(value)
    }
    if (process.stdin.isTTY) {
      done("")
      return
    }
    process.stdin.on("data", (chunk) => {
      if (settled) return
      bytes += chunk.length
      if (bytes > MAX_BYTES) {
        done("")
        process.stdin.destroy()
        return
      }
      chunks.push(chunk)
    })
    process.stdin.on("end", () => {
      if (!settled) done(Buffer.concat(chunks, bytes).toString("utf8"))
    })
    process.stdin.on("error", () => done(""))
  })
}

function run(bin, args, input) {
  return new Promise((resolve) => {
    let chunks = []
    let bytes = 0
    let settled = false
    let timer
    let child
    const done = (value) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      chunks = []
      resolve(value)
    }
    const abort = () => {
      if (settled) return
      done("")
      child.kill("SIGKILL")
      child.stdin.destroy()
      child.stdout.destroy()
    }
    try {
      child = spawn(bin, args, { windowsHide: true, stdio: ["pipe", "pipe", "ignore"] })
    } catch {
      done("")
      return
    }
    timer = setTimeout(abort, TIMEOUT_MS)
    child.stdout.on("data", (chunk) => {
      if (settled) return
      bytes += chunk.length
      if (bytes > MAX_BYTES) {
        abort()
        return
      }
      chunks.push(chunk)
    })
    child.stdout.on("error", abort)
    child.on("error", () => done(""))
    child.on("close", (code) => {
      if (!settled) done(code === 0 ? Buffer.concat(chunks, bytes).toString("utf8") : "")
    })
    child.stdin.on("error", () => {})
    child.stdin.end(input)
  })
}

// Let child handles close after termination before the hook exits.
main().catch(() => {})
