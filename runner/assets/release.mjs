import { readFileSync, realpathSync } from "node:fs";
import { createRequire } from "node:module";

// Use the range implementation shipped with npm in the runner image.
const semver = createRequire(realpathSync("/usr/local/bin/npm"))("semver");
const [name, target] = process.argv.slice(2);
const pkg = JSON.parse(readFileSync("package.json"));
const lock = JSON.parse(readFileSync("package-lock.json"));
const blockers = [];
const unknown = [];

function inspect(parent, group, kind) {
  if (!group || !Object.hasOwn(group, name)) return;
  const range = group[name];
  if (typeof range !== "string" || !semver.validRange(range)) {
    unknown.push(parent + " uses an unsupported requirement for " + name);
  } else if (!semver.satisfies(target, range)) {
    blockers.push({ parent, requirement: range, kind });
  }
}

const key = "node_modules/" + name;
const installed = lock.packages?.[key];
const from = semver.valid(installed?.version);
if (!semver.valid(target) || ![2, 3].includes(lock.lockfileVersion) ||
    !from || pkg.workspaces || installed.link ||
    (installed.name && installed.name !== name) ||
    Object.keys(lock.packages).some(path => path.endsWith("/" + key))) {
  unknown.push("Expected an exact version and a standalone v2/v3 lock with one root copy of the target");
} else {
  inspect("package.json", pkg.dependencies, "direct");
  inspect("package.json", pkg.devDependencies, "direct");
  inspect("package.json", pkg.optionalDependencies, "direct");
  inspect("package.json", pkg.peerDependencies, "peer");
  for (const [path, entry] of Object.entries(lock.packages)) {
    if (!path || path === key) continue;
    const parent = path + "@" + entry.version;
    inspect(parent, entry.peerDependencies, "peer");
    inspect(parent, entry.dependencies, "transitive");
    inspect(parent, entry.optionalDependencies, "transitive");
  }
}
console.log(JSON.stringify({ from, blockers, reason: unknown.join("\n") }));
