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

// Exact 13 @vitest/* sub-packages from vitest-ecosystem-ci/utils.ts
export const VITEST_SUB_PACKAGES = [
	'browser',
	'browser-playwright',
	'browser-preview',
	'coverage-istanbul',
	'coverage-v8',
	'expect',
	'mocker',
	'pretty-format',
	'snapshot',
	'spy',
	'ui',
	'utils',
	'web-worker',
]

export async function createVitestAdapter(spec: any) {
	const producerPath = spec.producer_host_dir || path.resolve(spec.workspace || '/work/workspace', 'vitest')

	const context: AdapterContext = {
		name: 'vitest',
		producerRepo: spec.producer_repo || 'vitest-dev/vitest',
		producerPath,
		producerMajor: Number(spec.producer_major || 4),
		producerVersion: String(spec.producer_version || ''),
		primaryPackages: ['vitest'],
		ecosystemCIEnvValue: 'true',
		injectDevDependencies: true,
		enforcePnpmLockfileOverrides: true,

		async prepareProducerOverrides(_dir, _pkg, options, repoOverrides) {
			const overrides: Overrides = {}
			const expectedProofs: Record<string, ExpectedPackageProof> = {}

			if (options.release) {
				overrides.vitest = options.release
				for (const sub of VITEST_SUB_PACKAGES) {
					overrides[`@vitest/${sub}`] = options.release
				}
				expectedProofs.vitest = {
					mode: 'release',
					version: options.release,
					strictAllCopies: true,
				}
				return { overrides, expectedProofs }
			}

			const ver = context.producerVersion
			const vitestDir = path.join(context.producerPath, 'packages', 'vitest')
			const pm = (options.agent || 'pnpm').split('@')[0]
			const mapPkg = (pkgName: string, pkgDir: string) => {
				if (pm === 'npm') return pkgDir
				const tarName = `${pkgName.replace('@', '').replace('/', '-')}-${ver}.tgz`
				const tgz = path.join(pkgDir, tarName)
				if (fs.existsSync(tgz)) return `file:${tgz}`
				return pkgDir
			}

			overrides.vitest = repoOverrides.vitest || mapPkg('vitest', vitestDir)
			if (fs.existsSync(path.join(vitestDir, 'package.json'))) {
				expectedProofs.vitest = computeLocalDirProof(vitestDir, true)
			}
			for (const sub of VITEST_SUB_PACKAGES) {
				const pkgName = `@vitest/${sub}`
				const subDir = path.join(context.producerPath, 'packages', sub)
				if (fs.existsSync(path.join(subDir, 'package.json'))) {
					overrides[pkgName] = repoOverrides[pkgName] || mapPkg(pkgName, subDir)
				}
			}

			return { overrides, expectedProofs }
		},
	}

	async function prepareProducer(s: any) {
		if (s.release) {
			context.producerVersion = s.release
			context.producerMajor = parseMajorVersion(s.release)
			return { major: context.producerMajor, version: s.release, source: 'release', producerPath }
		}

		const prebuiltDir = s.prebuilt_producer_dir
		if (prebuiltDir && fs.existsSync(path.join(prebuiltDir, 'packages', 'vitest', 'package.json'))) {
			context.producerPath = prebuiltDir
			const pkg = JSON.parse(fs.readFileSync(path.join(prebuiltDir, 'packages', 'vitest', 'package.json'), 'utf8'))
			context.producerVersion = String(pkg.version || '')
			context.producerMajor = parseMajorVersion(context.producerVersion || '4')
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
				branch: s.producer_branch || 'main',
				tag: s.producer_tag,
				commit: s.producer_commit,
				shallow: true,
			})
		}
		setPhase('producer_build')
		setCwd(producerPath)
		await $`pnpm install --frozen-lockfile`
		await $`pnpm run build`
		await $`pnpm -r --filter=./packages/** exec -- pnpm pack`
		if (s.verify) {
			await $`pnpm run test:ci`
		}

		const pkg = JSON.parse(fs.readFileSync(path.join(producerPath, 'packages', 'vitest', 'package.json'), 'utf8'))
		context.producerPath = producerPath
		context.producerVersion = String(pkg.version || '')
		context.producerMajor = parseMajorVersion(context.producerVersion || '4')
		return { major: context.producerMajor, version: context.producerVersion, source: 'source_build', producerPath }
	}

	function buildRunOptions(args: { spec: any; prepared: any; stagedDir: string; suiteWorkspace: string }): RunOptions {
		return {
			root: args.stagedDir,
			workspace: args.suiteWorkspace,
			vitestPath: args.prepared.producerPath,
			vitestMajor: args.prepared.major,
			release: args.spec.release || undefined,
			verify: Boolean(args.spec.verify),
			skipGit: false,
		}
	}

	return { context, prepareProducer, buildRunOptions }
}
