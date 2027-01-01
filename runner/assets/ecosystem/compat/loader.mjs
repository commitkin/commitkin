// Node ESM resolver hook allowing all 107 byte-identical upstream tests/*.ts
// and builds/*.ts modules to resolve ../utils(.ts), ../types(.d.ts|.ts|.js),
// ../registry(.ts), and Commitkin's isolated runtime dependencies without
// modifying any upstream suite file or polluting /work node_modules.

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { registerHooks } from 'node:module'

const compatDir = process.env.COMMITKIN_COMPAT_DIR || '/compat'
const stagedDir = process.env.COMMITKIN_STAGED_DIR || '/staged'
const depsDir = process.env.COMMITKIN_COMPAT_DEPS || '/opt/commitkin-compat/node_modules'

const compatPrefix = pathToFileURL(path.resolve(compatDir)).href
const stagedPrefix = pathToFileURL(path.resolve(stagedDir)).href
const depsParentURL = pathToFileURL(path.join(path.resolve(depsDir), '_resolve.js')).href

const utilsURL = pathToFileURL(path.join(compatDir, 'utils.ts')).href
const typesURL = pathToFileURL(path.join(compatDir, 'types.mjs')).href
const registryURL = pathToFileURL(path.join(compatDir, 'registry.ts')).href

function isCompatOrStaged(parentURL) {
	if (!parentURL || !parentURL.startsWith('file://')) return false
	return parentURL.startsWith(compatPrefix) || parentURL.startsWith(stagedPrefix)
}

registerHooks({
	resolve(specifier, context, nextResolve) {
		if (!isCompatOrStaged(context.parentURL)) {
			return nextResolve(specifier, context)
		}

		// Map upstream relative imports to Commitkin's single shared compat modules.
		if (specifier === '../utils' || specifier === '../utils.ts' || specifier === '../utils.js') {
			return { url: utilsURL, shortCircuit: true }
		}
		if (
			specifier === '../types' ||
			specifier === '../types.d.ts' ||
			specifier === '../types.ts' ||
			specifier === '../types.js'
		) {
			return { url: typesURL, shortCircuit: true }
		}
		if (specifier === '../registry' || specifier === '../registry.ts' || specifier === '../registry.js') {
			return { url: registryURL, shortCircuit: true }
		}

		// Support extensionless sibling imports (e.g. ./sveltekit-dev -> ./sveltekit-dev.ts).
		if (specifier.startsWith('./') || specifier.startsWith('../')) {
			const parentDir = path.dirname(fileURLToPath(context.parentURL))
			const candidate = path.resolve(parentDir, specifier)
			if (!fs.existsSync(candidate)) {
				for (const ext of ['.ts', '.mts', '.mjs', '.js', '.d.ts']) {
					if (fs.existsSync(candidate + ext)) {
						return { url: pathToFileURL(candidate + ext).href, shortCircuit: true }
					}
				}
			}
			return nextResolve(specifier, context)
		}

		// Resolve bare specifiers (yaml, execa, @antfu/ni, verdaccio, pacote) from isolated deps dir.
		if (!specifier.startsWith('node:') && !specifier.startsWith('file:')) {
			try {
				return nextResolve(specifier, { ...context, parentURL: depsParentURL })
			} catch {
				// Fall through to default Node resolution.
			}
		}

		return nextResolve(specifier, context)
	},
})
