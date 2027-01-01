import fs from 'node:fs'
import path from 'node:path'
import {
	$,
	parseMajorVersion,
	setCwd,
	setPhase,
	setupRepo,
	stringifyPackageJson,
	type AdapterContext,
	type ExpectedPackageProof,
} from '../utils.ts'
import { REGISTRY_ADDRESS, startRegistry } from '../registry.ts'
import type { Overrides, RunOptions } from '../types.d.ts'

interface VuePackageInfo {
	name: string
	dirName: string
	version: string
	hashedVersion: string
	directory: string
}

export async function createVueAdapter(spec: any) {
	const producerPath = spec.producer_host_dir || path.resolve(spec.workspace || '/work/workspace', 'core')
	let vuePackages: VuePackageInfo[] = []
	let useVerdaccio = false

	const context: AdapterContext = {
		name: 'vue',
		producerRepo: spec.producer_repo || 'vuejs/core',
		producerPath,
		producerMajor: Number(spec.producer_major || 3),
		producerVersion: String(spec.producer_version || ''),
		primaryPackages: ['vue'],
		ecosystemCIEnvValue: 'vue',
		injectDevDependencies: false,
		enforcePnpmLockfileOverrides: false,

		async prepareProducerOverrides(_dir, _pkg, options) {
			const overrides: Overrides = {}
			const expectedProofs: Record<string, ExpectedPackageProof> = {}
			const versionSuffix = options.overrideVueVersion || ''

			if (options.release) {
				if (options.release.startsWith('@')) {
					const sha = options.release.slice(1)
					for (const vp of vuePackages) {
						const url = `https://pkg.pr.new/${vp.name}@${sha}`
						overrides[`${vp.name}${versionSuffix}`] = url
					}
					expectedProofs.vue = {
						mode: 'url',
						url: `https://pkg.pr.new/vue@${sha}`,
						strictAllCopies: true,
					}
				} else {
					for (const vp of vuePackages) {
						overrides[`${vp.name}${versionSuffix}`] = options.release
					}
					expectedProofs.vue = {
						mode: 'release',
						version: options.release,
						strictAllCopies: true,
					}
				}
				return { overrides, expectedProofs }
			}

			// Local build published to isolated in-worker Verdaccio registry.
			for (const vp of vuePackages) {
				overrides[vp.name] = vp.hashedVersion
			}
			const vuePkg = vuePackages.find((p) => p.name === 'vue')
			if (vuePkg) {
				expectedProofs.vue = {
					mode: 'registry',
					version: vuePkg.hashedVersion,
					strictAllCopies: true,
				}
			}
			return {
				overrides,
				npmrcRegistry: useVerdaccio ? REGISTRY_ADDRESS : undefined,
				expectedProofs,
			}
		},
	}

	function discoverVuePackages(coreDir: string, shortSha: string): VuePackageInfo[] {
		const pkgsDir = path.join(coreDir, 'packages')
		const out: VuePackageInfo[] = []
		if (!fs.existsSync(pkgsDir)) return out
		for (const dirName of fs.readdirSync(pkgsDir).sort()) {
			const directory = path.join(pkgsDir, dirName)
			const pkgFile = path.join(directory, 'package.json')
			if (!fs.existsSync(pkgFile)) continue
			const pkg = JSON.parse(fs.readFileSync(pkgFile, 'utf8'))
			if (pkg.private) continue
			const version = String(pkg.version || '3.0.0')
			const hashedVersion = version.includes(shortSha) ? version : `${version}-${shortSha}`
			out.push({ name: pkg.name, dirName, version, hashedVersion, directory })
		}
		return out
	}

	async function prepareProducer(s: any) {
		const prebuiltDir = s.prebuilt_producer_dir
		const coreDir = prebuiltDir && fs.existsSync(path.join(prebuiltDir, 'packages', 'vue', 'package.json'))
			? prebuiltDir
			: producerPath

		if (coreDir === producerPath && !(s.local && fs.existsSync(path.join(coreDir, 'package.json')))) {
			await setupRepo({
				repo: context.producerRepo,
				dir: coreDir,
				branch: s.producer_branch || 'main',
				tag: s.producer_tag,
				commit: s.producer_commit,
				shallow: true,
			})
		}

		setCwd(coreDir)
		let shortSha = 'local'
		if (s.producer_commit) {
			shortSha = String(s.producer_commit).slice(0, 7)
		} else if (fs.existsSync(path.join(coreDir, '.git'))) {
			shortSha = (await $`git log -1 --pretty=format:%h`).trim()
		}

		vuePackages = discoverVuePackages(coreDir, shortSha)
		const vuePkg = vuePackages.find((p) => p.name === 'vue')
		context.producerPath = coreDir
		context.producerVersion = vuePkg?.version || '3.5.0'
		context.producerMajor = parseMajorVersion(context.producerVersion)

		// Try pkg.pr.new preview when not forced to source build / local / release / tag.
		if (!s.release && !s.verify && !s.no_registry && !s.local && !s.producer_tag && shortSha !== 'local') {
			try {
				const res = await fetch(`https://pkg.pr.new/vuejs/core/vue@${shortSha}`, { method: 'HEAD' })
				if (res.ok) {
					s.release = `@${shortSha}`
				}
			} catch {
				// fallback to source build + Verdaccio
			}
		}

		if (s.release) {
			return {
				major: context.producerMajor,
				version: s.release.startsWith('@') ? `${context.producerVersion}-${s.release.slice(1)}` : s.release,
				source: s.release.startsWith('@') ? 'provider:pkg.pr.new' : 'release',
				release: s.release,
				producerPath: coreDir,
			}
		}

		// Local build + publish into isolated on-demand Verdaccio registry (localhost:6173).
		const needsBuild = !fs.existsSync(path.join(coreDir, 'packages', 'vue', 'dist'))
		if (needsBuild) {
			setPhase('producer_build')
			setCwd(coreDir)
			await $`pnpm install --no-frozen-lockfile`
			await $`pnpm run build --release`
			await $`pnpm run build-dts`
			if (s.verify) {
				await $`pnpm run test`
			}
		}

		// During `build_producer`, stop after building dist/ so the clean built tree can be cached;
		// each suite worker spins up its own isolated Verdaccio server and publishes in seconds.
		if (s.action === 'build_producer') {
			return {
				major: context.producerMajor,
				version: vuePkg?.version || context.producerVersion,
				source: 'source_build',
				producerPath: coreDir,
			}
		}

		useVerdaccio = true
		await startRegistry()

		// Publish hashed versions to isolated worker Verdaccio registry.
		setPhase('producer_publish')
		const pkgNames = new Set(vuePackages.map((p) => p.name))
		const versionByName = Object.fromEntries(vuePackages.map((p) => [p.name, p.hashedVersion]))
		for (const vp of vuePackages) {
			const pkgFile = path.join(vp.directory, 'package.json')
			const original = fs.readFileSync(pkgFile, 'utf8')
			const pkg = JSON.parse(original)
			pkg.version = vp.hashedVersion
			for (const field of ['dependencies', 'devDependencies', 'peerDependencies']) {
				if (!pkg[field]) continue
				for (const dep of Object.keys(pkg[field])) {
					if (pkgNames.has(dep)) {
						pkg[field][dep] = versionByName[dep]
					}
				}
			}
			fs.writeFileSync(pkgFile, stringifyPackageJson(pkg, original), 'utf8')
			fs.writeFileSync(path.join(vp.directory, '.npmrc'), '//localhost:6173/:_authToken=dummy\n', 'utf8')
			setCwd(vp.directory)
			await $`pnpm publish --access public --registry ${REGISTRY_ADDRESS} --no-git-checks --tag ecosystem-ci`
		}

		return {
			major: context.producerMajor,
			version: vuePkg?.hashedVersion || context.producerVersion,
			source: needsBuild ? 'source_build+verdaccio' : 'cache+verdaccio',
			producerPath: coreDir,
		}
	}

	function buildRunOptions(args: { spec: any; prepared: any; stagedDir: string; suiteWorkspace: string }): RunOptions {
		return {
			root: args.stagedDir,
			workspace: args.suiteWorkspace,
			vuePath: args.prepared.producerPath,
			vueVersion: args.prepared.version,
			release: args.spec.release || undefined,
			verify: Boolean(args.spec.verify),
			skipGit: false,
		}
	}

	return { context, prepareProducer, buildRunOptions }
}
