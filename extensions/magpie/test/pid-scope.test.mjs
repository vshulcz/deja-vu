import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, parse } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { spawnSync } from "node:child_process";
import { pidProjectCwd } from "../pid-scope.mjs";
import { DatabaseSync, cleanup, createPidDb, makeTempRoot, sqliteAvailable } from "./helpers.mjs";

const root = makeTempRoot("deja-pid-unit-");
after(() => cleanup(root));
const uid = (n) => `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`;
const ctx = (session, overrides = {}) => ({ agent: "pi-desktop", origin: "local", session, ...overrides });
function caseDir(name) {
  const dir = join(root, name);
  mkdirSync(dir, { recursive: true });
  return dir;
}
function projectDir(dir, name) {
  const path = join(dir, name);
  mkdirSync(path, { recursive: true });
  return path;
}
function sha256File(file) {
  return createHash("sha256").update(readFileSync(file)).digest("hex");
}

test("known local and magpie-key sessions resolve to an existing project directory", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("known");
  const a = projectDir(dir, "A");
  const b = projectDir(dir, "B");
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(dbPath, [[1, a], [2, b]], [[uid(1), 1], [uid(2), 2]]).close();
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: dbPath }), a);
  assert.equal(await pidProjectCwd(ctx(uid(2), { origin: "magpie-key" }), { database: dbPath }), b);
  assert.equal(await pidProjectCwd(ctx(uid(1), { agent: " PI-Desktop " }), { database: dbPath }), a);
});

test("unknown, deleted, orphaned and invalid sessions are skipped", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("sessions");
  const a = projectDir(dir, "A");
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(
    dbPath,
    [[1, a]],
    [[uid(1), 1], [uid(2), 1, 123], [uid(3), null], [uid(4), 999]],
  ).close();
  for (const session of [uid(9), uid(2), uid(3), uid(4)]) {
    assert.equal(await pidProjectCwd(ctx(session), { database: dbPath }), "");
  }
  for (const session of [undefined, "", "not-a-uuid", `${uid(1)} OR 1=1`, `pi-desktop:${uid(1)}`, `{${uid(1)}}`]) {
    assert.equal(await pidProjectCwd(ctx(session), { database: dbPath }), "");
  }
});

test("remote origins and non-PID agents are rejected", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("origin");
  const a = projectDir(dir, "A");
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(dbPath, [[1, a]], [[uid(1), 1]]).close();
  for (const origin of ["remote", "gateway-key", undefined, "other"]) {
    assert.equal(await pidProjectCwd(ctx(uid(1), { origin }), { database: dbPath }), "");
  }
  for (const agent of ["codex", "pi-cli", "", "pi-desktop-other"]) {
    assert.equal(await pidProjectCwd(ctx(uid(1), { agent }), { database: dbPath }), "");
  }
});

test("invalid, missing, root, network and non-directory project paths are rejected", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("paths");
  const filePath = join(dir, "file.txt");
  writeFileSync(filePath, "fixture");
  const network = process.platform === "win32" ? "\\\\server\\share\\project" : "//server/share/project";
  const rootPath = parse(process.cwd()).root;
  const rootRelative = process.platform === "win32" ? "\\root-relative" : "relative-two";
  const paths = [
    "relative/project",
    join(dir, "missing"),
    rootPath,
    network,
    filePath,
    "",
    rootRelative,
  ];
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(
    dbPath,
    paths.map((path, index) => [index + 1, path]),
    paths.map((_, index) => [uid(index + 1), index + 1]),
  ).close();
  for (let i = 0; i < paths.length; i++) {
    assert.equal(await pidProjectCwd(ctx(uid(i + 1)), { database: dbPath }), "", paths[i]);
  }
});

test("dot segments and equivalent roots are rejected while legal paths and trailing slashes work", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("dotsegments");
  const sub = projectDir(dir, "sub");
  const dotted = projectDir(dir, "foo..bar");
  const hidden = projectDir(dir, ".hidden");
  const rootPath = parse(process.cwd()).root;
  const sep = process.platform === "win32" ? "\\\\" : "/";
  const bad = process.platform === "win32"
    ? [dir + "\\\\.\\\\", dir + "/./", dir + "\\\\sub\\\\..\\\\", dir + "/sub/../", rootPath + ".", rootPath + "./"]
    : [dir + "/./", dir + "/sub/../", rootPath + ".", rootPath + "./"];
  const good = [sub + sep, dotted, hidden];
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(
    dbPath,
    [...bad, ...good].map((path, index) => [index + 1, path]),
    [...bad, ...good].map((_, index) => [uid(index + 1), index + 1]),
  ).close();
  for (let i = 0; i < bad.length; i++) {
    assert.equal(await pidProjectCwd(ctx(uid(i + 1)), { database: dbPath }), "", bad[i]);
  }
  for (let i = 0; i < good.length; i++) {
    assert.equal(await pidProjectCwd(ctx(uid(bad.length + i + 1)), { database: dbPath }), good[i], good[i]);
  }
});

test("storage-location redirection requires pointer version 1 and fails closed", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("config");
  const home = join(dir, "home");
  const appdata = process.platform === "darwin" ? join(home, "Library", "Application Support") : join(dir, "appdata");
  const dataDir = join(dir, "data");
  const project = projectDir(dir, "project");
  mkdirSync(home, { recursive: true });
  mkdirSync(join(appdata, "PI-Desktop"), { recursive: true });
  mkdirSync(dataDir, { recursive: true });
  const dbPath = join(dataDir, "pi.sqlite");
  createPidDb(dbPath, [[1, project]], [[uid(1), 1]]).close();
  const config = join(appdata, "PI-Desktop", "storage-location.json");
  const opts = { home, env: { APPDATA: appdata, XDG_CONFIG_HOME: appdata } };
  writeFileSync(config, JSON.stringify({ version: 1, roots: { data: dataDir } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), project);
  writeFileSync(config, "\uFEFF" + JSON.stringify({ version: 1, roots: { data: dataDir } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), project);
  writeFileSync(config, " ".repeat(1024 * 1024 + 1));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  writeFileSync(config, JSON.stringify({ roots: { data: dataDir } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  writeFileSync(config, JSON.stringify({ version: 0, roots: { data: dataDir } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  writeFileSync(config, JSON.stringify({ version: 2, roots: { data: dataDir } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  writeFileSync(config, "{not-json");
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  writeFileSync(config, JSON.stringify({ version: 1, roots: { data: "relative-root" } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  writeFileSync(config, JSON.stringify({ version: 1, roots: { data: parse(process.cwd()).root } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  const network = process.platform === "win32" ? "\\\\server\\share" : "//server/share";
  writeFileSync(config, JSON.stringify({ version: 1, roots: { data: network } }));
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), "");
  rmSync(config);
  const fallbackDb = join(home, ".pi-desktop", "pi.sqlite");
  createPidDb(fallbackDb, [[1, project]], [[uid(1), 1]]).close();
  assert.equal(await pidProjectCwd(ctx(uid(1)), opts), project);
});

test("PID storage environment variables follow documented priority", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("env-priority");
  const home = join(dir, "home");
  const appdata = process.platform === "darwin" ? join(home, "Library", "Application Support") : join(dir, "appdata");
  const projectRoot = projectDir(dir, "A");
  const projectData = projectDir(dir, "B");
  const projectPointer = projectDir(dir, "C");
  const projectDefault = projectDir(dir, "D");
  mkdirSync(home, { recursive: true });
  mkdirSync(join(appdata, "PI-Desktop"), { recursive: true });
  const rootData = join(dir, "root-data");
  const sessionsDir = join(rootData, "sessions");
  mkdirSync(sessionsDir, { recursive: true });
  createPidDb(join(rootData, "pi.sqlite"), [[1, projectRoot]], [[uid(1), 1]]).close();
  const dataDir = join(dir, "data-dir");
  mkdirSync(dataDir, { recursive: true });
  createPidDb(join(dataDir, "pi.sqlite"), [[1, projectData]], [[uid(1), 1]]).close();
  const pointerData = join(dir, "pointer-data");
  mkdirSync(pointerData, { recursive: true });
  createPidDb(join(pointerData, "pi.sqlite"), [[1, projectPointer]], [[uid(1), 1]]).close();
  writeFileSync(
    join(appdata, "PI-Desktop", "storage-location.json"),
    JSON.stringify({ version: 1, roots: { data: pointerData } }),
  );
  createPidDb(join(home, ".pi-desktop", "pi.sqlite"), [[1, projectDefault]], [[uid(1), 1]]).close();
  const allEnv = { DEJA_PI_DESKTOP_ROOT: sessionsDir, PI_DESKTOP_DATA_DIR: dataDir, APPDATA: appdata, XDG_CONFIG_HOME: appdata };
  assert.equal(await pidProjectCwd(ctx(uid(1)), { home, env: allEnv }), projectRoot);
  assert.equal(
    await pidProjectCwd(ctx(uid(1)), { home, env: { PI_DESKTOP_DATA_DIR: dataDir, APPDATA: appdata, XDG_CONFIG_HOME: appdata } }),
    projectData,
  );
  assert.equal(await pidProjectCwd(ctx(uid(1)), { home, env: { APPDATA: appdata, XDG_CONFIG_HOME: appdata } }), projectPointer);
  assert.equal(await pidProjectCwd(ctx(uid(1)), { home, env: {} }), projectDefault);
});

test("explicit PID storage environment variables fail closed when invalid", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("env-invalid");
  const home = join(dir, "home");
  const appdata = process.platform === "darwin" ? join(home, "Library", "Application Support") : join(dir, "appdata");
  const projectData = projectDir(dir, "B");
  const projectPointer = projectDir(dir, "C");
  mkdirSync(home, { recursive: true });
  mkdirSync(join(appdata, "PI-Desktop"), { recursive: true });
  const dataDir = join(dir, "data-dir");
  mkdirSync(dataDir, { recursive: true });
  createPidDb(join(dataDir, "pi.sqlite"), [[1, projectData]], [[uid(1), 1]]).close();
  const pointerData = join(dir, "pointer-data");
  mkdirSync(pointerData, { recursive: true });
  createPidDb(join(pointerData, "pi.sqlite"), [[1, projectPointer]], [[uid(1), 1]]).close();
  writeFileSync(
    join(appdata, "PI-Desktop", "storage-location.json"),
    JSON.stringify({ version: 1, roots: { data: pointerData } }),
  );
  const network = process.platform === "win32" ? "\\\\server\\share" : "//server/share";
  const invalidRoots = ["relative-root", parse(process.cwd()).root, network, join(dir, "missing"), join(dir, "file.txt")];
  writeFileSync(join(dir, "file.txt"), "fixture");
  for (const invalid of invalidRoots) {
    assert.equal(
      await pidProjectCwd(ctx(uid(1)), {
        home,
        env: { DEJA_PI_DESKTOP_ROOT: invalid, PI_DESKTOP_DATA_DIR: dataDir, APPDATA: appdata, XDG_CONFIG_HOME: appdata },
      }),
      "",
      invalid,
    );
    assert.equal(
      await pidProjectCwd(ctx(uid(1)), {
        home,
        env: { PI_DESKTOP_DATA_DIR: invalid, APPDATA: appdata, XDG_CONFIG_HOME: appdata },
      }),
      "",
      invalid,
    );
  }
  assert.equal(
    await pidProjectCwd(ctx(uid(1)), {
      home,
      env: { DEJA_PI_DESKTOP_ROOT: "", PI_DESKTOP_DATA_DIR: dataDir, APPDATA: appdata, XDG_CONFIG_HOME: appdata },
    }),
    projectData,
  );
  assert.equal(
    await pidProjectCwd(ctx(uid(1)), {
      home,
      env: { PI_DESKTOP_DATA_DIR: "", APPDATA: appdata, XDG_CONFIG_HOME: appdata },
    }),
    projectPointer,
  );
});

test("missing, corrupt and locked databases fail fast", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("db");
  const a = projectDir(dir, "A");
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(dbPath, [[1, a]], [[uid(1), 1]]).close();
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: join(dir, "missing.sqlite") }), "");
  const corrupt = join(dir, "corrupt.sqlite");
  writeFileSync(corrupt, "not a sqlite database");
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: corrupt }), "");
  const lock = new DatabaseSync(dbPath);
  lock.exec("BEGIN EXCLUSIVE");
  const started = performance.now();
  try {
    assert.equal(await pidProjectCwd(ctx(uid(1)), { database: dbPath }), "");
  } finally {
    lock.exec("ROLLBACK");
    lock.close();
  }
  const elapsed = performance.now() - started;
  assert.ok(elapsed < 1000, `locked lookup took ${elapsed.toFixed(1)} ms`);
});

test("query failures close opened database handles", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("close");
  const dbPath = join(dir, "data", "pi.sqlite");
  mkdirSync(join(dir, "data"), { recursive: true });
  const db = new DatabaseSync(dbPath);
  db.exec("CREATE TABLE projects(id INTEGER PRIMARY KEY, path TEXT NOT NULL)");
  db.close();
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: dbPath }), "");
  rmSync(dbPath);
});

test("project changes are observed immediately without stale caching", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("fresh");
  const a = projectDir(dir, "A");
  const b = projectDir(dir, "B");
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(dbPath, [[1, a]], [[uid(1), 1]]).close();
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: dbPath }), a);
  const writer = new DatabaseSync(dbPath);
  writer.prepare("UPDATE projects SET path = ? WHERE id = 1").run(b);
  writer.close();
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: dbPath }), b);
  const deleter = new DatabaseSync(dbPath);
  deleter.prepare("DELETE FROM sessions WHERE id = ?").run(uid(1));
  deleter.close();
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: dbPath }), "");
});

test("lookup query uses primary-key searches and leaves the database unchanged", { skip: !sqliteAvailable }, async () => {
  const dir = caseDir("plan");
  const a = projectDir(dir, "A");
  const dbPath = join(dir, "data", "pi.sqlite");
  createPidDb(dbPath, [[1, a]], [[uid(1), 1]]).close();
  const before = sha256File(dbPath);
  assert.equal(await pidProjectCwd(ctx(uid(1)), { database: dbPath }), a);
  assert.equal(sha256File(dbPath), before);
  const ro = new DatabaseSync(dbPath, { readOnly: true });
  const plan = ro
    .prepare(
      "EXPLAIN QUERY PLAN SELECT p.path AS path FROM sessions s JOIN projects p ON p.id = s.project_id WHERE s.id = ? AND s.deleted_at IS NULL LIMIT 1",
    )
    .all(uid(1))
    .map((row) => row.detail)
    .join("\n");
  ro.close();
  assert.match(plan, /SEARCH s USING INDEX/);
  assert.match(plan, /SEARCH p USING INTEGER PRIMARY KEY/);
  assert.doesNotMatch(plan, /\bSCAN\b/);
});

const noSqliteFlag = spawnSync(process.execPath, ["--no-experimental-sqlite", "-e", "0"]).status === 0;
const noSqliteArgs = noSqliteFlag ? ["--no-experimental-sqlite"] : [];
test("unavailable node:sqlite returns empty without throwing", { skip: sqliteAvailable && !noSqliteFlag }, async () => {
  const dir = caseDir("oldsqlite");
  const dbPath = join(dir, "data", "pi.sqlite");
  mkdirSync(join(dir, "data"), { recursive: true });
  writeFileSync(dbPath, "not a sqlite database");
  const helperUrl = pathToFileURL(fileURLToPath(new URL("../pid-scope.mjs", import.meta.url))).href;
  const script = join(dir, "child.mjs");
  writeFileSync(
    script,
    `import { pidProjectCwd } from ${JSON.stringify(helperUrl)};\n` +
      `const out = await pidProjectCwd({agent:"pi-desktop",origin:"local",session:${JSON.stringify(uid(1))}},{database:${JSON.stringify(dbPath)}});\n` +
      `console.log(JSON.stringify(out));\n`,
  );
  const run = spawnSync(process.execPath, [...noSqliteArgs, script], { encoding: "utf8" });
  assert.equal(run.status, 0, run.stderr);
  assert.equal(JSON.parse(run.stdout.trim()), "");
});
