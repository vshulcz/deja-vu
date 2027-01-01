// Local PID project lookup; no prompt-derived paths or global recall.
import { homedir } from "node:os";
import { dirname, join, isAbsolute, parse, resolve, win32 } from "node:path";
import { existsSync, lstatSync, readFileSync, statSync } from "node:fs";

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const QUERY = "SELECT p.path AS path FROM sessions s JOIN projects p ON p.id = s.project_id WHERE s.id = ? AND s.deleted_at IS NULL LIMIT 1";

function safeDir(path) {
  if (typeof path !== "string" || !path || path.includes("\0")) return false;
  if (!isAbsolute(path) || /^[\\/]{2}/.test(path)) return false;
  if (process.platform === "win32" && !/^[A-Za-z]:[\\/]/.test(path)) return false;
  if (path.split(/[\\/]+/).some((s) => s === "." || s === "..")) return false;
  try {
    const normalized = resolve(path);
    return normalized !== parse(normalized).root && statSync(path).isDirectory();
  } catch {
    return false;
  }
}

function pidDatabase(home = homedir(), env = process.env) {
  const fromEnv = (key, sessionsDir) => {
    const raw = env[key];
    if (typeof raw !== "string" || !raw) return undefined;
    if (!safeDir(raw)) return "";
    const base = sessionsDir ? dirname(raw.replace(/[\\/]+$/, "")) : raw;
    return safeDir(base) ? join(base, "pi.sqlite") : "";
  };
  const sessionsRoot = fromEnv("DEJA_PI_DESKTOP_ROOT", true);
  if (sessionsRoot !== undefined) return sessionsRoot;
  const dataRoot = fromEnv("PI_DESKTOP_DATA_DIR", false);
  if (dataRoot !== undefined) return dataRoot;
  const configRoot = process.platform === "win32"
    ? env.APPDATA || join(home, "AppData", "Roaming")
    : process.platform === "darwin"
      ? join(home, "Library", "Application Support")
      : env.XDG_CONFIG_HOME && isAbsolute(env.XDG_CONFIG_HOME) ? env.XDG_CONFIG_HOME : join(home, ".config");
  const config = join(configRoot, "PI-Desktop", "storage-location.json");
  if (!existsSync(config)) return join(home, ".pi-desktop", "pi.sqlite");
  try {
    const stat = lstatSync(config);
    if (!stat.isFile() || stat.size > 1024 * 1024) return "";
    const raw = readFileSync(config, "utf8");
    if (Buffer.byteLength(raw, "utf8") > 1024 * 1024) return "";
    const pointer = JSON.parse(raw.replace(/^\uFEFF/, ""));
    const data = pointer?.version === 1 ? pointer?.roots?.data : "";
    return safeDir(data) ? join(data, "pi.sqlite") : "";
  } catch {
    return "";
  }
}

const isBun = typeof process.versions.bun === "string";
let sqliteLoader;
async function loadSqlite() {
  if (sqliteLoader === undefined) {
    try {
      sqliteLoader = isBun ? (await import("bun:sqlite")).Database : (await import("node:sqlite")).DatabaseSync;
    } catch {
      sqliteLoader = null;
    }
  }
  return sqliteLoader;
}

async function openSqlite(file) {
  const Db = await loadSqlite();
  if (!Db) return null;
  let db;
  try {
    db = isBun ? new Db(file, { readonly: true, create: false }) : new Db(file, { readOnly: true });
    db.exec("PRAGMA query_only=ON; PRAGMA busy_timeout=0;");
    return isBun
      ? { db, get: (sql, id) => db.query(sql).get(id) }
      : { db, get: (sql, id) => db.prepare(sql).get(id) };
  } catch {
    try { db?.close(); } catch {}
    return null;
  }
}

export async function pidProjectCwd(ctx, opts = {}) {
  if (String(ctx?.agent || "").trim().toLowerCase() !== "pi-desktop") return "";
  if (ctx.origin !== "local" && ctx.origin !== "magpie-key") return "";
  if (typeof ctx.session !== "string" || !UUID.test(ctx.session)) return "";
  let handle;
  try {
    const file = opts.database || pidDatabase(opts.home, opts.env);
    if (!file || !existsSync(file)) return "";
    handle = await openSqlite(file);
    if (!handle) return "";
    const path = handle.get(QUERY, ctx.session)?.path;
    return safeDir(path) ? path : "";
  } catch {
    return "";
  } finally {
    try { handle?.db?.close(); } catch {}
  }
}

const normDir = (value) =>
  win32
    .normalize(String(value).trim().replace(/^"(.*)"$/, "$1").replace(/\//g, "\\"))
    .replace(/\\+$/, "")
    .toLowerCase();

// The Go binary locates `sqlite3` via PATH on Windows; expose ~/.local/bin to
// the PID Deja child only when sqlite3.exe is a regular file there.
export function pidDejaEnv(ctx, opts = {}) {
  if ((opts.platform ?? process.platform) !== "win32") return undefined;
  if (String(ctx?.agent || "").trim().toLowerCase() !== "pi-desktop") return undefined;
  if (ctx?.origin !== "local" && ctx?.origin !== "magpie-key") return undefined;
  const dir = win32.join(opts.home ?? homedir(), ".local", "bin");
  try {
    if (!statSync(win32.join(dir, "sqlite3.exe")).isFile()) return undefined;
  } catch {
    return undefined;
  }
  const env = opts.env ?? process.env;
  const keys = Object.keys(env).filter((k) => k.toLowerCase() === "path");
  const raw = keys.map((k) => env[k] || "").join(";");
  if (raw.split(";").some((entry) => entry.trim() && normDir(entry) === normDir(dir))) return undefined;
  const next = { ...env };
  for (const k of keys) delete next[k];
  next[keys[0] || "PATH"] = raw ? `${raw}${raw.endsWith(";") ? "" : ";"}${dir}` : dir;
  return next;
}
