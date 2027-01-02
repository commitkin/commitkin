// Node ESM resolver hook allowing unchanged upstream ecosystem CI TypeScript
// modules (at any subdirectory depth, via re-exports, sibling delegation, or
// defineTest wrappers) to resolve Commitkin's single shared runInRepo compat
// layer without modifying any upstream file or polluting /work node_modules.

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { registerHooks } from 'node:module'

const compatDir = fs.realpathSync(process.env.COMMITKIN_COMPAT_DIR || '/compat')
const stagedDir = fs.realpathSync(process.env.COMMITKIN_STAGED_DIR || '/staged')
const depsDir = process.env.COMMITKIN_COMPAT_DEPS || '/opt/commitkin-compat/node_modules'

const compatPrefix = pathToFileURL(compatDir).href
const stagedPrefix = pathToFileURL(stagedDir).href
const depsParentURL = pathToFileURL(path.join(path.resolve(depsDir), '_resolve.js')).href

const utilsURL = pathToFileURL(path.join(compatDir, 'utils.ts')).href
const typesURL = pathToFileURL(path.join(compatDir, 'types.mjs')).href
const registryURL = pathToFileURL(path.join(compatDir, 'registry.ts')).href
const actionsShimURL = pathToFileURL(path.join(compatDir, 'actions-shim.mjs')).href

function isCompatOrStaged(parentURL) {
	if (!parentURL || !parentURL.startsWith('file://')) return false
	return parentURL.startsWith(compatPrefix) || parentURL.startsWith(stagedPrefix)
}

function stripExt(p) {
	return p.replace(/\.(?:d\.ts|mts|cts|mjs|cjs|ts|js)$/, '')
}

function matchCompatTarget(parentURL, specifier) {
	const parentDir = path.dirname(fileURLToPath(parentURL))
	const resolved = path.resolve(parentDir, specifier)
	const rel = path.relative(stagedDir, resolved).split(path.sep).join('/')
	const base = stripExt(rel)
	if (base === 'utils' || base === 'src/utils') return utilsURL
	if (base === 'types' || base === 'src/types') return typesURL
	if (base === 'registry' || base === 'src/registry') return registryURL
	return null
}

registerHooks({
	resolve(specifier, context, nextResolve) {
		if (!isCompatOrStaged(context.parentURL)) {
			return nextResolve(specifier, context)
		}

		// Relative imports from staged modules: redirect root/src utils, types, registry
		// at any nesting depth (e.g. ../utils, ../../utils, ./utils from src/test.ts).
		if (specifier.startsWith('./') || specifier.startsWith('../')) {
			if (context.parentURL.startsWith(stagedPrefix)) {
				const compatTarget = matchCompatTarget(context.parentURL, specifier)
				if (compatTarget) {
					return { url: compatTarget, shortCircuit: true }
				}
			}

			// Support extensionless sibling/nested imports (e.g. ./sveltekit-dev, ../shared/modernjs, ../src/test).
			const parentDir = path.dirname(fileURLToPath(context.parentURL))
			const candidate = path.resolve(parentDir, specifier)
			if (!fs.existsSync(candidate) || fs.statSync(candidate).isDirectory()) {
				for (const ext of ['.ts', '.mts', '.mjs', '.js', '.d.ts']) {
					if (fs.existsSync(candidate + ext)) {
						return { url: pathToFileURL(candidate + ext).href, shortCircuit: true }
					}
				}
				for (const idx of ['index.ts', 'index.mts', 'index.mjs', 'index.js']) {
					const idxPath = path.join(candidate, idx)
					if (fs.existsSync(idxPath)) {
						return { url: pathToFileURL(idxPath).href, shortCircuit: true }
					}
				}
			}
			return nextResolve(specifier, context)
		}

		// Provide minimal non-GHA shim for top-level @actions/core and @actions/cache imports.
		if (specifier === '@actions/core' || specifier === '@actions/cache') {
			try {
				return nextResolve(specifier, { ...context, parentURL: depsParentURL })
			} catch {
				return { url: actionsShimURL, shortCircuit: true }
			}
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
