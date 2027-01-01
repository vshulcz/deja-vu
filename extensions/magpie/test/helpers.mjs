import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, existsSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
let DatabaseSync;
try {
  ({ DatabaseSync } = await import("node:sqlite"));
} catch {}
export const sqliteAvailable = typeof DatabaseSync === "function";
export { DatabaseSync };

export const FAKE_HOOK = `const fs = require("fs");
let input = "";
process.stdin.on("data", (d) => { input += d; });
process.stdin.on("end", () => {
  const log = process.env.FAKE_DEJA_LOG;
  if (log) fs.appendFileSync(log, JSON.stringify({ argv: process.argv.slice(2), input }) + "\\n");
  const out = process.env.FAKE_DEJA_OUT || "";
  const delay = Number(process.env.FAKE_DEJA_DELAY_MS || 0);
  if (delay > 0) setTimeout(() => process.stdout.write(out), delay);
  else process.stdout.write(out);
});`;

export function makeTempRoot(prefix = "deja-pid-test-") {
  return mkdtempSync(join(tmpdir(), prefix));
}

export function createPidDb(dbPath, projects = [], sessions = []) {
  if (!DatabaseSync) throw new Error("node:sqlite unavailable");
  mkdirSync(dirname(dbPath), { recursive: true });
  const db = new DatabaseSync(dbPath);
  db.exec(
    "CREATE TABLE projects(id INTEGER PRIMARY KEY, path TEXT NOT NULL);" +
      "CREATE TABLE sessions(id TEXT PRIMARY KEY, project_id INTEGER, deleted_at INTEGER);",
  );
  const addProject = db.prepare("INSERT INTO projects(id, path) VALUES(?, ?)");
  for (const [id, path] of projects) addProject.run(id, path);
  const addSession = db.prepare("INSERT INTO sessions(id, project_id, deleted_at) VALUES(?, ?, ?)");
  for (const [id, projectId, deletedAt = null] of sessions) addSession.run(id, projectId, deletedAt);
  return db;
}

export function setupFakeHook(binDir) {
  mkdirSync(binDir, { recursive: true });
  writeFileSync(join(binDir, "hook-prompt"), FAKE_HOOK);
}

export function writeStorageConfig(appdata, dataDir) {
  mkdirSync(join(appdata, "PI-Desktop"), { recursive: true });
  writeFileSync(join(appdata, "PI-Desktop", "storage-location.json"), JSON.stringify({ version: 1, roots: { data: dataDir } }));
}

export function readInvocations(logFile) {
  if (!existsSync(logFile)) return [];
  return readFileSync(logFile, "utf8")
    .trim()
    .split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line));
}

export function clearFile(file) {
  writeFileSync(file, "");
}
export function cleanup(root) {
  try {
    rmSync(root, { recursive: true, force: true });
  } catch {}
}
