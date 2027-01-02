import Module from 'node:module';
import { appendFileSync, readFileSync, realpathSync } from 'node:fs';
import { createHash } from 'node:crypto';
import { tracingChannel } from 'node:diagnostics_channel';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

const proofFile = process.env.COMMITKIN_LOAD_PROOF;
const roots = JSON.parse(process.env.COMMITKIN_TARGET_ROOTS || '[]')
  .map(({name, root}) => ({name, root: realpathSync(root) + path.sep}));

function writeProof(event) {
  appendFileSync(proofFile, JSON.stringify(event) + '\n');
}

function target(file, source) {
  const real = realpathSync(file);
  const root = roots.find(entry => real.startsWith(entry.root));
  if (!root || real.slice(root.root.length).split(path.sep).includes('node_modules')) return;
  if (!/\.(?:[cm]?[jt]s|node)$/.test(real)) return;
  const sha256 = createHash('sha256').update(source ?? readFileSync(real)).digest('hex');
  return {package: root.name, file: real, sha256, binary: real.endsWith('.node')};
}

// Only completed CommonJS loads count. require.resolve and failed evaluation
// never reach the write. Capture the bytes before a module can modify itself.
const load = Module.prototype.load;
Module.prototype.load = function (file) {
  const proof = target(file);
  const result = load.call(this, file);
  if (proof) writeProof(proof);
  return result;
};

if (typeof Module.registerHooks === 'function') {
  globalThis[Symbol.for('commitkin.loaded')] = writeProof;
  Module.registerHooks({
    load(url, context, nextLoad) {
      const result = nextLoad(url, context);
      if (result.format !== 'module' || !url.startsWith('file:')) return result;
      const proof = target(fileURLToPath(url), result.source);
      if (!proof) return result;
      // Signal after evaluation, including top-level await.
      const end = `\n;globalThis[Symbol.for('commitkin.loaded')](${JSON.stringify(proof)});\n`;
      return {...result, source: Buffer.from(result.source).toString() + end};
    },
  });
}

// Recent Node versions supply file names in addition to the reporter titles.
tracingChannel('node.test').subscribe({
  start({name, file, type, nesting}) {
    if (file && name !== '<root>') writeProof({node_test: [file, type, nesting, name]});
  },
});
