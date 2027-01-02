// Generic, data-driven producer preparation & override provider for Commitkin.
// All producer-specific values come from normal ecosystem.yml configuration —
// zero per-repo adapter files or hardcoded project branches.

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
	stringifyPackageJson,
	type AdapterContext,
	type ExpectedPackageProof,
} from './utils.ts'
import { REGISTRY_ADDRESS, startRegistry } from './registry.ts'
import type { Overrides, RunOptions } from './types.d.ts'

export interface ProducerConfig {
	repo?: string
	ecosystem?: string
	default_branch?: string
	primary_packages?: string[]
	packages?: Record<string, string>
	optional_packages?: Record<string, string>
	packages_dir?: string
	install_command?: string
	build_commands?: string[]
	verify_command?: string
	build_env?: Record<string, string>
	override_mode?: 'dir' | 'pack' | 'verdaccio' | 'bundler_path' | ''
	pack_for_yarn?: boolean
	inject_dev_dependencies?: boolean
	enforce_pnpm_lockfile_overrides?: boolean
	preview_url?: string
	preview_package_url?: string
	preview_mode?: 'url' | 'tarball_unpack' | ''
	preview_unpack_dir?: string
	passthrough_deps_from?: string
	auto_passthrough_deps?: string[]
	static_overrides?: Record<string, string>
	resolution_pins?: string[]
	resolution_pin_aliases?: Record<string, string>
	yarn_preapprove?: string[]
	ecosystem_ci_env?: string
	path_option?: string
	major_option?: string
	version_option?: string
	after_install_lines?: Record<string, string>
	after_install_major?: number
	manifest?: string
}

interface DiscoveredPackage {
	name: string
	relPath: string
	directory: string
	version: string
	hashedVersion: string
	optional: boolean
}

function renderTemplate(tpl: string, vars: Record<string, string>): string {
	let out = tpl
	for (const [k, v] of Object.entries(vars)) {
		out = out.replaceAll(`{${k}}`, v)
	}
	return out
}

function detectInstallCommand(dir: string, configured?: string): string {
	if (configured) return configured
	if (fs.existsSync(path.join(dir, 'pnpm-lock.yaml'))) return 'pnpm install --frozen-lockfile'
	if (fs.existsSync(path.join(dir, 'yarn.lock'))) return 'yarn install'
	return 'npm install --no-audit --no-fund'
}

function detectBuildCommands(dir: string, configured?: string[]): string[] {
	if (configured && configured.length > 0) return configured
	if (fs.existsSync(path.join(dir, 'pnpm-lock.yaml'))) return ['pnpm run build']
	return ['npm run build --if-present']
}

function discoverPackages(producerPath: string, cfg: ProducerConfig, shortSha: string): DiscoveredPackage[] {
	const out: DiscoveredPackage[] = []
	const seen = new Set<string>()
	const addDir = (expectedName: string | null, relPath: string, optional: boolean) => {
		const directory = path.resolve(producerPath, relPath)
		const pkgFile = path.join(directory, 'package.json')
		if (!fs.existsSync(pkgFile)) return
		const pkg = JSON.parse(fs.readFileSync(pkgFile, 'utf8'))
		if (!expectedName && pkg.private) return
		const name = expectedName || String(pkg.name || '')
		if (!name || seen.has(name)) return
		seen.add(name)
		const version = String(pkg.version || '0.0.0')
		const hashedVersion = shortSha && !version.includes(shortSha) ? `${version}-${shortSha}` : version
		out.push({ name, relPath, directory, version, hashedVersion, optional })
	}

	if (cfg.packages && Object.keys(cfg.packages).length > 0) {
		for (const [name, rel] of Object.entries(cfg.packages)) {
			addDir(name, rel, false)
		}
		for (const [name, rel] of Object.entries(cfg.optional_packages || {})) {
			addDir(name, rel, true)
		}
		return out
	}

	if (cfg.manifest) {
		const relDir = path.dirname(cfg.manifest)
		const pkgFile = path.join(producerPath, cfg.manifest)
		if (fs.existsSync(pkgFile)) {
			const pkg = JSON.parse(fs.readFileSync(pkgFile, 'utf8'))
			if (cfg.primary_packages?.[0] && pkg.name !== cfg.primary_packages[0]) {
				throw new Error(`Producer package ${pkg.name} does not match expected ${cfg.primary_packages[0]}`)
			}
			addDir(pkg.name, relDir, false)
		}
		return out
	}

	const scanDir = cfg.packages_dir || (fs.existsSync(path.join(producerPath, 'packages')) ? 'packages' : '')
	if (scanDir) {
		const pkgsRoot = path.join(producerPath, scanDir)
		if (fs.existsSync(pkgsRoot)) {
			for (const entry of fs.readdirSync(pkgsRoot).sort()) {
				const rel = path.posix.join(scanDir, entry)
				addDir(null, rel, false)
			}
		}
	}
	if (out.length === 0) {
		addDir(null, '.', false)
	}
	return out
}

function extractManifestPins(rootPkg: Record<string, any>, wsData: Record<string, any>): Record<string, string> {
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
	return combined
}

async function fetchWithRetryHead(url: string, retries: number): Promise<Response | null> {
	for (let attempt = 0; attempt < retries; attempt++) {
		try {
			const res = await fetch(url, { method: 'HEAD', redirect: 'manual' })
			if (res.status >= 200 && res.status < 400) return res
			if (res.status !== 503) return null
			const wait = Number(res.headers.get('retry-after')) || 15
			await new Promise((r) => setTimeout(r, Math.min(wait, 60) * 1000))
		} catch {
			return null
		}
	}
	return null
}

export async function createProducer(spec: any) {
	const cfg: ProducerConfig = spec.producer || {}
	const producerRepo = spec.producer_repo || cfg.repo || ''
	const repoShortName = producerRepo.split('/').pop() || spec.adapter || 'producer'
	const producerPath = spec.producer_host_dir || path.resolve(spec.workspace || '/work/workspace', repoShortName)

	let packages: DiscoveredPackage[] = []
	let passthroughDeps: Record<string, string> = {}
	let manifestPins: Record<string, string> = {}
	let packedTarballs: Record<string, string> = {}
	let previewCommit = spec.pr_new || ''
	let previewSingleURL = ''
	let useVerdaccio = false
	let rolldownRelease = spec.rolldown_release || ''

	const primaryPackages =
		cfg.primary_packages && cfg.primary_packages.length > 0
			? [...cfg.primary_packages]
			: Object.keys(cfg.packages || {}).slice(0, 1)

	const context: AdapterContext = {
		name: spec.adapter || repoShortName,
		producerRepo,
		producerPath,
		producerMajor: Number(spec.producer_major || 0),
		producerVersion: String(spec.producer_version || ''),
		primaryPackages,
		yarnPreapprove: cfg.yarn_preapprove,
		ecosystemCIEnvValue: cfg.ecosystem_ci_env || 'true',
		packOverridesForYarn: Boolean(cfg.pack_for_yarn),
		injectDevDependencies: cfg.inject_dev_dependencies ?? true,
		enforcePnpmLockfileOverrides: cfg.enforce_pnpm_lockfile_overrides ?? true,
		mirrorAllowedVersions: cfg.override_mode === 'verdaccio',
		pathOption: cfg.path_option,

		async prepareProducerOverrides(_dir, pkg, options, repoOverrides) {
			const overrides: Overrides = {}
			const resolutionPins = new Set<string>()
			const expectedProofs: Record<string, ExpectedPackageProof> = {}
			const versionSuffix = options.overrideVueVersion || ''
			const primarySet = new Set(context.primaryPackages)
			const pm = (options.agent || 'pnpm').split('@')[0]

			if (options.release) {
				if (options.release.startsWith('@') && cfg.preview_package_url) {
					const sha = options.release.slice(1)
					const list = packages.length > 0 ? packages.map((p) => p.name) : context.primaryPackages
					for (const name of list) {
						overrides[`${name}${versionSuffix}`] = renderTemplate(cfg.preview_package_url, {
							name,
							commit: sha,
							short_sha: sha,
						})
					}
					for (const prim of context.primaryPackages) {
						expectedProofs[prim] = {
							mode: 'url',
							url: renderTemplate(cfg.preview_package_url, { name: prim, commit: sha, short_sha: sha }),
							strictAllCopies: true,
						}
					}
				} else {
					const list = packages.length > 0 ? packages.map((p) => p.name) : context.primaryPackages
					for (const name of list) {
						overrides[`${name}${versionSuffix}`] = options.release
					}
					for (const prim of context.primaryPackages) {
						expectedProofs[prim] = options.release.startsWith('https://')
							? { mode: 'url', url: options.release, strictAllCopies: true }
							: { mode: 'release', version: options.release, strictAllCopies: true }
					}
				}
			} else if (previewCommit && cfg.preview_package_url) {
				const shortSha = previewCommit.slice(0, 7)
				const reqNames = Object.keys(cfg.packages || {})
				const optNames = Object.keys(cfg.optional_packages || {})
				const allNames =
					reqNames.length > 0
						? [...reqNames, ...optNames]
						: packages.length > 0
							? packages.map((p) => p.name)
							: context.primaryPackages
				const optSet = new Set(optNames)
				for (const name of allNames) {
					overrides[name] = renderTemplate(cfg.preview_package_url, {
						name,
						commit: previewCommit,
						short_sha: shortSha,
					})
					if (optSet.has(name)) resolutionPins.add(name)
				}
				for (const prim of context.primaryPackages) {
					expectedProofs[prim] = {
						mode: 'url',
						url: renderTemplate(cfg.preview_package_url, {
							name: prim,
							commit: previewCommit,
							short_sha: shortSha,
						}),
						strictAllCopies: true,
					}
				}
			} else if (previewSingleURL) {
				for (const prim of context.primaryPackages) {
					overrides[prim] = previewSingleURL
					expectedProofs[prim] = { mode: 'url', url: previewSingleURL, strictAllCopies: true }
				}
			} else if (useVerdaccio) {
				for (const p of packages) {
					overrides[p.name] = p.hashedVersion
					if (primarySet.has(p.name)) {
						expectedProofs[p.name] = {
							mode: 'registry',
							version: p.hashedVersion,
							strictAllCopies: true,
						}
					}
				}
			} else {
				for (const p of packages) {
					if (repoOverrides[p.name] === false) continue
					let target = p.directory
					if (cfg.override_mode === 'pack' && pm !== 'npm' && packedTarballs[p.name]) {
						target = `file:${packedTarballs[p.name]}`
					}
					if (repoOverrides[p.name] && typeof repoOverrides[p.name] === 'string') {
						overrides[p.name] = repoOverrides[p.name]
					} else {
						overrides[p.name] = target
					}
					if (p.optional) {
						resolutionPins.add(p.name)
					}
					if (primarySet.has(p.name) && fs.existsSync(path.join(p.directory, 'package.json'))) {
						expectedProofs[p.name] = computeLocalDirProof(p.directory, true)
					}
				}
			}

			// Auto-passthrough dependencies declared by the producer (e.g. rollup from vite).
			for (const dep of cfg.auto_passthrough_deps || []) {
				if (repoOverrides[dep] !== false && passthroughDeps[dep]) {
					overrides[dep] = passthroughDeps[dep]
					resolutionPins.add(dep)
				}
			}
			for (const [k, v] of Object.entries(repoOverrides)) {
				if (v === true && passthroughDeps[k]) {
					overrides[k] = passthroughDeps[k]
					resolutionPins.add(k)
				}
			}

			// Static compatibility overrides (e.g. peer-range guards), respecting repoOverrides[pkg] === false.
			for (const [k, v] of Object.entries(cfg.static_overrides || {})) {
				const guardKey = k.includes('>') ? k.split('@')[0] : k
				if (repoOverrides[k] !== false && repoOverrides[guardKey] !== false) {
					overrides[k] = v
					resolutionPins.add(k)
				}
			}

			// Optional manifest resolution pins (read from producer package.json / pnpm-workspace.yaml).
			const setPin = (name: string, val: string | undefined) => {
				if (!val || repoOverrides[name] === false) return
				if (repoOverrides[name] != null && repoOverrides[name] !== true) return
				overrides[name] = val
				if (repoOverrides[name] !== true) resolutionPins.add(name)
			}
			for (const pinName of cfg.resolution_pins || []) {
				setPin(pinName, manifestPins[pinName])
			}
			for (const [alias, srcKey] of Object.entries(cfg.resolution_pin_aliases || {})) {
				if (repoOverrides[srcKey] !== false && repoOverrides[alias] !== false) {
					setPin(alias, manifestPins[srcKey])
				}
			}

			// Generic CLI --override pkg=ref and --rolldown-ref support.
			if (rolldownRelease || options.rolldownRelease) {
				const rd = rolldownRelease || options.rolldownRelease!
				overrides.rolldown = rd
				resolutionPins.add('rolldown')
				expectedProofs.rolldown = { mode: 'url', url: rd, strictAllCopies: false }
			}
			for (const [k, v] of Object.entries(spec.extra_overrides || {})) {
				if (typeof v === 'string' && v) {
					overrides[k] = v
					resolutionPins.add(k)
				}
			}

			void pkg
			return {
				overrides,
				resolutionPins,
				npmrcRegistry: useVerdaccio ? REGISTRY_ADDRESS : undefined,
				expectedProofs,
			}
		},

		async afterInstall(dir) {
			if (!cfg.after_install_lines) return
			if (cfg.after_install_major && context.producerMajor !== cfg.after_install_major) return
			for (const [relFile, line] of Object.entries(cfg.after_install_lines)) {
				const full = path.join(dir, relFile)
				const prev = fs.existsSync(full) ? fs.readFileSync(full, 'utf8') : ''
				if (!prev.includes(line)) {
					fs.writeFileSync(full, `${prev}\n${line}\n`, 'utf8')
				}
			}
		},
	}

	async function loadPassthroughDepsFromLocal(dir: string) {
		if (!cfg.passthrough_deps_from) return
		const file = path.join(dir, cfg.passthrough_deps_from)
		if (!fs.existsSync(file)) return
		try {
			const pkg = JSON.parse(fs.readFileSync(file, 'utf8'))
			passthroughDeps = { ...(pkg.dependencies || {}), ...(pkg.optionalDependencies || {}) }
		} catch {
			passthroughDeps = {}
		}
	}

	async function loadLocalManifestPins(dir: string) {
		if (!cfg.resolution_pins?.length && !Object.keys(cfg.resolution_pin_aliases || {}).length) return
		try {
			const rootPkgFile = path.join(dir, 'package.json')
			const rootPkg = fs.existsSync(rootPkgFile) ? JSON.parse(fs.readFileSync(rootPkgFile, 'utf8')) : {}
			const wsFile = path.join(dir, 'pnpm-workspace.yaml')
			const wsData = fs.existsSync(wsFile) ? (YAML.parse(fs.readFileSync(wsFile, 'utf8')) || {}) : {}
			manifestPins = extractManifestPins(rootPkg, wsData)
		} catch {
			manifestPins = {}
		}
	}

	async function loadRemoteManifestPins(repo: string, sha: string) {
		const fetchText = async (file: string) => {
			try {
				const res = await fetch(`https://raw.githubusercontent.com/${repo}/${sha}/${file}`)
				return res.ok ? await res.text() : ''
			} catch {
				return ''
			}
		}
		if (cfg.packages) {
			const firstRel = Object.values(cfg.packages)[0]
			if (firstRel) {
				const text = await fetchText(`${firstRel}/package.json`)
				if (text) {
					const p = JSON.parse(text)
					context.producerVersion = String(p.version || '')
					context.producerMajor = parseMajorVersion(context.producerVersion || '0')
				}
			}
		}
		if (cfg.resolution_pins?.length || Object.keys(cfg.resolution_pin_aliases || {}).length) {
			const rootPkgText = await fetchText('package.json')
			const wsText = await fetchText('pnpm-workspace.yaml')
			const rootPkg = rootPkgText ? JSON.parse(rootPkgText) : {}
			const wsData = wsText ? (YAML.parse(wsText) || {}) : {}
			manifestPins = extractManifestPins(rootPkg, wsData)
		}
	}

	async function packPackages(dir: string) {
		const packDir = path.join(dir, '.ecosystem-ci-pack')
		fs.mkdirSync(packDir, { recursive: true })
		packedTarballs = {}
		const usePnpm = fs.existsSync(path.join(dir, 'pnpm-lock.yaml'))
		for (const p of packages) {
			const prefix = p.name.replace('@', '').replace('/', '-') + '-'
			const existing = fs.readdirSync(packDir).find((f) => f.startsWith(prefix) && f.endsWith('.tgz'))
			if (existing) {
				packedTarballs[p.name] = path.join(packDir, existing)
				continue
			}
			setCwd(p.directory)
			const out = usePnpm
				? await $`pnpm pack --pack-destination ${packDir}`
				: await $`npm pack --pack-destination ${packDir}`
			const tgzLine = out.split('\n').map((l) => l.trim()).filter((l) => l.endsWith('.tgz')).pop()
			if (tgzLine) {
				packedTarballs[p.name] = path.isAbsolute(tgzLine) ? tgzLine : path.join(packDir, tgzLine)
			}
		}
	}

	async function prepareProducer(s: any) {
		if (s.rolldown_ref) {
			const url = s.rolldown_ref.startsWith('https://')
				? s.rolldown_ref
				: `https://pkg.pr.new/rolldown@${s.rolldown_ref}`
			const res = await fetch(url, { method: 'HEAD' })
			if (!res.ok) throw new Error(`Rolldown preview unavailable at ${url} (HTTP ${res.status})`)
			rolldownRelease = url
		}

		// Handle explicit --release.
		if (s.release) {
			if (cfg.passthrough_deps_from) {
				try {
					const pacote = (await import('pacote')).default
					const prim = context.primaryPackages[0] || repoShortName
					const specStr = s.release.startsWith('https://') ? s.release : `${prim}@${s.release}`
					const manifest = await pacote.manifest(specStr)
					passthroughDeps = { ...(manifest.dependencies || {}), ...(manifest.optionalDependencies || {}) }
					context.producerVersion = String(manifest.version || s.release)
					context.producerMajor = parseMajorVersion(context.producerVersion || '0')
				} catch {
					context.producerVersion = s.release
					context.producerMajor = parseMajorVersion(s.release)
				}
			} else {
				context.producerVersion = s.release
				context.producerMajor = parseMajorVersion(s.release)
			}
			return {
				major: context.producerMajor,
				version: context.producerVersion || s.release,
				source: s.release.startsWith('https://') ? 'provider:preview' : 'release',
				producerPath,
				release: s.release,
				rolldownRelease,
			}
		}

		// Probe URL-based preview provider (e.g. pkg.pr.new) before cloning/building from source.
		const canProbePreview =
			!s.local &&
			!s.verify &&
			!s.no_registry &&
			!rolldownRelease &&
			!s.prebuilt_producer_dir &&
			!s.producer_tag &&
			Boolean(s.producer_commit) &&
			!process.env.SKIP_PKG_PR_NEW &&
			Boolean(cfg.preview_url) &&
			cfg.preview_mode !== 'tarball_unpack'

		if (canProbePreview && cfg.preview_url) {
			const commit = String(s.producer_commit)
			const shortSha = commit.slice(0, 7)
			const probeURL = renderTemplate(cfg.preview_url, { commit, short_sha: shortSha })
			const res = await fetchWithRetryHead(probeURL, 1)
			if (res && res.ok) {
				if (cfg.preview_package_url) {
					previewCommit = commit
					await loadRemoteManifestPins(producerRepo, commit)
					return {
						major: context.producerMajor,
						version: context.producerVersion || `preview@${shortSha}`,
						source: 'provider:preview',
						producerPath,
						prNew: commit,
					}
				}
				previewSingleURL = probeURL
				if (cfg.passthrough_deps_from) {
					try {
						const pacote = (await import('pacote')).default
						const manifest = await pacote.manifest(probeURL)
						passthroughDeps = { ...(manifest.dependencies || {}), ...(manifest.optionalDependencies || {}) }
						context.producerVersion = String(manifest.version || '')
						context.producerMajor = parseMajorVersion(context.producerVersion || '0')
					} catch {
						// ignore
					}
				}
				return {
					major: context.producerMajor,
					version: context.producerVersion || probeURL,
					source: 'provider:preview',
					producerPath,
					release: probeURL,
				}
			}
		}

		// Reuse prebuilt producer artifact from Go cache if mounted.
		const prebuiltDir = s.prebuilt_producer_dir
		if (prebuiltDir && fs.existsSync(prebuiltDir)) {
			context.producerPath = prebuiltDir
			const shortSha = s.producer_commit ? String(s.producer_commit).slice(0, 7) : 'local'
			packages = discoverPackages(prebuiltDir, cfg, shortSha)
			if (context.primaryPackages.length === 0 && packages.length > 0) {
				context.primaryPackages = [packages[0].name]
			}
			const prim = packages.find((p) => context.primaryPackages.includes(p.name)) || packages[0]
			context.producerVersion = prim?.version || ''
			context.producerMajor = parseMajorVersion(context.producerVersion || '0')
			await loadPassthroughDepsFromLocal(prebuiltDir)
			await loadLocalManifestPins(prebuiltDir)

			if (cfg.override_mode === 'pack') {
				await packPackages(prebuiltDir)
			} else if (cfg.override_mode === 'verdaccio' && s.action !== 'build_producer') {
				await publishToVerdaccio(packages)
				useVerdaccio = true
			}
			return {
				major: context.producerMajor,
				version: useVerdaccio ? (prim?.hashedVersion || context.producerVersion) : context.producerVersion,
				source: useVerdaccio ? 'cache+verdaccio' : (s.prebuilt_producer_source || 'cache'),
				producerPath: prebuiltDir,
				rolldownRelease,
			}
		}

		// Checkout producer repository if not already staged locally.
		if (!(s.local && fs.existsSync(path.join(producerPath, 'package.json')))) {
			await setupRepo({
				repo: producerRepo,
				dir: producerPath,
				branch: s.producer_branch || cfg.default_branch || 'main',
				tag: s.producer_tag,
				commit: s.producer_commit,
				shallow: true,
			})
		}

		setCwd(producerPath)
		const sha = s.producer_commit
			? String(s.producer_commit)
			: fs.existsSync(path.join(producerPath, '.git'))
				? (await $`git log -1 --pretty=format:%H`).trim()
				: ''
		const shortSha = sha ? sha.slice(0, 7) : 'local'

		let source = 'source_build'

		// Optional tarball-unpack preview provider (e.g. pkg.svelte.dev).
		if (
			cfg.preview_mode === 'tarball_unpack' &&
			cfg.preview_url &&
			!s.local &&
			!s.verify &&
			!s.no_registry &&
			sha
		) {
			const url = renderTemplate(cfg.preview_url, { commit: sha, short_sha: shortSha })
			const headRes = await fetchWithRetryHead(url, 4)
			const tarball = headRes?.headers.get('location') || (headRes?.ok ? url : '')
			if (tarball) {
				const res = await fetch(tarball)
				if (res.ok) {
					const tgz = path.join(producerPath, '.commitkin-preview.tgz')
					fs.writeFileSync(tgz, Buffer.from(await res.arrayBuffer()))
					const unpackTarget = path.join(producerPath, cfg.preview_unpack_dir || '.')
					fs.mkdirSync(unpackTarget, { recursive: true })
					setCwd(producerPath)
					await $`tar xzf ${tgz} --strip-components=1 -C ${unpackTarget}`
					fs.rmSync(tgz, { force: true })
					source = 'provider:tarball'
				}
			}
		}

		if (source === 'source_build') {
			setPhase('producer_install')
			setCwd(producerPath)
			if (rolldownRelease) {
				const wsFile = path.join(producerPath, 'pnpm-workspace.yaml')
				const wsData = fs.existsSync(wsFile) ? (YAML.parse(fs.readFileSync(wsFile, 'utf8')) || {}) : {}
				wsData.overrides = { ...(wsData.overrides || {}), rolldown: rolldownRelease }
				wsData.minimumReleaseAge = 0
				wsData.blockExoticSubdeps = false
				wsData.trustPolicy = 'off'
				fs.writeFileSync(wsFile, YAML.stringify(wsData), 'utf8')
				await $`pnpm install --no-frozen-lockfile --strict-peer-dependencies false`
			} else {
				const installCmd = detectInstallCommand(producerPath, cfg.install_command)
				await $`${installCmd}`
			}

			setPhase('producer_build')
			const prevEnv = { ...process.env }
			if (cfg.build_env) {
				Object.assign(process.env, cfg.build_env)
			}
			try {
				const buildCmds = detectBuildCommands(producerPath, cfg.build_commands)
				for (const cmd of buildCmds) {
					await $`${cmd}`
				}
			} finally {
				if (cfg.build_env) {
					for (const k of Object.keys(cfg.build_env)) {
						if (prevEnv[k] === undefined) delete process.env[k]
						else process.env[k] = prevEnv[k]
					}
				}
			}
			if (s.verify && cfg.verify_command) {
				setPhase('producer_test')
				await $`${cfg.verify_command}`
			}
		}

		context.producerPath = producerPath
		packages = discoverPackages(producerPath, cfg, shortSha)
		if (context.primaryPackages.length === 0 && packages.length > 0) {
			context.primaryPackages = [packages[0].name]
		}
		const prim = packages.find((p) => context.primaryPackages.includes(p.name)) || packages[0]
		context.producerVersion = prim?.version || ''
		context.producerMajor = parseMajorVersion(context.producerVersion || '0')
		await loadPassthroughDepsFromLocal(producerPath)
		await loadLocalManifestPins(producerPath)

		if (cfg.override_mode === 'pack') {
			await packPackages(producerPath)
		} else if (cfg.override_mode === 'verdaccio' && s.action !== 'build_producer') {
			await publishToVerdaccio(packages)
			useVerdaccio = true
		}

		return {
			major: context.producerMajor,
			version: useVerdaccio ? (prim?.hashedVersion || context.producerVersion) : context.producerVersion,
			source: rolldownRelease
				? `${source}+rolldown_preview`
				: useVerdaccio
					? `${source}+verdaccio`
					: source,
			producerPath,
			rolldownRelease,
		}
	}

	async function publishToVerdaccio(pkgs: DiscoveredPackage[]) {
		await startRegistry()
		setPhase('producer_publish')
		const pkgNames = new Set(pkgs.map((p) => p.name))
		const versionByName = Object.fromEntries(pkgs.map((p) => [p.name, p.hashedVersion]))
		for (const p of pkgs) {
			const pkgFile = path.join(p.directory, 'package.json')
			const original = fs.readFileSync(pkgFile, 'utf8')
			const pkg = JSON.parse(original)
			pkg.version = p.hashedVersion
			for (const field of ['dependencies', 'devDependencies', 'peerDependencies']) {
				if (!pkg[field]) continue
				for (const dep of Object.keys(pkg[field])) {
					if (pkgNames.has(dep)) pkg[field][dep] = versionByName[dep]
				}
			}
			fs.writeFileSync(pkgFile, stringifyPackageJson(pkg, original), 'utf8')
			fs.writeFileSync(path.join(p.directory, '.npmrc'), '//localhost:6173/:_authToken=dummy\n', 'utf8')
			setCwd(p.directory)
			await $`pnpm publish --access public --registry ${REGISTRY_ADDRESS} --no-git-checks --tag ecosystem-ci`
		}
	}

	function buildRunOptions(args: { spec: any; prepared: any; stagedDir: string; suiteWorkspace: string }): RunOptions {
		const opts: Record<string, any> = {
			root: args.stagedDir,
			workspace: args.suiteWorkspace,
			stackPath: args.prepared.producerPath,
			projectPath: args.prepared.producerPath,
			release: args.spec.release || undefined,
			rolldownRelease: args.prepared.rolldownRelease || undefined,
			prNew: args.prepared.prNew || args.spec.pr_new || undefined,
			nitroRef: args.spec.nitro_ref || undefined,
			h3Ref: args.spec.h3_ref || undefined,
			verify: Boolean(args.spec.verify),
			skipGit: false,
		}
		if (cfg.path_option) opts[cfg.path_option] = args.prepared.producerPath
		if (cfg.major_option) opts[cfg.major_option] = args.prepared.major
		if (cfg.version_option) opts[cfg.version_option] = args.prepared.version
		if (cfg.repo) opts.repo = undefined
		return opts as RunOptions
	}

	return { context, prepareProducer, buildRunOptions }
}
