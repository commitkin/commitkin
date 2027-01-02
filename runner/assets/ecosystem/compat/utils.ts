// Single shared Ecosystem CI execution & compatibility layer for Commitkin.
// Imported transparently as `../utils` / `../utils.ts` by all 107 byte-identical
// upstream tests/*.ts and builds/*.ts modules inside the isolated worker.

import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import crypto from 'node:crypto'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'
import { execa as runExeca, parseCommandString } from 'execa'
import { detect, getCommand, serializeCommand } from '@antfu/ni'
import YAML from 'yaml'
import type {
	EnvironmentData,
	Overrides,
	ProcessEnv,
	RepoOptions,
	RunOptions,
	Task,
} from './types.d.ts'

export interface AdapterContext {
	name: string
	producerRepo: string
	producerPath: string
	producerMajor: number
	producerVersion: string
	primaryPackages: string[]
	yarnPreapprove?: string[]
	ecosystemCIEnvValue?: string
	packOverridesForYarn?: boolean
	packOverridesForPnpm?: boolean
	injectDevDependencies?: boolean
	enforcePnpmLockfileOverrides?: boolean
	mirrorAllowedVersions?: boolean
	pathOption?: string
	extraEnv?: ProcessEnv
	prepareProducerOverrides(
		dir: string,
		pkg: Record<string, any>,
		options: RunOptions & RepoOptions,
		repoOverrides: Overrides,
	): Promise<{
		overrides: Overrides
		resolutionPins?: Set<string>
		npmrcRegistry?: string
		expectedProofs?: Record<string, ExpectedPackageProof>
	}>
	afterInstall?(dir: string, options: RunOptions & RepoOptions): Promise<void>
	filterCompanionBuild?(
		buildMod: any,
		options: RunOptions,
		deps: Set<string>,
		repoOverrides: Overrides,
	): { run: boolean; force: boolean }
}

export interface ExpectedPackageProof {
	mode: 'local' | 'tarball' | 'url' | 'release' | 'registry'
	version?: string
	dir?: string
	url?: string
	digests?: Record<string, string>
	strictAllCopies?: boolean
}

export interface PhaseRecord {
	phase: string
	command: string
	workdir: string
	exit_code: number
	duration_ms: number
	error?: string
	output_tail?: string
}

export interface PackageCopyProof {
	path: string
	version?: string
	matched: boolean
	via?: string
	mismatches?: string[]
}

export interface PackageVerification {
	expected_mode: string
	expected_version?: string
	expected_dir?: string
	expected_url?: string
	expected_digests?: Record<string, string>
	resolved_copies: PackageCopyProof[]
	verified: boolean
}

export interface RuntimeState {
	adapter: AdapterContext | null
	root: string
	stagedDir: string
	buildsDir?: string
	workspace: string
	cwd: string
	env: ProcessEnv
	currentPhase: string
	inCompanionBuild: boolean
	buildingCompanions: Set<string>
	builtCompanionDirs: Map<string, string>
	pinnedRevisions: Record<string, string>
	resolvedRevisions: Record<string, string>
	phases: PhaseRecord[]
	commandsExecuted: string[]
	overridesApplied: Record<string, string>
	companionsBuilt: string[]
	detectedPM: string
	detectedPMVersion: string
	downstreamRepo: string
	downstreamDir: string
	verification: {
		checked: boolean
		verified: boolean
		lockfile_verified: boolean
		packages: Record<string, PackageVerification>
		errors: string[]
	}
	failedPhase: string
	failedStatus: string
	failedError: string
}

export const state: RuntimeState = {
	adapter: null,
	root: '/staged',
	stagedDir: '/staged',
	workspace: '/work/workspace',
	cwd: '/work',
	env: { ...process.env },
	currentPhase: 'init',
	inCompanionBuild: false,
	buildingCompanions: new Set<string>(),
	builtCompanionDirs: new Map<string, string>(),
	pinnedRevisions: {},
	resolvedRevisions: {},
	phases: [],
	commandsExecuted: [],
	overridesApplied: {},
	companionsBuilt: [],
	detectedPM: '',
	detectedPMVersion: '',
	downstreamRepo: '',
	downstreamDir: '',
	verification: {
		checked: false,
		verified: false,
		lockfile_verified: false,
		packages: {},
		errors: [],
	},
	failedPhase: '',
	failedStatus: '',
	failedError: '',
}

export function setCwd(dir: string) {
	state.cwd = path.resolve(state.cwd, dir)
}

export const cd = setCwd

export function setPhase(phase: string) {
	state.currentPhase = phase
}

export function initRuntimeState(opts: {
	adapter: AdapterContext
	stagedDir: string
	buildsDir?: string
	workspace: string
	pinnedRevisions?: Record<string, string>
	extraEnv?: ProcessEnv
}) {
	state.adapter = opts.adapter
	state.root = opts.stagedDir
	state.stagedDir = opts.stagedDir
	state.buildsDir = opts.buildsDir
	state.workspace = opts.workspace
	state.cwd = opts.workspace
	state.pinnedRevisions = {}
	for (const [k, v] of Object.entries(opts.pinnedRevisions || {})) {
		state.pinnedRevisions[normalizeRepoKey(k)] = v
	}
	state.env = {
		...process.env,
		CI: 'true',
		TURBO_FORCE: 'true',
		TURBO_TELEMETRY_DISABLED: '1',
		DO_NOT_TRACK: '1',
		YARN_ENABLE_IMMUTABLE_INSTALLS: 'false',
		NODE_OPTIONS: process.env.NODE_OPTIONS || '--max-old-space-size=6144',
		ECOSYSTEM_CI: opts.adapter.ecosystemCIEnvValue || 'true',
		pnpm_config_verify_deps_before_run: 'false',
		pnpm_config_package_import_method: 'copy',
		npm_config_store_dir: process.env.PNPM_STORE_DIR || '/cache/pnpm',
		GIT_CONFIG_COUNT: '1',
		GIT_CONFIG_KEY_0: 'safe.directory',
		GIT_CONFIG_VALUE_0: '*',
		...(opts.adapter.extraEnv || {}),
		...(opts.extraEnv || {}),
	}
	fs.mkdirSync(opts.workspace, { recursive: true })
}

export function normalizeRepoKey(repo: string): string {
	return repo
		.trim()
		.replace(/^https?:\/\/github\.com\//i, '')
		.replace(/\.git$/i, '')
		.toLowerCase()
}

function interpolateTemplate(literals: TemplateStringsArray, values: any[]): string {
	return literals.reduce(
		(acc, cur, i) => acc + cur + (values[i] != null ? String(values[i]) : ''),
		'',
	)
}

async function execCommand(cmd: string, phase: string): Promise<string> {
	const started = Date.now()
	const trimmed = cmd.trim()
	if (!trimmed) return ''

	console.log(`[commitkin:${phase}] (${state.cwd}) $ ${trimmed}`)
	state.commandsExecuted.push(trimmed)

	const [file, ...args] = parseCommandString(trimmed)
	const tailChunks: Buffer[] = []
	let tailLen = 0
	const maxTail = 64 * 1024
	const recordChunk = (chunk: Buffer, stream: NodeJS.WriteStream) => {
		stream.write(chunk)
		tailChunks.push(chunk)
		tailLen += chunk.length
		while (tailLen > maxTail && tailChunks.length > 1) {
			tailLen -= tailChunks.shift()!.length
		}
	}

	const subprocess = runExeca(file, args, {
		cwd: state.cwd,
		env: state.env as Record<string, string>,
		stdin: 'ignore',
		stdout: 'pipe',
		stderr: 'pipe',
		reject: false,
	})

	let stdout = ''
	subprocess.stdout?.on('data', (chunk: Buffer) => {
		stdout += chunk.toString('utf8')
		recordChunk(chunk, process.stdout)
	})
	subprocess.stderr?.on('data', (chunk: Buffer) => {
		recordChunk(chunk, process.stderr)
	})

	const res = await subprocess
	const exitCode = res.exitCode ?? (res.failed ? 1 : 0)
	const entry: PhaseRecord = {
		phase,
		command: trimmed,
		workdir: state.cwd,
		exit_code: exitCode,
		duration_ms: Date.now() - started,
	}
	if (exitCode !== 0) {
		entry.output_tail = Buffer.concat(tailChunks).toString('utf8').slice(-8192)
		entry.error = res.shortMessage || `Command failed with exit code ${exitCode}`
	}
	state.phases.push(entry)

	if (exitCode !== 0) {
		throw new Error(`Command failed with exit code ${exitCode}: ${trimmed}`)
	}
	return stdout.replace(/\r?\n$/, '')
}

export async function $(literals: TemplateStringsArray, ...values: any[]): Promise<string> {
	return execCommand(interpolateTemplate(literals, values), state.currentPhase)
}

export async function $$(literals: TemplateStringsArray, ...values: any[]): Promise<string> {
	return execCommand(interpolateTemplate(literals, values), state.currentPhase)
}

export async function execaHelper(cmd: string, options?: { env?: ProcessEnv; cwd?: string }): Promise<string> {
	const prevCwd = state.cwd
	const prevEnv = state.env
	if (options?.cwd) state.cwd = path.resolve(state.cwd, options.cwd)
	if (options?.env) state.env = { ...state.env, ...options.env }
	try {
		return await execCommand(cmd, state.currentPhase)
	} finally {
		state.cwd = prevCwd
		state.env = prevEnv
	}
}
export { execaHelper as execa }

export function dirnameFrom(url: string): string {
	return path.dirname(fileURLToPath(url))
}

export function parseMajorVersion(version: string): number {
	return parseInt(String(version).replace(/^[^0-9]*/, '').split('.', 1)[0], 10)
}

export function stringifyPackageJson(pkg: Record<string, any>, original: string): string {
	const newline = original.includes('\r\n') ? '\r\n' : '\n'
	const multiline = original.trim().includes('\n')
	const indent = multiline ? (/(?:^|\n)([ \t]+)"/.exec(original)?.[1] ?? '  ') : undefined
	const content = JSON.stringify(pkg, null, indent).replace(/\n/g, newline)
	return content + (original.endsWith('\n') ? newline : '')
}

export async function setupEnvironment(): Promise<EnvironmentData> {
	const p = state.adapter?.producerPath || ''
	const data: Record<string, any> = {
		root: state.root,
		workspace: state.workspace,
		cwd: state.cwd,
		env: state.env,
		stackPath: p,
		projectPath: p,
	}
	if (state.adapter?.pathOption) {
		data[state.adapter.pathOption] = p
	}
	return data as EnvironmentData
}

export async function setupRepo(options: RepoOptions): Promise<void> {
	const branch = options.branch || 'main'
	const shallow = options.shallow ?? true
	const dir = options.dir
	if (!dir) {
		throw new Error('setupRepo must be called with options.dir')
	}

	const repoKey = normalizeRepoKey(options.repo)
	const pinnedCommit = options.commit || state.pinnedRevisions[repoKey]
	const repoURL = options.repo.includes(':') || options.repo.startsWith('/')
		? options.repo
		: `https://github.com/${options.repo}.git`

	let needClone = true
	if (fs.existsSync(path.join(dir, '.git'))) {
		const prev = state.cwd
		setCwd(dir)
		try {
			const curURL = (await $`git ls-remote --get-url`).trim()
			if (curURL === repoURL) {
				const isShallow = (await $`git rev-parse --is-shallow-repository`).trim() === 'true'
				if (isShallow === shallow) {
					needClone = false
				}
			}
		} catch {
			// re-clone
		}
		setCwd(prev)
		if (needClone) {
			fs.rmSync(dir, { recursive: true, force: true })
		}
	} else if (fs.existsSync(dir)) {
		fs.rmSync(dir, { recursive: true, force: true })
	}

	const prevPhase = state.currentPhase
	setPhase('checkout')
	try {
		if (needClone) {
			fs.mkdirSync(path.dirname(dir), { recursive: true })
			if (pinnedCommit) {
				fs.mkdirSync(dir, { recursive: true })
				setCwd(dir)
				await $`git init -q`
				await $`git remote add origin ${repoURL}`
			} else {
				const depthArg = shallow ? '--depth=1 --no-tags' : ''
				await $`git -c advice.detachedHead=false clone ${depthArg} --branch ${options.tag || branch} ${repoURL} ${dir}`
				setCwd(dir)
			}
		} else {
			setCwd(dir)
		}

		await $`git clean -fdxq`
		const fetchTarget = options.tag ? `tag ${options.tag}` : (pinnedCommit || branch)
		if (!needClone && shallow && !pinnedCommit && !options.tag) {
			await $`git remote set-branches origin ${branch}`
		}
		const fetchFlags = shallow ? '--depth=1 --no-tags' : '--tags'
		try {
			await $`git fetch ${fetchFlags} origin ${fetchTarget}`
		} catch (err) {
			if (shallow) {
				await $`git fetch --no-tags origin ${fetchTarget}`
			} else {
				throw err
			}
		}

		if (pinnedCommit) {
			await $`git -c advice.detachedHead=false checkout --force ${pinnedCommit}`
		} else if (options.tag) {
			await $`git -c advice.detachedHead=false checkout --force tags/${options.tag}`
		} else if (shallow) {
			await $`git -c advice.detachedHead=false checkout --force FETCH_HEAD`
		} else {
			await $`git checkout --force ${branch}`
			await $`git reset --hard FETCH_HEAD`
		}
		await $`git clean -fdxq`

		const resolved = (await $`git rev-parse HEAD`).trim()
		state.resolvedRevisions[repoKey] = resolved
	} finally {
		setPhase(prevPhase)
	}
}

function toCommandRunner(task: Task | Task[] | undefined, agent: string) {
	return async (scripts: Record<string, string> | undefined, phase: string) => {
		if (!task) return
		const tasks = Array.isArray(task) ? task : [task]
		setPhase(phase)
		for (const item of tasks) {
			if (item == null || item === '') continue
			if (typeof item === 'function') {
				await item()
			} else if (typeof item === 'string') {
				const firstToken = item.trim().split(/\s+/)[0]
				if (scripts && Object.prototype.hasOwnProperty.call(scripts, item)) {
					const cmd = getCommand(agent as any, 'run', [item])
					await execCommand(serializeCommand(cmd) || `${agent} run ${item}`, phase)
				} else if (
					scripts &&
					firstToken !== item.trim() &&
					Object.prototype.hasOwnProperty.call(scripts, firstToken) &&
					!['pnpm', 'npm', 'yarn', 'npx', 'node', 'git', 'bun', 'deno', 'vitest', 'playwright'].includes(firstToken)
				) {
					const rest = item.trim().slice(firstToken.length).trim().split(/\s+/)
					const cmd = getCommand(agent as any, 'run', [firstToken, ...rest])
					await execCommand(serializeCommand(cmd) || `${agent} run ${item}`, phase)
				} else {
					await execCommand(item, phase)
				}
			} else if (typeof item === 'object' && item.script) {
				if (!scripts || !Object.prototype.hasOwnProperty.call(scripts, item.script)) {
					throw new Error(`invalid task, script "${item.script}" does not exist in package.json`)
				}
				const cmd = getCommand(agent as any, 'run', [item.script, ...(item.args ?? [])])
				await execCommand(serializeCommand(cmd) || `${agent} run ${item.script}`, phase)
			} else {
				throw new Error(`invalid task: ${String(item)}`)
			}
		}
	}
}

export async function runInRepo(options: RunOptions & RepoOptions): Promise<{ dir: string }> {
	const adapter = state.adapter
	if (!adapter) {
		throw new Error('Commitkin compatibility adapter not initialized')
	}

	const verify = options.verify ?? false
	const skipGit = options.skipGit ?? false
	let branch = options.branch ?? 'main'
	if (!state.inCompanionBuild && state.env.SUITE_BRANCH) {
		branch = state.env.SUITE_BRANCH
	}

	const repoName = options.repo.substring(options.repo.lastIndexOf('/') + 1)
	const dir = path.resolve(options.workspace, options.dir || repoName)

	if (!state.inCompanionBuild) {
		state.downstreamRepo = options.repo
		state.downstreamDir = dir
	}

	if (!skipGit) {
		await setupRepo({
			repo: options.repo,
			dir,
			branch,
			tag: options.tag,
			commit: options.commit,
			shallow: options.shallow,
		})
	} else {
		setCwd(dir)
	}

	let agent = options.agent
	if (!agent) {
		const detected = await detect({ cwd: dir, autoInstall: false })
		agent = detected || 'pnpm'
	}
	if (!state.inCompanionBuild) {
		state.detectedPM = agent.split('@')[0]
	}

	// Read initial package.json to resolve overrides and companion builds.
	const pkgFile = path.join(dir, 'package.json')
	let pkg = JSON.parse(fs.readFileSync(pkgFile, 'utf8'))

	// Compute producer + companion overrides before patchFiles (Vue's patchFiles expects populated overrides).
	const initialOverrides: Overrides = { ...(options.overrides || {}) }
	const prep = await adapter.prepareProducerOverrides(dir, pkg, options, initialOverrides)
	let overrides: Overrides = { ...initialOverrides, ...prep.overrides }
	const resolutionPins = prep.resolutionPins || new Set<string>()
	const expectedProofs: Record<string, ExpectedPackageProof> = { ...(prep.expectedProofs || {}) }

	if ((!options.release && !options.prNew) || options.nitroRef || options.h3Ref) {
		const compResult = await buildOverrides(pkg, options, overrides, adapter)
		setCwd(dir)
		overrides = { ...overrides, ...compResult.overrides }
		for (const [k, proof] of Object.entries(compResult.proofs)) {
			if (!expectedProofs[k]) {
				expectedProofs[k] = proof
			}
		}
	}

	// Apply Vue-style patchFiles hooks (before reading pkg.scripts / beforeInstall / applyPackageOverrides).
	if (options.patchFiles) {
		setPhase('patch_files')
		for (const [fileRel, patchFn] of Object.entries(options.patchFiles)) {
			const fullPath = path.resolve(dir, fileRel)
			if (!fs.existsSync(fullPath)) continue
			const content = fs.readFileSync(fullPath, 'utf8')
			const patched = patchFn(content, overrides)
			if (patched !== content) {
				fs.writeFileSync(fullPath, patched, 'utf8')
			}
		}
		pkg = JSON.parse(fs.readFileSync(pkgFile, 'utf8'))
	}

	const runBeforeInstall = toCommandRunner(options.beforeInstall, agent)
	const runAfterInstall = toCommandRunner(options.afterInstall, agent)
	const runBeforeBuild = toCommandRunner(options.beforeBuild, agent)
	const runBuild = toCommandRunner(options.build, agent)
	const runBeforeTest = toCommandRunner(options.beforeTest, agent)
	const runTest = toCommandRunner(options.test, agent)
	const runE2E = toCommandRunner(options.e2e, agent)

	await runPhaseGuarded('before_install', 'infra_failure', () => runBeforeInstall(pkg.scripts, 'before_install'))

	// Optional frozen baseline verification before overrides (--verify).
	if (verify && options.test && !state.inCompanionBuild) {
		const frozen = getCommand(agent as any, 'frozen')
		await runPhaseGuarded('verify_install', 'infra_failure', async () => {
			await execCommand(serializeCommand(frozen) || `${agent} install --frozen-lockfile`, 'verify_install')
		})
		await runPhaseGuarded('verify_build', 'build_failure', async () => {
			await runBeforeBuild(pkg.scripts, 'verify_before_build')
			await runBuild(pkg.scripts, 'verify_build')
		})
		await runPhaseGuarded('verify_test', 'test_failure', async () => {
			await runBeforeTest(pkg.scripts, 'verify_before_test')
			await runTest(pkg.scripts, 'verify_test')
		})
	}

	// Rewrite workspace:* inside linked companion packages to file:<absPath> (Svelte companions).
	const stringOverrides: Record<string, string> = {}
	for (const [k, v] of Object.entries(overrides)) {
		if (typeof v === 'string') {
			stringOverrides[k] = v
		}
	}
	await patchLinkedPackageWorkspaceDeps(stringOverrides)

	// Re-read package.json in case beforeInstall modified it.
	pkg = JSON.parse(fs.readFileSync(pkgFile, 'utf8'))

	await runPhaseGuarded('install', 'infra_failure', async () => {
		await applyPackageOverridesUnified({
			agent,
			dir,
			pkg,
			overrides,
			resolutionPins,
			npmrcRegistry: prep.npmrcRegistry,
			adapter,
			options,
		})
		if (options.installDirs && options.installDirs.length > 0) {
			for (const relDir of options.installDirs) {
				const subDir = path.resolve(dir, relDir)
				const subPkgFile = path.join(subDir, 'package.json')
				if (!fs.existsSync(subPkgFile)) continue
				const subPkg = JSON.parse(fs.readFileSync(subPkgFile, 'utf8'))
				const subAgent = (await detect({ cwd: subDir, autoInstall: false })) || agent
				setCwd(subDir)
				await applyPackageOverridesUnified({
					agent: subAgent,
					dir: subDir,
					pkg: subPkg,
					overrides,
					resolutionPins,
					npmrcRegistry: prep.npmrcRegistry,
					adapter,
					options,
					skipGitClean: true,
				})
			}
			setCwd(dir)
		}
	})

	await runPhaseGuarded('after_install', 'infra_failure', () => runAfterInstall(pkg.scripts, 'after_install'))

	if (adapter.afterInstall && !state.inCompanionBuild) {
		await adapter.afterInstall(dir, options)
	}

	// Pre-build cryptographic artifact verification (never run tests against an unintended registry fallback!).
	if (!state.inCompanionBuild && Object.keys(expectedProofs).length > 0) {
		const ok = await verifySubstitutions(dir, expectedProofs, state.overridesApplied, state.detectedPM, adapter)
		if (!ok) {
			state.failedPhase = 'verify_overrides'
			state.failedStatus = 'dependency_resolution_failure'
			state.failedError = state.verification.errors.join('; ')
			throw new Error(state.failedError)
		}
	}

	await runPhaseGuarded('before_build', 'build_failure', () => runBeforeBuild(pkg.scripts, 'before_build'))
	await runPhaseGuarded('build', 'build_failure', () => runBuild(pkg.scripts, 'build'))
	if (options.test) {
		await runPhaseGuarded('before_test', 'infra_failure', () => runBeforeTest(pkg.scripts, 'before_test'))
		await runPhaseGuarded('test', 'test_failure', () => runTest(pkg.scripts, 'test'))
	}
	if (options.e2e) {
		await runPhaseGuarded('e2e', 'test_failure', () => runE2E(pkg.scripts, 'e2e'))
	}

	// Post-test re-verification.
	if (!state.inCompanionBuild && Object.keys(expectedProofs).length > 0) {
		const ok = await verifySubstitutions(dir, expectedProofs, state.overridesApplied, state.detectedPM, adapter)
		if (!ok) {
			state.failedPhase = 'post_verify_overrides'
			state.failedStatus = 'dependency_resolution_failure'
			state.failedError = state.verification.errors.join('; ')
			throw new Error(state.failedError)
		}
	}

	return { dir }
}

async function runPhaseGuarded(phase: string, status: string, fn: () => Promise<void>) {
	try {
		await fn()
	} catch (err: any) {
		if (!state.inCompanionBuild && !state.failedPhase) {
			state.failedPhase = phase
			state.failedStatus = status
			state.failedError = err?.message || String(err)
		}
		throw err
	}
}

// Companion builds (reusing original builds/*.ts across Svelte, Vite, Nuxt).
const PACKAGE_DEP_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'] as const

function isLocalDir(v: string): boolean {
	if (!v || (!v.includes('/') && v !== '.') || v.startsWith('@') || v.startsWith('http://') || v.startsWith('https://') || v.startsWith('npm:') || v.startsWith('file:')) {
		return false
	}
	try {
		return fs.lstatSync(v).isDirectory()
	} catch {
		return false
	}
}

function readLocalPackageJson(dir: string, relPath: string): Record<string, any> | undefined {
	const pkgFile = path.join(dir, relPath, 'package.json')
	if (!fs.existsSync(pkgFile)) return undefined
	return JSON.parse(fs.readFileSync(pkgFile, 'utf8'))
}

function expandWorkspaceSiblingOverrides(
	overrides: Record<string, string>,
	dir: string,
	packages: Record<string, string>,
) {
	let added = true
	while (added) {
		added = false
		for (const [name, relPath] of Object.entries(packages)) {
			if (!(name in overrides)) continue
			const pkg = readLocalPackageJson(dir, relPath)
			if (!pkg) continue
			for (const field of PACKAGE_DEP_FIELDS) {
				for (const [dep, version] of Object.entries(pkg[field] ?? {})) {
					if (
						typeof version === 'string' &&
						version.startsWith('workspace:') &&
						dep in packages &&
						!(dep in overrides)
					) {
						const depRel = packages[dep]
						if (!readLocalPackageJson(dir, depRel)) continue
						overrides[dep] = path.resolve(dir, depRel)
						added = true
					}
				}
			}
		}
	}
}

async function patchLinkedPackageWorkspaceDeps(overrides: Record<string, string>) {
	for (const localPath of Object.values(overrides)) {
		if (!isLocalDir(localPath)) continue
		const pkgFile = path.join(localPath, 'package.json')
		if (!fs.existsSync(pkgFile)) continue
		const original = fs.readFileSync(pkgFile, 'utf8')
		const pkg = JSON.parse(original)
		let modified = false
		for (const field of PACKAGE_DEP_FIELDS) {
			const deps = pkg[field]
			if (!deps) continue
			for (const [dep, version] of Object.entries(deps)) {
				if (
					typeof version === 'string' &&
					version.startsWith('workspace:') &&
					dep in overrides &&
					isLocalDir(overrides[dep])
				) {
					deps[dep] = `file:${path.resolve(overrides[dep])}`
					modified = true
				}
			}
		}
		if (modified) {
			fs.writeFileSync(pkgFile, stringifyPackageJson(pkg, original), 'utf8')
		}
	}
}

async function buildOverrides(
	pkg: Record<string, any>,
	options: RunOptions,
	repoOverrides: Overrides,
	adapter: AdapterContext,
): Promise<{ overrides: Overrides; proofs: Record<string, ExpectedPackageProof> }> {
	const buildsPath = path.join(state.stagedDir, state.buildsDir || 'builds')
	if (!fs.existsSync(buildsPath)) {
		return { overrides: {}, proofs: {} }
	}
	const buildFiles = fs
		.readdirSync(buildsPath)
		.filter((f) => !f.startsWith('_') && f.endsWith('.ts'))
		.sort()
		.map((f) => path.join(buildsPath, f))

	if (buildFiles.length === 0) {
		return { overrides: {}, proofs: {} }
	}

	const deps = new Set([
		...Object.keys(pkg.dependencies ?? {}),
		...Object.keys(pkg.devDependencies ?? {}),
		...Object.keys(pkg.peerDependencies ?? {}),
	])

	const buildDefs = await Promise.all(
		buildFiles.map(async (f) => ({
			id: path.basename(f, '.ts'),
			mod: await import(pathToFileURL(f).href),
		})),
	)

	const overrides: Record<string, string> = {}
	const proofs: Record<string, ExpectedPackageProof> = {}

	for (const { id, mod } of buildDefs) {
		const packages: Record<string, string> = mod.packages || {}
		let run = false
		let force = false
		if (adapter.filterCompanionBuild) {
			const decision = adapter.filterCompanionBuild(mod, options, deps, repoOverrides)
			run = decision.run
			force = decision.force
		} else {
			const enabledByFn = typeof mod.enabled === 'function' ? Boolean(mod.enabled(options)) : undefined
			if (enabledByFn === false) {
				run = false
			} else if (enabledByFn === true) {
				run = Object.keys(packages).some((p) => repoOverrides[p] !== false)
				force = true
			} else {
				run = Object.keys(packages).some(
					(p) => repoOverrides[p] === true || (deps.has(p) && repoOverrides[p] == null),
				)
			}
		}
		if (!run) continue
		if (state.buildingCompanions.has(id)) continue

		let builtDir: string
		if (state.builtCompanionDirs.has(id)) {
			builtDir = state.builtCompanionDirs.get(id)!
		} else {
			const prevCompanion = state.inCompanionBuild
			state.inCompanionBuild = true
			state.buildingCompanions.add(id)
			try {
				const cleanRunOpts: RunOptions = { ...options, verify: false }
				for (const k of ['test', 'e2e', 'build', 'beforeInstall', 'afterInstall', 'beforeBuild', 'beforeTest', 'repo', 'branch', 'tag', 'commit', 'dir', 'overrides', 'patchFiles', 'installDirs']) {
					delete cleanRunOpts[k]
				}
				const res = await mod.build(cleanRunOpts)
				builtDir = res.dir
				state.builtCompanionDirs.set(id, builtDir)
			} finally {
				state.buildingCompanions.delete(id)
				state.inCompanionBuild = prevCompanion
			}
		}

		if (!state.companionsBuilt.includes(id)) {
			state.companionsBuilt.push(id)
		}

		for (const [name, relPath] of Object.entries(packages)) {
			const wanted = force
				? repoOverrides[name] !== false
				: repoOverrides[name] === true || (deps.has(name) && repoOverrides[name] == null)
			if (!wanted) continue
			if (!readLocalPackageJson(builtDir, relPath)) continue
			const fullPkgDir = path.resolve(builtDir, relPath)
			overrides[name] = fullPkgDir
			proofs[name] = computeLocalDirProof(fullPkgDir, false)
		}
		expandWorkspaceSiblingOverrides(overrides, builtDir, packages)
	}

	return { overrides, proofs }
}

interface ApplyOverridesInput {
	agent: string
	dir: string
	pkg: Record<string, any>
	overrides: Overrides
	resolutionPins: Set<string>
	npmrcRegistry?: string
	adapter: AdapterContext
	options: RunOptions & RepoOptions
	skipGitClean?: boolean
}

async function packLocalDirAsync(localDir: string): Promise<string> {
	const packDest = fs.mkdtempSync(path.join(os.tmpdir(), 'commitkin-pack-'))
	const res = await runExeca('npm', ['pack', '--json', '--ignore-scripts', '--pack-destination', packDest], {
		cwd: localDir,
		env: state.env as Record<string, string>,
	})
	const parsed = JSON.parse(res.stdout)
	const filename = Array.isArray(parsed) ? parsed[0]?.filename : parsed?.filename
	if (!filename) {
		throw new Error(`npm pack did not produce a tarball for ${localDir}`)
	}
	return path.join(packDest, filename)
}

async function applyPackageOverridesUnified(input: ApplyOverridesInput) {
	const { agent, dir, pkg, resolutionPins, npmrcRegistry, adapter, options, skipGitClean } = input
	const pm = agent.split('@')[0]

	// Resolve boolean entries out and map local dirs to file: (or packed .tgz when needed).
	const resolvedOverrides: Record<string, string> = {}
	for (const [k, v] of Object.entries(input.overrides)) {
		if (typeof v !== 'string' || v === '') continue
		if (isLocalDir(v)) {
			const abs = path.resolve(v)
			if ((pm === 'yarn' && adapter.packOverridesForYarn) || (pm === 'pnpm' && adapter.packOverridesForPnpm)) {
				const tgz = await packLocalDirAsync(abs)
				resolvedOverrides[k] = `file:${tgz}`
			} else {
				resolvedOverrides[k] = `file:${abs}`
			}
		} else {
			resolvedOverrides[k] = v
		}
	}

	if (!state.inCompanionBuild && !skipGitClean) {
		state.overridesApplied = { ...resolvedOverrides }
	}

	if (!skipGitClean) {
		await $`git clean -fdxq`
	}

	// Bump broken legacy pnpm versions (7.18.0 -> 7.18.1; 10.0.0/10.1.0 -> 10.2.0).
	if (typeof pkg.packageManager === 'string') {
		if (pkg.packageManager.startsWith('pnpm@7.18.0')) {
			pkg.packageManager = pkg.packageManager.replace('pnpm@7.18.0', 'pnpm@7.18.1')
		} else if (pkg.packageManager.startsWith('pnpm@10.0.0') || pkg.packageManager.startsWith('pnpm@10.1.0')) {
			pkg.packageManager = 'pnpm@10.2.0'
			if (pkg.engines?.pnpm) pkg.engines.pnpm = '^10.2.0'
		}
	}

	if (npmrcRegistry) {
		const npmrcPath = path.join(dir, '.npmrc')
		const existing = fs.existsSync(npmrcPath) ? fs.readFileSync(npmrcPath, 'utf8') : ''
		if (!existing.includes(npmrcRegistry)) {
			fs.writeFileSync(npmrcPath, `${existing.trimEnd()}\nregistry=${npmrcRegistry}\n`, 'utf8')
		}
	}

	if (pm === 'pnpm') {
		const injectDev = adapter.injectDevDependencies ?? true
		if (injectDev) {
			pkg.devDependencies = pkg.devDependencies || {}
			for (const [k, v] of Object.entries(resolvedOverrides)) {
				if (!k.includes('>') && !resolutionPins.has(k)) {
					pkg.devDependencies[k] = v
				}
			}
		}

		let pnpmVersionStr = ''
		try {
			pnpmVersionStr = (await $`pnpm --version`).trim().split('\n').pop() || ''
		} catch {
			pnpmVersionStr = ''
		}
		if (!state.inCompanionBuild && !skipGitClean) {
			state.detectedPMVersion = pnpmVersionStr
		}
		const pnpmMajor = parseMajorVersion(pnpmVersionStr || '11.0.0')
		const wsFile = path.join(dir, 'pnpm-workspace.yaml')
		const hasWS = fs.existsSync(wsFile)
		const useWS = pnpmMajor >= 11 || (pnpmMajor >= 10 && hasWS)

		if (useWS) {
			const wsData: Record<string, any> = hasWS ? (YAML.parse(fs.readFileSync(wsFile, 'utf8')) || {}) : {}
			const existingPkgOverrides = pkg.pnpm?.overrides || {}
			if (pkg.pnpm?.overrides) {
				delete pkg.pnpm.overrides
			}
			const mergedOverrides: Record<string, any> = {
				...existingPkgOverrides,
				...(wsData.overrides || {}),
			}
			// Strip competing range overrides for keys we override directly.
			for (const existingKey of Object.keys(mergedOverrides)) {
				const basePkg = existingKey.includes('@') && !existingKey.startsWith('@')
					? existingKey.split('@')[0]
					: existingKey.startsWith('@') && existingKey.indexOf('@', 1) > 0
						? existingKey.slice(0, existingKey.indexOf('@', 1))
						: existingKey
				if (basePkg !== existingKey && resolvedOverrides[basePkg]) {
					delete mergedOverrides[existingKey]
				}
			}
			Object.assign(mergedOverrides, resolvedOverrides)
			wsData.overrides = mergedOverrides
			if (wsData.minimumReleaseAge != null) wsData.minimumReleaseAge = 0
			const hasURLOverride = Object.values(resolvedOverrides).some((v) => v.startsWith('https://'))
			if (wsData.blockExoticSubdeps != null || (hasURLOverride && pnpmMajor >= 11)) {
				wsData.blockExoticSubdeps = false
			}
			if (wsData.strictDepBuilds != null || pnpmMajor >= 11) wsData.strictDepBuilds = false
			if (wsData.trustPolicy != null) wsData.trustPolicy = 'off'
			if (wsData.verifyDepsBeforeRun != null) wsData.verifyDepsBeforeRun = false
			if (wsData.patchedDependencies && typeof wsData.patchedDependencies === 'object') {
				wsData.allowUnusedPatches = true
			}
			// Keep patchedDependencies safe if we overrode a patched package.
			if (wsData.patchedDependencies && typeof wsData.patchedDependencies === 'object') {
				for (const patchKey of Object.keys(wsData.patchedDependencies)) {
					const pkgName = patchKey.startsWith('@')
						? patchKey.slice(0, patchKey.indexOf('@', 1) > 0 ? patchKey.indexOf('@', 1) : patchKey.length)
						: patchKey.split('@')[0]
					if (resolvedOverrides[pkgName]) {
						delete wsData.patchedDependencies[patchKey]
					}
				}
			}
			fs.writeFileSync(wsFile, YAML.stringify(wsData), 'utf8')
		} else {
			pkg.pnpm = pkg.pnpm || {}
			pkg.pnpm.overrides = {
				...(pkg.pnpm.overrides || {}),
				...resolvedOverrides,
			}
		}

		// Mirror peerDependencyRules.allowedVersions when using an isolated registry with hashed versions.
		if (adapter.mirrorAllowedVersions) {
			pkg.pnpm = pkg.pnpm || {}
			pkg.pnpm.peerDependencyRules = pkg.pnpm.peerDependencyRules || {}
			pkg.pnpm.peerDependencyRules.allowedVersions = {
				...(pkg.pnpm.peerDependencyRules.allowedVersions || {}),
				...resolvedOverrides,
			}
		}
	} else if (pm === 'yarn') {
		pkg.resolutions = {
			...(pkg.resolutions || {}),
			...resolvedOverrides,
		}
		const rcFile = path.join(dir, '.yarnrc.yml')
		if (fs.existsSync(rcFile)) {
			const rcDoc = YAML.parseDocument(fs.readFileSync(rcFile, 'utf8'))
			const rcObj = rcDoc.toJS() || {}
			if (rcObj.npmMinimalAgeGate != null) {
				rcDoc.set('npmMinimalAgeGate', 0)
			}
			if (adapter.yarnPreapprove && adapter.yarnPreapprove.length > 0) {
				const existing: string[] = Array.isArray(rcObj.npmPreapprovedPackages) ? rcObj.npmPreapprovedPackages : []
				rcDoc.set('npmPreapprovedPackages', [...new Set([...existing, ...adapter.yarnPreapprove])])
			}
			fs.writeFileSync(rcFile, rcDoc.toString(), 'utf8')
		}
	} else if (pm === 'npm') {
		pkg.overrides = {
			...(pkg.overrides || {}),
			...resolvedOverrides,
		}
		for (const [k, v] of Object.entries(resolvedOverrides)) {
			if (pkg.dependencies?.[k]) pkg.dependencies[k] = v
			if (pkg.devDependencies?.[k]) pkg.devDependencies[k] = v
		}
	} else {
		throw new Error(`Unsupported package manager: ${pm}`)
	}

	const pkgFile = path.join(dir, 'package.json')
	const original = fs.readFileSync(pkgFile, 'utf8')
	fs.writeFileSync(pkgFile, stringifyPackageJson(pkg, original), 'utf8')

	if (pm === 'pnpm') {
		await $`pnpm install --no-frozen-lockfile --strict-peer-dependencies false`
	} else if (pm === 'yarn') {
		await $`yarn install`
	} else {
		await $`npm install`
	}
	void options
}

// Cryptographic artifact & lockfile verification (never report a registry fallback as pass!).
export function computeLocalDirProof(pkgDir: string, strictAllCopies: boolean): ExpectedPackageProof {
	const pkgFile = path.join(pkgDir, 'package.json')
	const pkg = JSON.parse(fs.readFileSync(pkgFile, 'utf8'))
	const version = String(pkg.version || '')
	const candidates = ['package.json']
	for (const key of ['main', 'module']) {
		if (typeof pkg[key] === 'string' && pkg[key]) {
			candidates.push(pkg[key])
		}
	}
	const collectExports = (node: any) => {
		if (typeof node === 'string') {
			if (/\.(?:m|c)?js$/.test(node)) candidates.push(node)
		} else if (node && typeof node === 'object') {
			for (const [k, v] of Object.entries(node)) {
				if (k !== 'types') collectExports(v)
			}
		}
	}
	if (pkg.exports) collectExports(pkg.exports)

	const digests: Record<string, string> = {}
	for (const raw of candidates) {
		if (Object.keys(digests).length >= 6) break
		const rel = path.posix.normalize(raw.replace(/^\.\//, ''))
		if (!rel || rel.startsWith('..') || rel.includes('*') || digests[rel]) continue
		const full = path.join(pkgDir, rel)
		if (fs.existsSync(full) && fs.statSync(full).isFile()) {
			digests[rel] = crypto.createHash('sha256').update(fs.readFileSync(full)).digest('hex')
		}
	}
	return {
		mode: 'local',
		version,
		dir: pkgDir,
		digests,
		strictAllCopies,
	}
}

function findInstalledCopies(repoDir: string, pkgName: string): string[] {
	const found = new Set<string>()
	const segs = pkgName.split('/')
	const checkNM = (nmDir: string) => {
		const cand = path.join(nmDir, ...segs)
		if (fs.existsSync(path.join(cand, 'package.json'))) {
			try {
				found.add(fs.realpathSync(cand))
			} catch {
				found.add(cand)
			}
		}
	}

	const visitedModules = new Set<string>()
	const checkTree = (nmDir: string) => {
		if (!fs.existsSync(nmDir)) return
		const real = fs.realpathSync(nmDir)
		if (visitedModules.has(real)) return
		visitedModules.add(real)
		checkNM(nmDir)
		for (const entry of fs.readdirSync(nmDir, { withFileTypes: true })) {
			if (!entry.isDirectory() || entry.name.startsWith('.')) continue
			const child = path.join(nmDir, entry.name)
			if (entry.name.startsWith('@')) {
				for (const scoped of fs.readdirSync(child)) checkTree(path.join(child, scoped, 'node_modules'))
			} else {
				checkTree(path.join(child, 'node_modules'))
			}
		}
	}

	const hasRootPnpmStore = fs.existsSync(path.join(repoDir, 'node_modules', '.pnpm'))
	const walk = (dir: string, depth: number) => {
		if (depth > 4) return
		if (
			depth > 0 &&
			hasRootPnpmStore &&
			(fs.existsSync(path.join(dir, 'node_modules', '.pnpm')) ||
				fs.existsSync(path.join(dir, 'pnpm-lock.yaml')) ||
				fs.existsSync(path.join(dir, 'package-lock.json')) ||
				fs.existsSync(path.join(dir, 'yarn.lock')))
		) {
			return
		}
		const nm = path.join(dir, 'node_modules')
		if (fs.existsSync(nm) && fs.statSync(nm).isDirectory()) {
			checkTree(nm)
			const pnpmStore = path.join(nm, '.pnpm')
			if (fs.existsSync(pnpmStore) && fs.statSync(pnpmStore).isDirectory()) {
				for (const entry of fs.readdirSync(pnpmStore)) {
					checkNM(path.join(pnpmStore, entry, 'node_modules'))
				}
			}
		}
		if (depth >= 3) return
		let entries: fs.Dirent[] = []
		try {
			entries = fs.readdirSync(dir, { withFileTypes: true })
		} catch {
			return
		}
		for (const ent of entries) {
			if (!ent.isDirectory()) continue
			if (ent.name === 'node_modules' || ent.name === '.git' || ent.name === 'dist' || ent.name === '.svelte-kit' || ent.name === '.nuxt') {
				continue
			}
			walk(path.join(dir, ent.name), depth + 1)
		}
	}

	walk(repoDir, 0)
	try {
		const req = createRequire(path.join(repoDir, 'package.json'))
		const resolved = req.resolve(`${pkgName}/package.json`)
		found.add(fs.realpathSync(path.dirname(resolved)))
	} catch {
		// ignore if workspace-only or PnP
	}
	return [...found].sort()
}

function checkPnpmLockfileOverrides(repoDir: string, overrides: Record<string, string>, primaryPackages: string[]): string[] {
	const lockFile = path.join(repoDir, 'pnpm-lock.yaml')
	if (!fs.existsSync(lockFile)) return []
	const content = fs.readFileSync(lockFile, 'utf8')
	const docs = YAML.parseAllDocuments(content).map((d) => d.toJS()?.overrides).filter(Boolean)
	const errors: string[] = []
	for (const pkg of primaryPackages) {
		const want = overrides[pkg]
		if (!want) continue
		const ok = docs.some((ov) => ov?.[pkg] === want)
		if (!ok) {
			errors.push(`pnpm-lock.yaml did not record override ${pkg}=${want}`)
		}
	}
	return errors
}

// Compare extracted preview files with each installed copy. A URL in an
// overrides declaration alone says nothing about what the resolver installed.
async function previewDigests(url: string, name: string) {
	const pacote = (await import('pacote')).default
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'commitkin-preview-'))
	try {
		await pacote.extract(url, dir, { ignoreScripts: true })
		if (JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8')).name !== name) {
			throw new Error('unexpected preview package name')
		}
		const digests: Record<string, string> = {}
		for (const rel of fs.readdirSync(dir, { recursive: true, encoding: 'utf8' })) {
			const file = path.join(dir, rel)
			const info = fs.lstatSync(file)
			if (info.isDirectory()) continue
			if (!info.isFile()) throw new Error('unsupported preview file')
			digests[rel] = crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex')
		}
		if (!digests['package.json'] || Object.keys(digests).length < 2) throw new Error('empty preview')
		return digests
	} finally {
		fs.rmSync(dir, { recursive: true, force: true })
	}
}

export async function verifySubstitutions(
	repoDir: string,
	expectedPackages: Record<string, ExpectedPackageProof>,
	appliedOverrides: Record<string, string>,
	pm: string,
	adapter: AdapterContext,
): Promise<boolean> {
	state.verification.verified = false
	state.verification.checked = true
	state.verification.errors = []
	state.verification.packages = {}
	state.verification.lockfile_verified = true

	if (pm === 'pnpm') {
		const lockErrors = checkPnpmLockfileOverrides(repoDir, appliedOverrides, adapter.primaryPackages)
		if (lockErrors.length > 0) {
			state.verification.lockfile_verified = false
			if (adapter.enforcePnpmLockfileOverrides !== false) {
				state.verification.errors.push(...lockErrors)
			}
		}
	}

	let allOk = state.verification.errors.length === 0
	for (const [pkgName, expected] of Object.entries(expectedPackages)) {
		const copies = findInstalledCopies(repoDir, pkgName)
		if (expected.mode === 'url') {
			expected.strictAllCopies = true
			try {
				if (!expected.url) throw new Error('missing preview URL')
				expected.digests ??= await previewDigests(expected.url, pkgName)
			} catch (err) {
				allOk = false
				state.verification.errors.push(`cannot verify preview for ${pkgName}: ${err}`)
			}
		}
		const proof: PackageVerification = {
			expected_mode: expected.mode,
			expected_version: expected.version,
			expected_dir: expected.dir,
			expected_url: expected.url,
			expected_digests: expected.digests,
			resolved_copies: [],
			verified: false,
		}

		if (copies.length === 0) {
			if (!proof.verified && expected.strictAllCopies) {
				allOk = false
				state.verification.errors.push(`primary package ${pkgName} not found in installed node_modules`)
			}
			state.verification.packages[pkgName] = proof
			continue
		}

		let matchedCount = 0
		for (const copyDir of copies) {
			let installedVersion = ''
			try {
				installedVersion = String(JSON.parse(fs.readFileSync(path.join(copyDir, 'package.json'), 'utf8')).version || '')
			} catch {
				// ignore
			}

			let matched = true
			const mismatches: string[] = []
			if (expected.mode === 'release' || expected.mode === 'registry') {
				if (expected.version && installedVersion !== expected.version) {
					matched = false
					mismatches.push(`version=${installedVersion} want=${expected.version}`)
				}
			} else if (expected.mode === 'url' && !expected.digests) {
				matched = false
				mismatches.push('no verified preview contents')
			} else if (expected.digests && Object.keys(expected.digests).length > 0) {
				const isPackedTarball = typeof appliedOverrides[pkgName] === 'string' && appliedOverrides[pkgName].endsWith('.tgz')
				for (const [rel, wantHash] of Object.entries(expected.digests)) {
					if (expected.mode !== 'url' && isPackedTarball && rel === 'package.json') {
						if (expected.version && installedVersion !== expected.version) {
							matched = false
							mismatches.push(`version=${installedVersion} want=${expected.version}`)
						}
						continue
					}
					const full = path.join(copyDir, rel)
					if (!fs.existsSync(full)) {
						matched = false
						mismatches.push(`missing ${rel}`)
						continue
					}
					const actual = crypto.createHash('sha256').update(fs.readFileSync(full)).digest('hex')
					if (actual !== wantHash) {
						matched = false
						mismatches.push(`${rel}: digest mismatch`)
					}
				}
			}

			proof.resolved_copies.push({ path: copyDir, version: installedVersion, matched, mismatches })
			if (matched) matchedCount++
		}

		proof.verified = expected.strictAllCopies
			? matchedCount > 0 && matchedCount === copies.length
			: matchedCount > 0

		if (!proof.verified && expected.strictAllCopies) {
			allOk = false
			state.verification.errors.push(
				`package ${pkgName} has ${copies.length - matchedCount}/${copies.length} copy(ies) not matching candidate artifact`,
			)
		}
		state.verification.packages[pkgName] = proof
	}

	state.verification.verified = allOk
	return allOk
}
