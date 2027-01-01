import fs from 'node:fs'
import path from 'node:path'
import YAML from 'yaml'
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

const NUXT_PACKAGES: Record<string, string> = {
	'nuxt': 'packages/nuxt',
	'@nuxt/kit': 'packages/kit',
	'@nuxt/nitro-server': 'packages/nitro-server',
	'@nuxt/schema': 'packages/schema',
	'@nuxt/vite-builder': 'packages/vite',
	'@nuxt/webpack-builder': 'packages/webpack',
	'@nuxt/rspack-builder': 'packages/rspack',
}

const NUXT_OPTIONAL_PACKAGES: Record<string, string> = {
	'@nuxt/nitro-compat': 'packages/nitro-compat',
	'@nuxt/nitro-v3-server': 'packages/nitro-v3-server',
	'@nuxt/nitropack-server': 'packages/nitropack-server',
	'@nuxt/rsbuild-builder': 'packages/rsbuild',
	'@nuxt/vite-server': 'packages/vite-server',
}

export async function createNuxtAdapter(spec: any) {
	const producerPath = spec.producer_host_dir || path.resolve(spec.workspace || '/work/workspace', 'nuxt')
	let prNewSha = spec.pr_new || ''
	let packedTarballs: Record<string, string> = {}
	let nuxtPins: Record<string, string> = {}

	const context: AdapterContext = {
		name: 'nuxt',
		producerRepo: spec.producer_repo || 'nuxt/nuxt',
		producerPath,
		producerMajor: Number(spec.producer_major || 4),
		producerVersion: String(spec.producer_version || ''),
		primaryPackages: ['nuxt'],
		ecosystemCIEnvValue: 'true',
		packOverridesForYarn: true,
		injectDevDependencies: true,
		enforcePnpmLockfileOverrides: false,

		async prepareProducerOverrides(_dir, pkg, options, repoOverrides) {
			const overrides: Overrides = {}
			const resolutionPins = new Set<string>()
			const expectedProofs: Record<string, ExpectedPackageProof> = {}
			const major = context.producerMajor

			if (options.release) {
				overrides.nuxt = options.release
				expectedProofs.nuxt = { mode: 'release', version: options.release, strictAllCopies: true }
			} else if (prNewSha) {
				for (const name of Object.keys(NUXT_PACKAGES)) {
					overrides[name] = `https://pkg.pr.new/nuxt/nuxt/${name}@${prNewSha}`
				}
				for (const name of Object.keys(NUXT_OPTIONAL_PACKAGES)) {
					overrides[name] = `https://pkg.pr.new/nuxt/nuxt/${name}@${prNewSha}`
					resolutionPins.add(name)
				}
				expectedProofs.nuxt = {
					mode: 'url',
					url: `https://pkg.pr.new/nuxt/nuxt/nuxt@${prNewSha}`,
					strictAllCopies: true,
				}
			} else {
				for (const [name, tgz] of Object.entries(packedTarballs)) {
					overrides[name] = `file:${tgz}`
					if (NUXT_OPTIONAL_PACKAGES[name]) {
						resolutionPins.add(name)
					}
				}
				const nuxtPkgDir = path.join(context.producerPath, 'packages', 'nuxt')
				if (fs.existsSync(path.join(nuxtPkgDir, 'package.json'))) {
					expectedProofs.nuxt = computeLocalDirProof(nuxtPkgDir, true)
				}
			}

			// Promote @nuxt/nitropack-server on Nuxt 5 when downstream declares nitropack.
			if (major >= 5 && (pkg.dependencies?.nitropack || pkg.devDependencies?.nitropack)) {
				resolutionPins.delete('@nuxt/nitropack-server')
			}

			// Ecosystem resolution pins from Nuxt's manifests.
			const setPin = (name: string, val: string | undefined) => {
				if (!val || repoOverrides[name] === false) return
				if (repoOverrides[name] != null && repoOverrides[name] !== true) return
				overrides[name] = val
				if (repoOverrides[name] !== true) {
					resolutionPins.add(name)
				}
			}

			setPin('rollup', nuxtPins.rollup)
			if (major >= 4) {
				setPin('vite', nuxtPins.vite)
				setPin('@vitejs/plugin-vue', nuxtPins['@vitejs/plugin-vue'])
				setPin('@vitejs/plugin-vue-jsx', nuxtPins['@vitejs/plugin-vue-jsx'])
			}
			setPin('@unhead/vue', nuxtPins['@unhead/vue'])
			setPin('unhead', nuxtPins['@unhead/vue'])

			const nitroVer = process.env.NITRO_VERSION || spec.nitro_version || ''
			if (major >= 5) {
				setPin('nitro', nitroVer === 'v3 nightly' ? 'npm:nitro-nightly@latest' : nuxtPins.nitro)
			} else if (nitroVer === 'v3 nightly') {
				setPin('nitro', 'npm:nitro-nightly@3x')
				setPin('nitropack', 'npm:nitro-nightly@3x')
				setPin('h3', 'npm:h3-nightly@2.0.0-1718872656.6765a6e')
			} else if (nitroVer === 'v2 nightly') {
				setPin('nitropack', 'npm:nitropack-nightly@latest')
				setPin('h3', 'npm:h3-nightly@latest')
			} else {
				setPin('nitropack', nuxtPins.nitropack)
			}

			if (repoOverrides.vue !== false && nuxtPins.vue) {
				setPin('vue', nuxtPins.vue)
				setPin('@vue/compiler-sfc', nuxtPins.vue)
				if (/^[~^]?3/.test(nuxtPins.vue)) {
					for (const sub of [
						'@vue/compiler-ssr',
						'@vue/runtime-dom',
						'@vue/server-renderer',
						'@vue/compiler-core',
						'@vue/reactivity',
						'@vue/shared',
						'@vue/compiler-dom',
						'@vue/runtime-core',
					]) {
						setPin(sub, nuxtPins.vue)
					}
				}
			}

			return { overrides, resolutionPins, expectedProofs }
		},

		async afterInstall(dir) {
			// Preserve Nuxt 4 .nuxtrc workaround from nuxt-ecosystem-ci/utils.ts
			if (context.producerMajor === 4) {
				const nuxtrc = path.join(dir, '.nuxtrc')
				const prev = fs.existsSync(nuxtrc) ? fs.readFileSync(nuxtrc, 'utf8') : ''
				if (!prev.includes('typescript.tsConfig.compilerOptions.noUncheckedIndexedAccess=false')) {
					fs.writeFileSync(
						nuxtrc,
						`${prev}\ntypescript.tsConfig.compilerOptions.noUncheckedIndexedAccess=false\n`,
						'utf8',
					)
				}
			}
		},
	}

	function extractPinsFromManifests(rootPkg: Record<string, any>, wsData: Record<string, any>) {
		const combined: Record<string, string> = {}
		const collect = (obj: any) => {
			if (!obj || typeof obj !== 'object') return
			for (const [k, v] of Object.entries(obj)) {
				if (typeof v === 'string' && !v.startsWith('catalog:') && !v.startsWith('workspace:')) {
					combined[k] = v
				}
			}
		}
		collect(rootPkg.devDependencies)
		collect(rootPkg.resolutions)
		collect(wsData.catalog)
		if (wsData.catalogs && typeof wsData.catalogs === 'object') {
			for (const cat of Object.values(wsData.catalogs)) {
				collect(cat)
			}
		}
		collect(wsData.overrides)
		nuxtPins = combined
	}

	async function loadRemoteManifests(repo: string, sha: string) {
		const fetchText = async (file: string) => {
			const res = await fetch(`https://raw.githubusercontent.com/${repo}/${sha}/${file}`)
			return res.ok ? await res.text() : ''
		}
		const nuxtPkgText = await fetchText('packages/nuxt/package.json')
		const rootPkgText = await fetchText('package.json')
		const wsText = await fetchText('pnpm-workspace.yaml')
		if (nuxtPkgText) {
			const nuxtPkg = JSON.parse(nuxtPkgText)
			context.producerVersion = String(nuxtPkg.version || '')
			context.producerMajor = parseMajorVersion(context.producerVersion || '4')
		}
		const rootPkg = rootPkgText ? JSON.parse(rootPkgText) : {}
		const wsData = wsText ? (YAML.parse(wsText) || {}) : {}
		extractPinsFromManifests(rootPkg, wsData)
	}

	async function packLocalNuxt(nuxtDir: string) {
		const packDir = path.join(nuxtDir, '.ecosystem-ci-pack')
		fs.mkdirSync(packDir, { recursive: true })
		packedTarballs = {}
		for (const [name, rel] of Object.entries({ ...NUXT_PACKAGES, ...NUXT_OPTIONAL_PACKAGES })) {
			const pkgDir = path.join(nuxtDir, rel)
			if (!fs.existsSync(path.join(pkgDir, 'package.json'))) continue
			const existing = fs.readdirSync(packDir).find((f) =>
				f.startsWith(name.replace('@', '').replace('/', '-') + '-') && f.endsWith('.tgz'),
			)
			if (existing) {
				packedTarballs[name] = path.join(packDir, existing)
				continue
			}
			setCwd(pkgDir)
			const out = await $`pnpm pack --pack-destination ${packDir}`
			const tgzLine = out.split('\n').map((l) => l.trim()).filter((l) => l.endsWith('.tgz')).pop()
			if (tgzLine) {
				packedTarballs[name] = path.isAbsolute(tgzLine) ? tgzLine : path.join(packDir, tgzLine)
			}
		}
	}

	async function prepareProducer(s: any) {
		if (s.release) {
			context.producerVersion = s.release
			context.producerMajor = parseMajorVersion(s.release)
			return { major: context.producerMajor, version: s.release, source: 'release', producerPath }
		}

		// Try pkg.pr.new unless SKIP_PKG_PR_NEW or forced source build / prebuilt dir / local checkout.
		if (!s.local && !s.verify && !s.no_registry && !process.env.SKIP_PKG_PR_NEW && !s.producer_tag && s.producer_commit && !s.prebuilt_producer_dir) {
			const probe = `https://pkg.pr.new/nuxt/nuxt/nuxt@${s.producer_commit}`
			try {
				const res = await fetch(probe, { method: 'HEAD' })
				if (res.ok) {
					prNewSha = s.producer_commit
					await loadRemoteManifests(context.producerRepo, prNewSha)
					return {
						major: context.producerMajor,
						version: context.producerVersion || `pr.new@${prNewSha.slice(0, 7)}`,
						source: 'provider:pkg.pr.new',
						producerPath,
						prNew: prNewSha,
					}
				}
			} catch {
				// fallback to source build
			}
		}

		const prebuiltDir = s.prebuilt_producer_dir
		if (prebuiltDir && fs.existsSync(path.join(prebuiltDir, 'packages', 'nuxt', 'package.json'))) {
			context.producerPath = prebuiltDir
			const nuxtPkg = JSON.parse(fs.readFileSync(path.join(prebuiltDir, 'packages', 'nuxt', 'package.json'), 'utf8'))
			context.producerVersion = String(nuxtPkg.version || '')
			context.producerMajor = parseMajorVersion(context.producerVersion || '4')
			const rootPkg = JSON.parse(fs.readFileSync(path.join(prebuiltDir, 'package.json'), 'utf8'))
			const wsFile = path.join(prebuiltDir, 'pnpm-workspace.yaml')
			const wsData = fs.existsSync(wsFile) ? (YAML.parse(fs.readFileSync(wsFile, 'utf8')) || {}) : {}
			extractPinsFromManifests(rootPkg, wsData)
			await packLocalNuxt(prebuiltDir)
			return {
				major: context.producerMajor,
				version: context.producerVersion,
				source: s.prebuilt_producer_source || 'cache',
				producerPath: prebuiltDir,
			}
		}

		if (!(s.local && fs.existsSync(path.join(producerPath, 'package.json')))) {
			await setupRepo({
				repo: context.producerRepo,
				dir: producerPath,
				branch: s.producer_branch || '4.x',
				tag: s.producer_tag,
				commit: s.producer_commit,
				shallow: true,
			})
		}
		setPhase('producer_build')
		setCwd(producerPath)
		await $`pnpm install --frozen-lockfile`
		await $`pnpm run dev:prepare`
		await $`pnpm run build`
		if (s.verify) {
			await $`pnpm run test`
		}

		const nuxtPkg = JSON.parse(fs.readFileSync(path.join(producerPath, 'packages', 'nuxt', 'package.json'), 'utf8'))
		context.producerPath = producerPath
		context.producerVersion = String(nuxtPkg.version || '')
		context.producerMajor = parseMajorVersion(context.producerVersion || '4')
		const rootPkg = JSON.parse(fs.readFileSync(path.join(producerPath, 'package.json'), 'utf8'))
		const wsFile = path.join(producerPath, 'pnpm-workspace.yaml')
		const wsData = fs.existsSync(wsFile) ? (YAML.parse(fs.readFileSync(wsFile, 'utf8')) || {}) : {}
		extractPinsFromManifests(rootPkg, wsData)
		await packLocalNuxt(producerPath)

		return { major: context.producerMajor, version: context.producerVersion, source: 'source_build', producerPath }
	}

	function buildRunOptions(args: { spec: any; prepared: any; stagedDir: string; suiteWorkspace: string }): RunOptions {
		return {
			root: args.stagedDir,
			workspace: args.suiteWorkspace,
			nuxtPath: args.prepared.producerPath,
			nuxtMajor: args.prepared.major,
			nuxtRepo: context.producerRepo,
			release: args.spec.release || undefined,
			prNew: args.prepared.prNew || undefined,
			nitroRef: args.spec.nitro_ref || undefined,
			h3Ref: args.spec.h3_ref || undefined,
			verify: Boolean(args.spec.verify),
			skipGit: false,
		}
	}

	return { context, prepareProducer, buildRunOptions }
}
