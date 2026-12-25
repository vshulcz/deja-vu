"use strict";

const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

function isExecutableFile(p, platform = process.platform) {
  try {
    if (!fs.statSync(p).isFile()) return false;
    if (platform !== "win32") fs.accessSync(p, fs.constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

function findOnPath(env = process.env, platform = process.platform, exists = isExecutableFile) {
  const pathKey = Object.keys(env || {}).find((k) => k.toLowerCase() === "path");
  const raw = (pathKey ? env[pathKey] : "") || "";
  if (!raw) return null;
  const sep = platform === "win32" ? ";" : ":";
  const exe = platform === "win32" ? "deja.exe" : "deja";
  const exts =
    platform === "win32"
      ? (env?.PATHEXT || ".EXE;.CMD;.BAT;.COM")
          .split(";")
          .map((e) => e.trim().toLowerCase())
          .filter(Boolean)
      : [""];

  for (const dir of raw.split(sep)) {
    const clean = dir.trim().replace(/^"(.*)"$/, "$1");
    if (!clean) continue;
    if (platform === "win32") {
      const exact = path.join(clean, exe);
      if (exists(exact, platform)) return exact;
      for (const ext of exts) {
        if (ext === ".exe") continue;
        const candidate = path.join(clean, `deja${ext}`);
        if (exists(candidate, platform)) return candidate;
      }
    } else {
      const candidate = path.join(clean, exe);
      if (exists(candidate, platform)) return candidate;
    }
  }
  return null;
}

function wellKnown(home = os.homedir(), platform = process.platform, env = process.env) {
  if (platform === "win32") {
    const local = (env && env.LOCALAPPDATA) || path.win32.join(home, "AppData", "Local");
    const scoop = typeof env?.SCOOP === "string" ? env.SCOOP.trim() : "";
    const candidates = [
      path.win32.join(local, "deja", "bin", "deja.exe"),
      path.win32.join(local, "Programs", "deja", "deja.exe"),
      path.win32.join(local, "Microsoft", "WinGet", "Links", "deja.exe"),
      ...(scoop ? [path.win32.join(scoop, "shims", "deja.exe")] : []),
      path.win32.join(home, "scoop", "shims", "deja.exe"),
      path.win32.join(home, ".local", "bin", "deja.exe"),
      path.win32.join(home, "go", "bin", "deja.exe"),
      path.win32.join(home, ".cargo", "bin", "deja.exe"),
    ];

    const seen = new Set();
    return candidates.filter((candidate) => {
      const normalized = path.win32.normalize(candidate).toLowerCase();
      if (seen.has(normalized)) return false;
      seen.add(normalized);
      return true;
    });
  }

  return [
    path.join(home, ".local", "bin", "deja"),
    path.join(home, ".config", "deja", "bin", "deja-hook"),
    path.join(home, ".cargo", "bin", "deja"),
    "/home/linuxbrew/.linuxbrew/bin/deja",
    "/opt/homebrew/bin/deja",
    "/usr/local/bin/deja",
    "/usr/bin/deja",
    path.join(home, "go", "bin", "deja"),
  ];
}

function resolveDejaBinary(opts = {}) {
  const env = opts.env ?? process.env;
  const home = opts.home ?? os.homedir();
  const platform = opts.platform ?? process.platform;
  const exists = opts.exists ?? isExecutableFile;
  const exe = platform === "win32" ? "deja.exe" : "deja";
  const envBin = typeof env?.DEJA_BIN === "string" ? env.DEJA_BIN.trim() : "";

  if (envBin) {
    if (envBin.includes("/") || envBin.includes("\\")) {
      if (exists(envBin, platform)) return envBin;
    } else {
      return envBin;
    }
  }

  const fromPath = findOnPath(env, platform, exists);
  if (fromPath) return fromPath;

  for (const candidate of wellKnown(home, platform, env)) {
    if (exists(candidate, platform)) return candidate;
  }
  return exe;
}

function formatStatsCommand(bin, platform = process.platform) {
  const target = bin || (platform === "win32" ? "deja.exe" : "deja");
  if (platform === "win32") {
    if (/[\s"]/.test(target)) {
      return `"${target.replace(/"/g, '\\"')}" stats`;
    }
    return `${target} stats`;
  }
  if (!/^[A-Za-z0-9_./:-]+$/.test(target)) {
    return `'${target.replace(/'/g, "'\\''")}' stats`;
  }
  return `${target} stats`;
}

module.exports = {
  findOnPath,
  formatStatsCommand,
  isExecutableFile,
  resolveDejaBinary,
  wellKnown,
};
