import { createHash } from "node:crypto";
import { readFileSync, readdirSync, realpathSync, statSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { strict as assert } from "node:assert";

const [name, version, prisma] = process.argv.slice(2);
const read = file => JSON.parse(readFileSync(file));
const location = "node_modules/" + name;
const locked = read("package-lock.json").packages[location];
const installed = read("node_modules/.package-lock.json").packages[location];
const manifest = read(location + "/package.json");
assert.equal(manifest.name, name);
assert.equal(manifest.version, version);
assert.equal(installed.version, version);
assert.equal(installed.integrity, locked.integrity);
assert.equal(installed.resolved, locked.resolved);
let entry;
try {
  entry = createRequire(import.meta.url).resolve(name);
} catch (error) {
  if (error.code !== "ERR_PACKAGE_PATH_NOT_EXPORTED") throw error;
  entry = fileURLToPath(import.meta.resolve(name));
}
assert(realpathSync(entry).startsWith(join(process.cwd(), location) + "/"));

function fingerprint() {
  const hash = createHash("sha256");
  const files = readdirSync(location, {recursive: true}).sort();
  for (const path of files) {
    const file = join(location, path);
    assert.equal(realpathSync(file), join(process.cwd(), file));
    if (statSync(file).isFile()) {
      hash.update(path + "\0").update(createHash("sha256").update(readFileSync(file)).digest());
    }
  }
  return hash.digest("hex");
}

const files = fingerprint();
if (prisma === "true") {
  execFileSync("./node_modules/.bin/prisma", ["generate"], {stdio: ["ignore", 2, 2]});
  assert.equal(fingerprint(), files);
}
console.log(JSON.stringify({node: process.version, npm: execFileSync("npm", ["--version"], {encoding: "utf8"}).trim(),
  version, integrity: installed.integrity, files, entry}));
