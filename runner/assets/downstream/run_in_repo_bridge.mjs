/**
 * Isolated-worker bridge for TypeScript `runInRepo` suite definitions.
 *
 * Preserves original source files, relative imports, shared modules, re-exports,
 * wrappers, fixtures, and callback functions without ever running untrusted code
 * on the host or translating callbacks into strings.
 */

import { registerHooks } from 'node:module';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const [mode, sourceDirArg, suiteRelFile, phaseName, workspaceDir] = process.argv.slice(2);
if (!mode || !sourceDirArg || !suiteRelFile) {
  process.stderr.write('usage: run_in_repo_bridge.mjs <resolve|callback> <source_dir> <suite_file> [phase] [workspace_dir]\n');
  process.exit(2);
}

const sourceDir = path.resolve(sourceDirArg);
const suitePath = path.resolve(sourceDir, suiteRelFile);
if (!existsSync(suitePath)) {
  if (mode === 'callback') throw new Error('missing callback suite');
  console.log(JSON.stringify({ supported: false, reason: `suite file not found: ${suiteRelFile}` }));
  process.exit(0);
}

const captured = [];

function normalizeRunInRepoArgs(args) {
  // Support both 1-arg `runInRepo(options)` and 2-arg `runInRepo(baseOptions, repoOptions)`.
  if (args.length === 1 && args[0] && typeof args[0] === 'object') {
    return args[0];
  }
  if (args.length >= 2 && args[0] && typeof args[0] === 'object' && args[1] && typeof args[1] === 'object') {
    return { ...args[0], ...args[1] };
  }
  return null;
}

globalThis.__COMMITKIN_CAPTURE_RUN_IN_REPO__ = async function (...args) {
  const opts = normalizeRunInRepoArgs(args);
  if (!opts) {
    throw new Error('unsupported runInRepo signature');
  }
  captured.push(opts);
};

// Extract exported value/function names from an intercepted utils module so any helper
// imported alongside `runInRepo` (such as `$`, `cd`, `setupRepo`, etc.) resolves cleanly.
function buildVirtualUtilsModule(originalSource) {
  const names = new Set(['runInRepo', 'setupRepo', 'setupEnvironment', 'cd', 'isWindows', '$']);
  for (const m of originalSource.matchAll(/\bexport\s+(?:async\s+)?(?:function|const|let|var|class)\s+([A-Za-z_$][A-Za-z0-9_$]*)/g)) {
    names.add(m[1]);
  }
  for (const m of originalSource.matchAll(/\bexport\s*\{([^}]+)\}/g)) {
    for (const part of m[1].split(',')) {
      const cleaned = part.trim().replace(/^type\s+/, '');
      const alias = cleaned.includes(' as ') ? cleaned.split(' as ')[1].trim() : cleaned;
      if (/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(alias)) names.add(alias);
    }
  }
  const lines = [
    `export async function runInRepo(...args) { return globalThis.__COMMITKIN_CAPTURE_RUN_IN_REPO__(...args); }`,
    mode === 'resolve'
      ? `const helper = () => Promise.resolve({ stdout: '', stderr: '', exitCode: 0 });`
      : `const helper = () => { throw new Error('unsupported runInRepo helper in callback'); };`,
    `export const $ = new Proxy(helper, { get: () => helper });`,
    `export function isWindows() { return false; }`,
  ];
  for (const name of names) {
    if (name === 'runInRepo' || name === '$' || name === 'isWindows' || name === 'default') continue;
    lines.push(`export const ${name} = helper;`);
  }
  lines.push(`export default { runInRepo, $ };`);
  return lines.join('\n') + '\n';
}

// Node's built-in TS type stripping removes `export interface X` / `export type Y`,
// which causes ESM SyntaxErrors when a caller imports them without `import type`.
// Append harmless `export const X = undefined;` stubs for stripped type-only exports
// in resolve mode so original unmodified TS sources import cleanly.
function shimStrippedTypeExports(tsSource) {
  const exportedTypes = new Set();
  for (const m of tsSource.matchAll(/^\s*export\s+(?:interface|type)\s+([A-Za-z_$][A-Za-z0-9_$]*)\b/gm)) {
    exportedTypes.add(m[1]);
  }
  if (exportedTypes.size === 0) return null;
  const valueNames = new Set();
  for (const m of tsSource.matchAll(/^\s*export\s+(?:async\s+)?(?:function|const|let|var|class|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)\b/gm)) {
    valueNames.add(m[1]);
  }
  const extras = [];
  for (const name of exportedTypes) {
    if (!valueNames.has(name)) {
      extras.push(`export const ${name} = undefined;`);
    }
  }
  if (extras.length === 0) return null;
  return tsSource + '\n' + extras.join('\n') + '\n';
}

function resolveTSRelative(parentURL, specifier) {
  if (!parentURL?.startsWith('file:')) return null;
  const parentDir = path.dirname(new URL(parentURL).pathname);
  const candidates = [];
  // TypeScript NodeNext maps `.js` / `.mjs` / `.cjs` imports to `.ts` / `.mts` / `.cts` / `.d.ts`
  if (specifier.endsWith('.js')) {
    candidates.push(specifier.slice(0, -3) + '.ts', specifier.slice(0, -3) + '.d.ts', specifier.slice(0, -3) + '.tsx', specifier);
  } else if (specifier.endsWith('.ts')) {
    candidates.push(specifier, specifier.slice(0, -3) + '.d.ts');
  } else if (specifier.endsWith('.mjs')) {
    candidates.push(specifier.slice(0, -4) + '.mts', specifier.slice(0, -4) + '.d.mts', specifier);
  } else if (specifier.endsWith('.cjs')) {
    candidates.push(specifier.slice(0, -4) + '.cts', specifier);
  } else {
    candidates.push(specifier + '.ts', specifier + '.d.ts', specifier + '.mts', specifier + '.js', specifier + '.mjs', specifier + '/index.ts', specifier + '/index.d.ts', specifier + '/index.js');
  }
  for (const cand of candidates) {
    const abs = path.resolve(parentDir, cand);
    if (existsSync(abs)) {
      return pathToFileURL(abs).href;
    }
  }
  return null;
}

const sourceRootWithSep = sourceDir + path.sep;
const stubBarePrefix = 'commitkin-stub:';

if (typeof registerHooks === 'function') {
  registerHooks({
    resolve(specifier, context, nextResolve) {
      // Relative imports: try TypeScript NodeNext & extensionless resolution first on failure
      if (specifier.startsWith('./') || specifier.startsWith('../')) {
        try {
          return nextResolve(specifier, context);
        } catch (err) {
          const mapped = resolveTSRelative(context.parentURL, specifier);
          if (mapped) return { url: mapped, shortCircuit: true };
          throw err;
        }
      }
      try {
        return nextResolve(specifier, context);
      } catch (err) {
        // In --network=none resolve mode, stub missing bare npm packages (e.g. @actions/cache, execa)
        // so shared suite modules can still be evaluated to extract their RunOptions.
        if (mode === 'resolve' && !specifier.startsWith('node:') && !specifier.startsWith('file:')) {
          return { url: stubBarePrefix + encodeURIComponent(specifier), shortCircuit: true };
        }
        throw err;
      }
    },
    load(url, context, nextLoad) {
      if (url.startsWith(stubBarePrefix)) {
        const stubSrc = `
const noop = (..._a) => Promise.resolve({ stdout: '', stderr: '', exitCode: 0 });
const proxy = new Proxy(noop, { get: (_t, prop) => (prop === 'then' ? undefined : proxy) });
export default proxy;
export const restoreCache = noop;
export const saveCache = noop;
export const execa = proxy;
export const $ = proxy;
`;
        return { format: 'module', source: stubSrc, shortCircuit: true };
      }
      if (url.startsWith('file:')) {
        const filePath = new URL(url).pathname;
        if (filePath.startsWith(sourceRootWithSep) && filePath !== suitePath) {
          const base = path.basename(filePath);
          if (/^(utils|runInRepo|run-in-repo|helpers|common)\.(ts|mts|js|mjs)$/i.test(base)) {
            const text = readFileSync(filePath, 'utf8');
            if (/\bexport\s+(?:async\s+)?function\s+runInRepo\b|\bexport\s+const\s+runInRepo\b|\bexport\s*\{[^}]*\brunInRepo\b/.test(text)) {
              return { format: 'module', source: buildVirtualUtilsModule(text), shortCircuit: true };
            }
          }
          if (mode === 'resolve' && /\.(ts|mts)$/.test(base)) {
            const text = readFileSync(filePath, 'utf8');
            if (base.endsWith('.d.ts') || base.endsWith('.d.mts')) {
              const shimmed = shimStrippedTypeExports(text);
              return { format: 'module', source: shimmed ? shimmed.split('\n').filter((l) => l.startsWith('export const ')).join('\n') + '\n' : 'export {};\n', shortCircuit: true };
            }
            const shimmed = shimStrippedTypeExports(text);
            if (shimmed !== null) {
              return { format: 'module-typescript', source: shimmed, shortCircuit: true };
            }
          }
        }
      }
      return nextLoad(url, context);
    },
  });
}

function serializeCommands(val) {
  if (!val) return [];
  if (typeof val === 'string') return [val];
  if (typeof val === 'function') return [];
  if (Array.isArray(val) && val.every((entry) => typeof entry === 'string')) return val;
  throw new Error('unsupported runInRepo command type');
}

function serializeSpec(opts) {
  const callbacks = {};
  for (const key of ['beforeInstall', 'beforeBuild', 'beforeTest', 'build', 'test', 'patchFiles']) {
    if (typeof opts[key] === 'function') {
      callbacks[key] = true;
    } else if (key === 'patchFiles' && opts[key] && typeof opts[key] === 'object') {
      callbacks[key] = true;
    }
  }
  const overrides = {};
  if (opts.overrides && typeof opts.overrides === 'object') {
    for (const [k, v] of Object.entries(opts.overrides)) {
      if (typeof v === 'string') overrides[k] = v;
    }
  }
  return {
    repo: typeof opts.repo === 'string' ? opts.repo : '',
    branch: typeof opts.branch === 'string' ? opts.branch : '',
    tag: typeof opts.tag === 'string' ? opts.tag : '',
    commit: typeof opts.commit === 'string' ? opts.commit : '',
    dir: typeof opts.dir === 'string' ? opts.dir : '',
    agent: typeof opts.agent === 'string' ? opts.agent : '',
    before_install: serializeCommands(opts.beforeInstall),
    before_build: serializeCommands(opts.beforeBuild),
    build: serializeCommands(opts.build),
    before_test: serializeCommands(opts.beforeTest),
    test: serializeCommands(opts.test),
    overrides,
    callbacks,
    verify: opts.verify !== false,
  };
}

async function loadAndInvoke() {
  const mod = await import(pathToFileURL(suitePath).href);
  const fn = mod.test || mod.default;
  if (typeof fn !== 'function') {
    return { supported: false, reason: `suite ${suiteRelFile} does not export a test() function` };
  }
  const mockOptions = {
    root: sourceDir,
    workspace: workspaceDir || '/tmp/consumer',
    release: '',
    verify: true,
    skipGit: true,
    turbo: false,
    runInRepo: globalThis.__COMMITKIN_CAPTURE_RUN_IN_REPO__,
  };
  await fn(mockOptions);
  if (captured.length > 1) {
    return { supported: false, reason: 'multiple runInRepo invocations in one suite are unsupported' };
  }
  if (captured.length === 0) {
    return { supported: false, reason: `suite ${suiteRelFile} did not invoke runInRepo()` };
  }
  return { supported: true, specs: captured };
}

const emitJSON = (obj) => process.stdout.write(JSON.stringify(obj) + '\n');
// Keep stdout clean for structured JSON by routing suite module console.log to stderr.
console.log = (...args) => console.error(...args);

try {
  const res = await loadAndInvoke();
  if (!res.supported) {
    if (mode === 'callback') throw new Error(res.reason);
    emitJSON(res);
    process.exit(0);
  }
  if (mode === 'resolve') {
    emitJSON({ supported: true, invocations: res.specs.map(serializeSpec) });
    process.exit(0);
  }
  if (mode === 'callback') {
    if (!phaseName || !workspaceDir) {
      throw new Error('callback mode requires phase and workspace_dir');
    }
    process.chdir(workspaceDir);
    for (const spec of res.specs) {
      if (phaseName === 'patchFiles' && spec.patchFiles && typeof spec.patchFiles === 'object') {
        for (const [relFile, patcher] of Object.entries(spec.patchFiles)) {
          const target = path.resolve(workspaceDir, relFile);
          if (!target.startsWith(path.resolve(workspaceDir) + path.sep)) {
            throw new Error(`unsafe patchFiles path: ${relFile}`);
          }
          if (typeof patcher === 'function') {
            const current = existsSync(target) ? readFileSync(target, 'utf8') : '';
            const next = await patcher(current);
            if (typeof next === 'string') writeFileSync(target, next, 'utf8');
          } else if (typeof patcher === 'string') {
            writeFileSync(target, patcher, 'utf8');
          }
        }
        continue;
      }
      const cb = spec[phaseName];
      if (typeof cb !== 'function') throw new Error(`missing callback: ${phaseName}`);
      await cb(workspaceDir);
    }
    emitJSON({ ok: true, phase: phaseName });
    process.exit(0);
  }
  throw new Error(`unknown bridge mode: ${mode}`);
} catch (err) {
  if (mode === 'resolve') {
    emitJSON({ supported: false, reason: err?.message || String(err) });
    process.exit(0);
  }
  process.stderr.write((err?.stack || String(err)) + '\n');
  process.exit(4);
}
