import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

for (const condition of ["import", "require"]) {
  test("checks the installed path with " + condition + "-only export", t => {
    const cwd = mkdtempSync(join(tmpdir(), "migration-"));
    t.after(() => rmSync(cwd, { recursive: true, force: true }));
    const dir = join(cwd, "node_modules/example");
    mkdirSync(dir, { recursive: true });
    copyFileSync(new URL("../../../runner/assets/migration.mjs", import.meta.url), join(cwd, "install.mjs"));
    const pkg = { name: "example", version: "1.0.0", exports: { [condition]: "./index.js" } };
    writeFileSync(join(dir, "package.json"), JSON.stringify(pkg));
    const lock = JSON.stringify({ packages: { "node_modules/example": { version: pkg.version, integrity: "test", resolved: "test" } } });
    for (const path of ["package-lock.json", "node_modules/.package-lock.json"]) writeFileSync(join(cwd, path), lock);
    const entry = join(dir, "index.js");
    writeFileSync(entry, 'throw new Error("must not load the package")');
    const run = () => spawnSync(process.execPath, ["install.mjs", pkg.name, pkg.version, "false"], { cwd, encoding: "utf8" });
    const result = run();
    assert.equal(result.status, 0, result.stderr);
    assert.ok(JSON.parse(result.stdout).entry.endsWith("/node_modules/example/index.js"));
    rmSync(entry);
    symlinkSync(join(cwd, "install.mjs"), entry);
    assert.notEqual(run().status, 0);
  });
}
