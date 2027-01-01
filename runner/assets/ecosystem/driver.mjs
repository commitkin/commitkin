#!/usr/bin/env node
// Commitkin Ecosystem CI in-container/host execution & verification driver.
// Uses only Node.js built-in modules (no third-party npm dependencies).

import fs from 'node:fs'
import path from 'node:path'
import crypto from 'node:crypto'
import { spawn } from 'node:child_process'
import { createRequire } from 'node:module'

const specPath = process.argv[2]
const outPath = process.argv[3]
if (!specPath || !outPath) {
	console.error('usage: driver.mjs <spec.json> <result.json>')
	process.exit(2)
}

const spec = JSON.parse(fs.readFileSync(specPath, 'utf8'))

const result = {
	mode: spec.action || 'suite',
	status: 'passed',
	failed_phase: '',
	error: '',
	package_manager: '',
	package_manager_version: '',
	node_version: process.version,
	phases: [],
	verification: {
		checked: false,
		verified: false,
		packages: {},
		errors: [],
	},
}

function writeResult() {
	fs.mkdirSync(path.dirname(outPath), { recursive: true })
	fs.writeFileSync(outPath, JSON.stringify(result, null, 2) + '\n', 'utf8')
}

function splitCommand(cmd) {
	const args = []
	let cur = ''
	let quote = null
	for (let i = 0; i < cmd.length; i++) {
		const ch = cmd[i]
		if (quote) {
			if (ch === quote) {
				quote = null
			} else if (ch === '\\' && quote === '"' && i + 1 < cmd.length) {
				cur += cmd[++i]
			} else {
				cur += ch
			}
		} else if (ch === '"' || ch === "'") {
			quote = ch
		} else if (/\s/.test(ch)) {
			if (cur.length > 0) {
				args.push(cur)
				cur = ''
			}
		} else {
			cur += ch
		}
	}
	if (cur.length > 0) {
		args.push(cur)
	}
	return args
}

function runCommand(phase, cmdStr, cwd, extraEnv = {}) {
	return new Promise((resolve) => {
		const started = Date.now()
		const argv = splitCommand(cmdStr)
		if (argv.length === 0) {
			resolve({ ok: true, code: 0, duration_ms: 0, tail: '' })
			return
		}
		const [bin, ...args] = argv
		console.log(`[commitkin:${phase}] (${cwd}) $ ${cmdStr}`)
		const env = { ...process.env, ...spec.env, ...extraEnv }
		const proc = spawn(bin, args, {
			cwd,
			env,
			stdio: ['ignore', 'pipe', 'pipe'],
		})
		const tailChunks = []
		let tailLen = 0
		const maxTail = 64 * 1024
		const record = (buf, stream) => {
			stream.write(buf)
			tailChunks.push(buf)
			tailLen += buf.length
			while (tailLen > maxTail && tailChunks.length > 1) {
				tailLen -= tailChunks.shift().length
			}
		}
		proc.stdout.on('data', (chunk) => record(chunk, process.stdout))
		proc.stderr.on('data', (chunk) => record(chunk, process.stderr))
		proc.on('error', (err) => {
			const entry = {
				phase,
				command: cmdStr,
				workdir: cwd,
				exit_code: -1,
				duration_ms: Date.now() - started,
				error: err.message,
			}
			result.phases.push(entry)
			resolve({ ok: false, code: -1, error: err.message, tail: '' })
		})
		proc.on('close', (code) => {
			const exitCode = code ?? -1
			const tail = Buffer.concat(tailChunks).toString('utf8')
			const entry = {
				phase,
				command: cmdStr,
				workdir: cwd,
				exit_code: exitCode,
				duration_ms: Date.now() - started,
			}
			if (exitCode !== 0) {
				entry.output_tail = tail.slice(-8192)
			}
			result.phases.push(entry)
			resolve({ ok: exitCode === 0, code: exitCode, tail })
		})
	})
}

function captureCommand(bin, args, cwd) {
	return new Promise((resolve) => {
		const proc = spawn(bin, args, {
			cwd,
			env: { ...process.env, ...spec.env },
			stdio: ['ignore', 'pipe', 'pipe'],
		})
		let out = ''
		let err = ''
		proc.stdout.on('data', (c) => (out += c.toString('utf8')))
		proc.stderr.on('data', (c) => (err += c.toString('utf8')))
		proc.on('error', () => resolve({ ok: false, out, err }))
		proc.on('close', (code) => resolve({ ok: code === 0, out: out.trim(), err: err.trim() }))
	})
}

function detectPackageManager(repoDir) {
	if (spec.package_manager) {
		return spec.package_manager
	}
	const pkgPath = path.join(repoDir, 'package.json')
	if (fs.existsSync(pkgPath)) {
		try {
			const pkg = JSON.parse(fs.readFileSync(pkgPath, 'utf8'))
			if (typeof pkg.packageManager === 'string') {
				const pm = pkg.packageManager.split('@')[0].trim()
				if (pm === 'pnpm' || pm === 'yarn' || pm === 'npm') {
					return pm
				}
			}
		} catch {
			// fall through to lockfile detection
		}
	}
	if (fs.existsSync(path.join(repoDir, 'pnpm-lock.yaml')) || fs.existsSync(path.join(repoDir, 'pnpm-workspace.yaml'))) {
		return 'pnpm'
	}
	if (fs.existsSync(path.join(repoDir, 'yarn.lock'))) {
		return 'yarn'
	}
	if (fs.existsSync(path.join(repoDir, 'package-lock.json'))) {
		return 'npm'
	}
	return 'pnpm'
}

function resolveTaskCommand(task, pm, scripts) {
	if (scripts && Object.prototype.hasOwnProperty.call(scripts, task)) {
		if (pm === 'pnpm') return `pnpm run ${task}`
		if (pm === 'yarn') return `yarn run ${task}`
		return `npm run ${task}`
	}
	return task
}

function sha256File(filePath) {
	const hash = crypto.createHash('sha256')
	hash.update(fs.readFileSync(filePath))
	return hash.digest('hex')
}

function hashDirectoryFiles(dir, relFiles) {
	const out = {}
	for (const rel of relFiles) {
		const full = path.join(dir, rel)
		if (fs.existsSync(full) && fs.statSync(full).isFile()) {
			out[rel] = sha256File(full)
		}
	}
	return out
}

function findInstalledCopies(repoDir, pkgName) {
	const found = new Set()
	const segs = pkgName.split('/')
	const checkNM = (nmDir) => {
		const candidate = path.join(nmDir, ...segs)
		const pkgJson = path.join(candidate, 'package.json')
		if (fs.existsSync(pkgJson)) {
			try {
				found.add(fs.realpathSync(candidate))
			} catch {
				found.add(candidate)
			}
		}
	}

	const hasRootPnpmStore = fs.existsSync(path.join(repoDir, 'node_modules', '.pnpm'))
	const walk = (dir, depth) => {
		if (depth > 4) return
		const isStandaloneNestedProject =
			depth > 0 &&
			hasRootPnpmStore &&
			(fs.existsSync(path.join(dir, 'node_modules', '.pnpm')) ||
				fs.existsSync(path.join(dir, 'pnpm-lock.yaml')) ||
				fs.existsSync(path.join(dir, 'package-lock.json')) ||
				fs.existsSync(path.join(dir, 'yarn.lock')))
		if (isStandaloneNestedProject) {
			return
		}
		const nm = path.join(dir, 'node_modules')
		if (fs.existsSync(nm) && fs.statSync(nm).isDirectory()) {
			checkNM(nm)
			// Check pnpm virtual store for any installed copy of pkgName.
			const pnpmStore = path.join(nm, '.pnpm')
			if (fs.existsSync(pnpmStore) && fs.statSync(pnpmStore).isDirectory()) {
				const safePrefix = pkgName.replace('/', '+') + '@'
				for (const entry of fs.readdirSync(pnpmStore)) {
					if (entry.startsWith(safePrefix)) {
						checkNM(path.join(pnpmStore, entry, 'node_modules'))
					}
				}
			}
		}
		if (depth >= 3) return
		let entries = []
		try {
			entries = fs.readdirSync(dir, { withFileTypes: true })
		} catch {
			return
		}
		for (const ent of entries) {
			if (!ent.isDirectory()) continue
			if (ent.name === 'node_modules' || ent.name === '.git' || ent.name === 'dist' || ent.name === '.svelte-kit') {
				continue
			}
			walk(path.join(dir, ent.name), depth + 1)
		}
	}

	walk(repoDir, 0)

	// Also attempt Node module resolution from repo root.
	try {
		const req = createRequire(path.join(repoDir, 'package.json'))
		const resolvedPkg = req.resolve(`${pkgName}/package.json`)
		found.add(fs.realpathSync(path.dirname(resolvedPkg)))
	} catch {
		// Some workspaces only depend on pkgName in subpackages or via PnP.
	}

	return [...found].sort()
}

function verifySubstitutions(repoDir, expectedPackages) {
	result.verification.checked = true
	result.verification.errors = []
	result.verification.packages = {}

	if (!expectedPackages || Object.keys(expectedPackages).length === 0) {
		result.verification.verified = true
		return true
	}

	let allOk = true
	for (const [pkgName, expected] of Object.entries(expectedPackages)) {
		const copies = findInstalledCopies(repoDir, pkgName)
		const pkgProof = {
			expected_mode: expected.mode,
			expected_version: expected.version || '',
			expected_dir: expected.dir || '',
			expected_digests: expected.digests || {},
			resolved_copies: [],
			verified: false,
		}

		if (copies.length === 0) {
			// For Yarn Berry PnP (.pnp.cjs), check resolution via yarn node if available.
			const pnpFile = path.join(repoDir, '.pnp.cjs')
			if (fs.existsSync(pnpFile)) {
				const pnpContent = fs.readFileSync(pnpFile, 'utf8')
				if (expected.mode === 'local' && expected.dir && pnpContent.includes(expected.dir)) {
					pkgProof.resolved_copies.push({ path: expected.dir, matched: true, via: 'yarn-pnp' })
					pkgProof.verified = true
				} else if (expected.mode === 'release' && expected.version && pnpContent.includes(`${pkgName}@npm:${expected.version}`)) {
					pkgProof.resolved_copies.push({ path: pnpFile, version: expected.version, matched: true, via: 'yarn-pnp' })
					pkgProof.verified = true
				}
			}
			if (!pkgProof.verified) {
				allOk = false
				result.verification.errors.push(`package ${pkgName} was not found in installed node_modules`)
			}
			result.verification.packages[pkgName] = pkgProof
			continue
		}

		let matchedCount = 0
		for (const copyDir of copies) {
			let installedVersion = ''
			try {
				const copyPkg = JSON.parse(fs.readFileSync(path.join(copyDir, 'package.json'), 'utf8'))
				installedVersion = copyPkg.version || ''
			} catch {
				// ignore
			}

			let matched = true
			const mismatches = []
			if (expected.mode === 'release') {
				if (expected.version && installedVersion !== expected.version) {
					matched = false
					mismatches.push(`version=${installedVersion} want=${expected.version}`)
				}
			} else if (expected.mode === 'local') {
				const expectedFiles = Object.keys(expected.digests || {})
				if (expectedFiles.length > 0) {
					const actualDigests = hashDirectoryFiles(copyDir, expectedFiles)
					for (const [rel, wantHash] of Object.entries(expected.digests)) {
						if (actualDigests[rel] !== wantHash) {
							matched = false
							mismatches.push(`${rel}: digest mismatch`)
						}
					}
				} else if (expected.dir) {
					try {
						if (fs.realpathSync(copyDir) !== fs.realpathSync(expected.dir)) {
							matched = false
							mismatches.push(`path=${copyDir} want=${expected.dir}`)
						}
					} catch {
						matched = false
						mismatches.push(`realpath check failed for ${copyDir}`)
					}
				}
			}

			pkgProof.resolved_copies.push({
				path: copyDir,
				version: installedVersion,
				matched,
				mismatches,
			})
			if (matched) {
				matchedCount++
			}
		}

		// Every installed copy of the primary producer package must match the candidate!
		if (expected.strict_all_copies) {
			pkgProof.verified = matchedCount > 0 && matchedCount === copies.length
			if (!pkgProof.verified) {
				allOk = false
				result.verification.errors.push(
					`package ${pkgName} has ${copies.length - matchedCount}/${copies.length} copy(ies) not matching candidate artifact`,
				)
			}
		} else {
			pkgProof.verified = matchedCount > 0
			if (!pkgProof.verified) {
				allOk = false
				result.verification.errors.push(`package ${pkgName} has no installed copy matching candidate artifact`)
			}
		}
		result.verification.packages[pkgName] = pkgProof
	}

	result.verification.verified = allOk
	return allOk
}

async function runPhaseList(phaseName, cmds, workdir, pm, scripts, failStatus) {
	for (const cmd of cmds || []) {
		const resolved = resolveTaskCommand(cmd, pm, scripts)
		const r = await runCommand(phaseName, resolved, workdir)
		if (!r.ok) {
			result.status = failStatus
			result.failed_phase = phaseName
			result.error = `${phaseName} command failed (exit ${r.code}): ${resolved}`
			return false
		}
	}
	return true
}

async function main() {
	const repoDir = spec.repo_dir
	const workdir = spec.workdir && spec.workdir !== '.' ? path.resolve(repoDir, spec.workdir) : repoDir
	const pm = detectPackageManager(repoDir)
	result.package_manager = pm

	const ver = await captureCommand(pm, ['--version'], repoDir)
	if (ver.ok) {
		const lines = ver.out.split(/\r?\n/).filter(Boolean)
		result.package_manager_version = lines[lines.length - 1] || ''
	}

	const pkgPath = path.join(repoDir, 'package.json')
	let scripts = {}
	if (fs.existsSync(pkgPath)) {
		try {
			scripts = JSON.parse(fs.readFileSync(pkgPath, 'utf8')).scripts || {}
		} catch {
			scripts = {}
		}
	}

	if (spec.action === 'build_producer') {
		const installOk = await runPhaseList('producer_install', spec.install_commands, workdir, pm, scripts, 'build_failure')
		if (!installOk) return
		const buildOk = await runPhaseList('producer_build', spec.build_commands, workdir, pm, scripts, 'build_failure')
		if (!buildOk) return
		if (spec.verify && spec.verify_commands && spec.verify_commands.length > 0) {
			const verifyOk = await runPhaseList('producer_verify', spec.verify_commands, workdir, pm, scripts, 'test_failure')
			if (!verifyOk) return
		}
		return
	}

	if (spec.action === 'pm_version') {
		// Lightweight probe for exact package manager + version before host YAML patching.
		return
	}

	// Suite or companion execution lifecycle.
	if (!(await runPhaseList('before_install', spec.before_install, workdir, pm, scripts, 'infra_failure'))) {
		return
	}

	if (spec.install_commands && spec.install_commands.length > 0) {
		if (!(await runPhaseList('install', spec.install_commands, repoDir, pm, scripts, 'infra_failure'))) {
			return
		}
	} else {
		let installCmd = 'pnpm install --no-frozen-lockfile --strict-peer-dependencies false'
		if (spec.frozen_install) {
			if (pm === 'pnpm') installCmd = 'pnpm install --frozen-lockfile'
			else if (pm === 'yarn') installCmd = 'yarn install --immutable'
			else installCmd = 'npm ci'
		} else {
			if (pm === 'yarn') installCmd = 'yarn install'
			else if (pm === 'npm') installCmd = 'npm install'
		}
		if (!(await runPhaseList('install', [installCmd], repoDir, pm, scripts, 'infra_failure'))) {
			return
		}
	}

	// Pre-build dependency substitution verification.
	if (spec.expected_packages && Object.keys(spec.expected_packages).length > 0) {
		if (!verifySubstitutions(repoDir, spec.expected_packages)) {
			result.status = 'dependency_resolution_failure'
			result.failed_phase = 'verify_overrides'
			result.error = result.verification.errors.join('; ')
			return
		}
	}

	if (!(await runPhaseList('before_build', spec.before_build, workdir, pm, scripts, 'build_failure'))) {
		return
	}
	if (!(await runPhaseList('build', spec.build, workdir, pm, scripts, 'build_failure'))) {
		return
	}
	if (!(await runPhaseList('before_test', spec.before_test, workdir, pm, scripts, 'infra_failure'))) {
		return
	}
	if (spec.test && spec.test.length > 0) {
		if (!(await runPhaseList('test', spec.test, workdir, pm, scripts, 'test_failure'))) {
			return
		}
	}

	// Post-test re-verification to ensure tests did not overwrite or bypass substituted packages.
	if (spec.expected_packages && Object.keys(spec.expected_packages).length > 0) {
		if (!verifySubstitutions(repoDir, spec.expected_packages)) {
			result.status = 'dependency_resolution_failure'
			result.failed_phase = 'post_verify_overrides'
			result.error = result.verification.errors.join('; ')
			return
		}
	}
}

try {
	await main()
} catch (err) {
	result.status = 'infra_failure'
	result.error = err?.stack || String(err)
} finally {
	writeResult()
}

process.exit(result.status === 'passed' ? 0 : 1)
