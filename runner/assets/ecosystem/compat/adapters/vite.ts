import fs from 'node:fs'
import path from 'node:path'
import {
	$,
	computeLocalDirProof,
	parseMajorVersion,
	setCwd,
	setPhase,
	setupRepo,
	type AdapterContext,
	type ExpectedPackageProof,
} from '../utils.ts'
import type { Overrides, RunOptions } from '../types.d.ts'

export async function createViteAdapter(spec: any) {
	const producerPath = spec.producer_host_dir || path.resolve(spec.workspace || '/work/workspace', 'vite')
	let viteDeps: Record<string, string> = {}
	let rolldownRelease = spec.rolldown_release || ''

	const context: AdapterContext = {
		name: 'vite',
		producerRepo: spec.producer_repo || 'vitejs/vite',
		producerPath,
		producerMajor: Number(spec.producer_major || 8),
		producerVersion: String(spec.producer_version || ''),
		primaryPackages: ['vite'],
		ecosystemCIEnvValue: 'true',
		packOverridesForYarn: true,
		injectDevDependencies: true,
		enforcePnpmLockfileOverrides: true,

		async prepareProducerOverrides(_dir, _pkg, options, repoOverrides) {
			const overrides: Overrides = {}
			const expectedProofs: Record<string, ExpectedPackageProof> = {}
			const resolutionPins = new Set<string>()

			if (options.release) {
				overrides.vite = options.release
				if (options.release.startsWith('https://')) {
					expectedProofs.vite = { mode: 'url', url: options.release, strictAllCopies: true }
				} else {
					expectedProofs.vite = { mode: 'release', version: options.release, strictAllCopies: true }
				}
			} else {
				const vitePkgDir = path.join(context.producerPath, 'packages', 'vite')
				overrides.vite = repoOverrides.vite || vitePkgDir
				if (fs.existsSync(path.join(vitePkgDir, 'package.json'))) {
					expectedProofs.vite = computeLocalDirProof(vitePkgDir, true)
				}
				const legacyDir = path.join(context.producerPath, 'packages', 'plugin-legacy')
				if (fs.existsSync(path.join(legacyDir, 'package.json')) && repoOverrides['@vitejs/plugin-legacy'] == null) {
					overrides['@vitejs/plugin-legacy'] = legacyDir
				}
			}

			// Propagate Vite's rollup version unless explicitly disabled.
			if (repoOverrides.rollup !== false && viteDeps.rollup) {
				overrides.rollup = viteDeps.rollup
				resolutionPins.add('rollup')
			}

			// Pass through any Vite dependency requested via `overrides: { <dep>: true }` (e.g. esbuild, postcss).
			for (const [k, v] of Object.entries(repoOverrides)) {
				if (v === true && viteDeps[k]) {
					overrides[k] = viteDeps[k]
					resolutionPins.add(k)
				}
			}

			// Auto-guard legacy vitest<3.2.0 peer dep on vite unless disabled (e.g. waku sets vitest: false).
			if (repoOverrides.vitest !== false) {
				overrides['vitest@<3.2.0>vite'] = '^6.3.5'
				resolutionPins.add('vitest@<3.2.0>vite')
			}

			// Rolldown preview override if requested.
			if (rolldownRelease || options.rolldownRelease) {
				const rd = rolldownRelease || options.rolldownRelease!
				overrides.rolldown = rd
				resolutionPins.add('rolldown')
				expectedProofs.rolldown = { mode: 'url', url: rd, strictAllCopies: false }
			}

			return { overrides, resolutionPins, expectedProofs }
		},
	}

	async function loadViteDepsFromLocal(viteDir: string) {
		try {
			const pkg = JSON.parse(fs.readFileSync(path.join(viteDir, 'packages', 'vite', 'package.json'), 'utf8'))
			viteDeps = { ...(pkg.dependencies || {}), ...(pkg.optionalDependencies || {}) }
		} catch {
			viteDeps = {}
		}
	}

	async function loadViteDepsFromRelease(release: string) {
		try {
			const pacote = (await import('pacote')).default
			const specStr = release.startsWith('https://') ? release : `vite@${release}`
			const manifest = await pacote.manifest(specStr)
			viteDeps = { ...(manifest.dependencies || {}), ...(manifest.optionalDependencies || {}) }
			context.producerVersion = String(manifest.version || '')
			context.producerMajor = parseMajorVersion(context.producerVersion || '8')
		} catch {
			viteDeps = {}
		}
	}

	async function resolveRolldownRef(ref: string): Promise<string> {
		if (!ref) return ''
		const url = ref.startsWith('https://') ? ref : `https://pkg.pr.new/rolldown@${ref}`
		const res = await fetch(url, { method: 'HEAD' })
		if (!res.ok) {
			throw new Error(`Rolldown preview unavailable at ${url} (HTTP ${res.status})`)
		}
		return url
	}

	async function prepareProducer(s: any) {
		if (s.rolldown_ref) {
			rolldownRelease = await resolveRolldownRef(s.rolldown_ref)
		}

		// Probe pkg.pr.new for commit previews unless forced to build from source or using rolldown override.
		if (!s.local && !s.release && !s.verify && !s.no_registry && !rolldownRelease && s.producer_commit && !s.prebuilt_producer_dir) {
			const previewURL = `https://pkg.pr.new/vite@${s.producer_commit}`
			try {
				const res = await fetch(previewURL, { method: 'HEAD' })
				if (res.ok) {
					s.release = previewURL
				}
			} catch {
				// fallback to source build
			}
		}

		if (s.release) {
			await loadViteDepsFromRelease(s.release)
			return {
				major: context.producerMajor || 8,
				version: context.producerVersion || s.release,
				source: s.release.startsWith('https://') ? 'provider:pkg.pr.new' : 'release',
				producerPath,
				release: s.release,
				rolldownRelease,
			}
		}

		const prebuiltDir = s.prebuilt_producer_dir
		if (prebuiltDir && fs.existsSync(path.join(prebuiltDir, 'packages', 'vite', 'package.json'))) {
			context.producerPath = prebuiltDir
			await loadViteDepsFromLocal(prebuiltDir)
			const pkg = JSON.parse(fs.readFileSync(path.join(prebuiltDir, 'packages', 'vite', 'package.json'), 'utf8'))
			context.producerVersion = String(pkg.version || '')
			context.producerMajor = parseMajorVersion(context.producerVersion || '8')
			return {
				major: context.producerMajor,
				version: context.producerVersion,
				source: s.prebuilt_producer_source || 'cache',
				producerPath: prebuiltDir,
				rolldownRelease,
			}
		}

		if (!(s.local && fs.existsSync(path.join(producerPath, 'package.json')))) {
			await setupRepo({
				repo: context.producerRepo,
				dir: producerPath,
				branch: s.producer_branch || 'main',
				tag: s.producer_tag,
				commit: s.producer_commit,
				shallow: true,
			})
		}
		setPhase('producer_build')
		setCwd(producerPath)
		if (rolldownRelease) {
			// Apply rolldown override to vite monorepo before building.
			const wsFile = path.join(producerPath, 'pnpm-workspace.yaml')
			const YAML = (await import('yaml')).default
			const wsData = fs.existsSync(wsFile) ? (YAML.parse(fs.readFileSync(wsFile, 'utf8')) || {}) : {}
			wsData.overrides = { ...(wsData.overrides || {}), rolldown: rolldownRelease }
			wsData.minimumReleaseAge = 0
			wsData.blockExoticSubdeps = false
			wsData.trustPolicy = 'off'
			fs.writeFileSync(wsFile, YAML.stringify(wsData), 'utf8')
			await $`pnpm install --no-frozen-lockfile --strict-peer-dependencies false`
		} else {
			await $`pnpm install --frozen-lockfile`
		}
		await $`pnpm run build`
		if (s.verify) {
			await $`pnpm run test`
		}

		await loadViteDepsFromLocal(producerPath)
		const pkg = JSON.parse(fs.readFileSync(path.join(producerPath, 'packages', 'vite', 'package.json'), 'utf8'))
		context.producerPath = producerPath
		context.producerVersion = String(pkg.version || '')
		context.producerMajor = parseMajorVersion(context.producerVersion || '8')
		return {
			major: context.producerMajor,
			version: context.producerVersion,
			source: rolldownRelease ? 'source_build+rolldown_preview' : 'source_build',
			producerPath,
			rolldownRelease,
		}
	}

	function buildRunOptions(args: { spec: any; prepared: any; stagedDir: string; suiteWorkspace: string }): RunOptions {
		return {
			root: args.stagedDir,
			workspace: args.suiteWorkspace,
			vitePath: args.prepared.producerPath,
			viteMajor: args.prepared.major,
			release: args.spec.release || undefined,
			rolldownRelease: args.prepared.rolldownRelease || undefined,
			verify: Boolean(args.spec.verify),
			skipGit: false,
		}
	}

	return { context, prepareProducer, buildRunOptions }
}
