import {spawnSync, execFileSync} from 'node:child_process';
import {createHash} from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import {pathToFileURL} from 'node:url';

function requireThat(condition, message) {
  if (!condition) throw new Error(message);
}

const json = file => JSON.parse(fs.readFileSync(file, 'utf8'));
const hash = (algorithm, data, encoding = 'hex') => createHash(algorithm).update(data).digest(encoding);
const run = (command, args) => execFileSync(command, args, {stdio: 'inherit'});

function build(name) {
  const manifest = json('package.json');
  requireThat(manifest.name === name && !manifest.workspaces, 'Expected a standalone producer with the registered name');
  if (process.env.COMMITKIN_BUILD_SETUP) run('sh', ['-ec', process.env.COMMITKIN_BUILD_SETUP]);
  const output = fs.mkdtempSync('/tmp/commitkin-pack-');
  run('npm', ['pack', '--offline', '--pack-destination', output]);
  const files = fs.readdirSync(output);
  requireThat(files.length === 1 && files[0].endsWith('.tgz'), 'Expected one npm tarball');
  fs.copyFileSync(path.join(output, files[0]), '/output/change.tgz');
}

function verifyPackedFiles(archive, location) {
  const reference = fs.mkdtempSync('/tmp/commitkin-packed-');
  run('tar', ['xf', archive, '--strip-components=1', '-C', reference]);
  for (const file of fs.readdirSync(reference, {recursive: true, withFileTypes: true})) {
    if (file.isDirectory()) continue;
    const source = path.join(file.parentPath, file.name);
    const installed = path.join(location, path.relative(reference, source));
    requireThat(file.isFile() && fs.lstatSync(installed).isFile() &&
      fs.realpathSync(installed) === path.resolve(installed) &&
      fs.readFileSync(source).equals(fs.readFileSync(installed)), 'Installed package file differs from the tarball');
  }
}

// Every entry under an installed package, so setup cannot add, remove, or change a file unnoticed.
function treeDigest(root, skip = () => false) {
  const entries = fs.readdirSync(root, {recursive: true, withFileTypes: true}).flatMap(entry => {
    const file = path.join(entry.parentPath, entry.name);
    const relative = path.relative(root, file);
    if (skip(relative)) return [];
    const content = entry.isSymbolicLink() ? fs.readlinkSync(file) : entry.isFile() ? hash('sha256', fs.readFileSync(file)) : '';
    return [[relative, entry.isSymbolicLink() ? 'link' : entry.isFile() ? 'file' : entry.isDirectory() ? 'dir' : 'other', content]];
  });
  return hash('sha256', JSON.stringify(entries.sort(([a], [b]) => a.localeCompare(b))));
}

// Each nested package has its own lockfile entry, so a package's digest leaves them out.
const nested = relative => relative.split(path.sep).includes('node_modules');

function install(name) {
  const lock = json('package-lock.json');
  requireThat([2, 3].includes(lock.lockfileVersion), 'Expected npm lockfile version 2 or 3');
  requireThat(!json('package.json').workspaces && !lock.packages[''].workspaces, 'npm workspaces are unsupported');
  const matches = Object.entries(lock.packages).filter(([location, item]) =>
    location.split('node_modules/').at(-1) === name || (location.includes('node_modules/') && item.name === name));
  requireThat(matches.length === 1, 'Expected exactly one installed copy of the target');
  const [location, entry] = matches[0];
  requireThat(location.split('node_modules/').at(-1) === name && (!entry.name || entry.name === name) &&
    !entry.link && !entry.inBundle && entry.resolved?.startsWith('https://') && entry.integrity, 'Expected an ordinary registry dependency');

  const archive = '/inputs/change.tgz';
  const bytes = fs.readFileSync(archive);
  const pkg = JSON.parse(execFileSync('tar', ['xOf', archive, 'package/package.json']));
  requireThat(pkg.name === name && typeof pkg.version === 'string', 'Unexpected packed package');
  const integrity = 'sha512-' + hash('sha512', bytes, 'base64');
  // npm ci consumes the packages map for v2 and v3. Each attempt has its own disposable lock.
  Object.assign(entry, {resolved: 'file:' + archive, integrity, version: pkg.version});
  for (const key of ['dependencies', 'optionalDependencies', 'peerDependencies', 'peerDependenciesMeta', 'bin', 'os', 'cpu']) {
    if (pkg[key] === undefined) delete entry[key];
    else entry[key] = pkg[key];
  }
  delete lock.dependencies;
  fs.writeFileSync('package-lock.json', JSON.stringify(lock));
  run('npm', ['ci', '--offline', '--include=dev', '--no-audit', '--no-fund']);
  execFileSync('npm', ['ls', '--all', '--offline'], {stdio: ['ignore', 'ignore', 'inherit']});
  // Setup can change node_modules, so the target is verified after it. Files the target's own
  // install scripts generated are part of the revision under test and stay allowed.
  const beforeSetup = treeDigest(location);
  if (process.env.COMMITKIN_SETUP) run('sh', ['-ec', process.env.COMMITKIN_SETUP]);
  requireThat(treeDigest(location) === beforeSetup, 'Setup changed the installed target');

  const installed = json('node_modules/.package-lock.json').packages;
  const target = installed[location];
  requireThat(target?.integrity === integrity && target.resolved?.startsWith('file:') && path.resolve(target.resolved.slice(5)) === archive &&
    json(path.join(location, 'package.json')).name === name &&
    json(path.join(location, 'package.json')).version === pkg.version, 'Installed target does not match the packed artifact');
  verifyPackedFiles(archive, location);
  // Setup can edit another package's files without changing its lockfile entry, so their contents count too.
  const siblings = Object.entries(installed).filter(([where]) => where !== location)
    .map(([where, item]) => [where, item.version, item.resolved, item.integrity, fs.existsSync(where) ? treeDigest(where, nested) : null])
    .sort(([a], [b]) => a.localeCompare(b));
  const digest = hash('sha256', bytes);
  console.log('COMMITKIN_PACKAGE ' + JSON.stringify({artifact: digest, installed: digest, dependencies: hash('sha256', JSON.stringify(siblings))}));
}

// The error line a test file printed before it exited, such as "TypeError: answer is not a function".
const thrown = output => output?.split('\n').find(line => /^[\w$.]*(?:Error|Exception)(?: \[\w+\])?: /.test(line)) ?? 'test failed';
// A failed suite's message, without terminal colors or layout.
const plain = message => message.replace(/\u001b\[[0-9;]*m/g, '').replace(/\s+/g, ' ').trim();

// Node loads this module as its reporter in a separate process.
export default async function* reporter(events) {
  let passed = 0;
  const failures = [];
  const stderr = new Map();
  for await (const {type, data} of events) {
    if (type === 'test:stderr' && data.file) {
      const file = path.resolve(data.file);
      stderr.set(file, ((stderr.get(file) ?? '') + data.message).slice(0, 64 * 1024));
      continue;
    }
    if (!['test:pass', 'test:fail'].includes(type) || data.details.type === 'suite' || data.skip || data.todo) continue;
    // Node also emits a result for each test file. A passing one holds no test of its own; a failing
    // one could not load or exited early, for example because the target no longer exports a name.
    if (data.file && path.resolve(data.name) === path.resolve(data.file)) {
      if (type === 'test:fail') failures.push([data.file, 'failed to run', thrown(stderr.get(path.resolve(data.file)))].join(' '));
      continue;
    }
    if (type === 'test:pass') passed++;
    else if (data.details.error.failureType !== 'subtestsFailed') {
      const error = data.details.error.cause ?? data.details.error;
      failures.push([data.file, data.name, error.name, error.message ?? String(error)].join(' '));
    }
  }
  yield JSON.stringify({passed, failures});
}

function tests() {
  const args = JSON.parse(process.env.COMMITKIN_COMMAND);
  const framework = process.env.COMMITKIN_FRAMEWORK;
  const output = path.join(fs.mkdtempSync('/tmp/commitkin-results-'), 'report.json');
  if (framework === 'node') {
    process.env.NODE_OPTIONS = [process.env.NODE_OPTIONS, '--test-reporter=/suite.mjs', '--test-reporter-destination=' + output].filter(Boolean).join(' ');
  } else {
    if (args[0] === 'npm' && !args.includes('--')) args.push('--');
    args.push(...(framework === 'jest' ? ['--json', '--runInBand'] : ['--run', '--reporter=json']), '--outputFile=' + output);
  }
  console.log('COMMITKIN_TEST_START');
  const result = spawnSync(args[0], args.slice(1), {stdio: 'inherit'});
  requireThat([0, 1].includes(result.status) && fs.statSync(output).size <= 16 * 1024 * 1024, 'Test reporter did not complete');
  let report = json(output);
  if (framework !== 'node') {
    let passed = 0;
    const failures = [];
    let suiteFailures = 0;
    for (const suite of report.testResults) {
      let failed = 0;
      for (const test of suite.assertionResults) {
        if (test.status === 'passed') passed++;
        if (test.status === 'failed') {
          requireThat(test.fullName && test.failureMessages?.length, 'Missing failure evidence');
          failures.push([suite.name, test.fullName, ...test.failureMessages].join(' '));
          failed++;
        }
      }
      // A suite that failed without a failing test could not load or failed in a hook.
      if (suite.status === 'failed' && failed === 0) {
        requireThat(suite.message, 'Missing failure evidence');
        failures.push([suite.name, 'failed to run', plain(suite.message)].join(' '));
        suiteFailures++;
      }
    }
    requireThat(passed === report.numPassedTests && failures.length - suiteFailures === report.numFailedTests, 'Incomplete test report');
    report = {passed, failures};
  }
  console.log('COMMITKIN_RESULTS ' + JSON.stringify(report));
  process.exitCode = result.status;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [mode, file, name] = process.argv.slice(2);
  fs.mkdirSync('/work', {recursive: true});
  process.chdir('/work');
  run('tar', ['xf', '/inputs/source.tar', '--strip-components=1']);
  const directory = path.resolve(path.dirname(file));
  requireThat(fs.realpathSync(directory) === directory, 'Expected a regular package directory');
  for (let parent = path.dirname(directory); parent.startsWith('/work'); parent = path.dirname(parent)) {
    const manifest = path.join(parent, 'package.json');
    if (!fs.existsSync(manifest)) continue;
    const workspaces = json(manifest).workspaces;
    const patterns = Array.isArray(workspaces) ? workspaces : workspaces?.packages ?? [];
    // path.normalize drops a leading ./, which matchesGlob would otherwise compare literally.
    requireThat(!patterns.some(pattern => path.matchesGlob(path.relative(parent, directory), path.normalize(pattern).replace(/\/$/, ''))), 'Shared npm workspaces are unsupported');
  }
  process.chdir(directory);
  if (mode === 'build') build(name);
  else if (mode === 'prepare') run('npm', ['ci', '--ignore-scripts', '--include=dev', '--no-audit', '--no-fund']);
  else {
    install(name);
    try {
      tests();
    } catch (error) {
      console.error(error);
      process.exitCode = 2;
    }
  }
}
