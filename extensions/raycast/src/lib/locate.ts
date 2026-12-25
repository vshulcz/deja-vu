import fs from "node:fs";
import os from "node:os";
import path from "node:path";

export function expandTilde(p: string, home = os.homedir()): string {
  let trimmed = (p || "").trim();
  if (trimmed.length >= 2 && (trimmed[0] === '"' || trimmed[0] === "'") && trimmed[trimmed.length - 1] === trimmed[0]) {
    trimmed = trimmed.slice(1, -1).trim();
  }
  if (trimmed === "~") return home;
  if (trimmed.startsWith("~/") || trimmed.startsWith("~\\")) {
    return path.join(home, trimmed.slice(2));
  }
  return trimmed;
}

// isExecutableFile is the default discovery check: a regular file the current
// user may run. Windows has no execute bit, so only the file check applies there.
export function isExecutableFile(p: string, platform: NodeJS.Platform = process.platform): boolean {
  try {
    if (!fs.statSync(p).isFile()) return false;
    if (platform !== "win32") fs.accessSync(p, fs.constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

export function locateDeja(
  preferredPath?: string,
  envPath = process.env.PATH || "",
  home = os.homedir(),
  isFile: (p: string) => boolean = isExecutableFile,
  dejaBin: string | undefined = process.env.DEJA_BIN,
): string | null {
  const candidates: string[] = [];
  if (preferredPath && preferredPath.trim()) {
    candidates.push(expandTilde(preferredPath, home));
  }
  if (dejaBin && dejaBin.trim()) {
    candidates.push(expandTilde(dejaBin, home));
  }
  for (const dir of envPath.split(path.delimiter).filter(Boolean)) {
    candidates.push(path.join(dir, "deja"));
  }
  candidates.push(
    "/opt/homebrew/bin/deja",
    "/usr/local/bin/deja",
    "/opt/local/bin/deja",
    path.join(home, ".local", "bin", "deja"),
    path.join(home, "go", "bin", "deja"),
    path.join(home, ".cargo", "bin", "deja"),
  );
  for (const c of candidates) {
    if (isFile(c)) return c;
  }
  return null;
}
