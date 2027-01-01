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
import type { Overrides, RepoOptions, RunOptions } from '../types.d.ts'

const SVELTE_PACKAGES = [
	'svelte',
	'@sveltejs/*',
	'devalue',
	'esm-env',
	'esrap',
	'is-reference',
	'locate-character',
	'magic-string',
	'zimmerframe',
]

export async function createSvelteAdapter(spec: any) {
	const producerPath = spec.producer_host_dir || path.resolve(spec.workspace || '/work/workspace', 'svelte')

	const context: AdapterContext = {
		name: 'svelte',
		producerRepo: spec.producer_repo || 'sveltejs/svelte',
		producerPath,
		producerMajor: Number(spec.producer_major || 5),
		producerVersion: String(spec.producer_version || ''),
		primaryPackages: ['svelte'],
		yarnPreapprove: SVELTE_PACKAGES,
		useSuiteBranchEnv: true,
		ecosystemCIEnvValue: 'true',
		injectDevDependencies: true,
		enforcePnpmLockfileOverrides: true,

		async prepareProducerOverrides(_dir, _pkg, options, repoOverrides) {
			const overrides: Overrides = {}
			const expectedProofs: Record<string, ExpectedPackageProof> = {}
			if (options.release) {
				if (repoOverrides.svelte && repoOverrides.svelte !== options.release) {
					throw new Error(`conflicting overrides.svelte and --release=${options.release}`)
				}
				overrides.svelte = options.release
				expectedProofs.svelte = {
					mode: 'release',
					version: options.release,
					strictAllCopies: true,
				}
			} else {
				const sveltePkgDir = path.join(context.producerPath, 'packages', 'svelte')
				overrides.svelte = repoOverrides.svelte || sveltePkgDir
				if (typeof overrides.svelte === 'string' && fs.existsSync(path.join(overrides.svelte, 'package.json'))) {
					expectedProofs.svelte = computeLocalDirProof(overrides.svelte, true)
				}
			}
			return { overrides, expectedProofs }
		},
	}

	async function prepareProducer(s: any) {
		if (s.release) {
			context.producerMajor = parseMajorVersion(s.release)
			context.producerVersion = s.release
			return { major: context.producerMajor, version: s.release, source: 'release', producerPath }
		}

		// Reuse pre-staged producer artifact from Go cache if mounted at /artifacts/producer.
		const prebuiltDir = s.prebuilt_producer_dir
		if (prebuiltDir && fs.existsSync(path.join(prebuiltDir, 'packages', 'svelte', 'package.json'))) {
			context.producerPath = prebuiltDir
			const pkg = JSON.parse(fs.readFileSync(path.join(prebuiltDir, 'packages', 'svelte', 'package.json'), 'utf8'))
			context.producerVersion = String(pkg.version || '')
			context.producerMajor = parseMajorVersion(context.producerVersion || '5')
			return {
				major: context.producerMajor,
				version: context.producerVersion,
				source: s.prebuilt_producer_source || 'cache',
				producerPath: prebuiltDir,
			}
		}

		// Checkout & try pkg.svelte.dev or build from source.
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
		setCwd(producerPath)
		const sha = s.producer_commit
			? String(s.producer_commit)
			: fs.existsSync(path.join(producerPath, '.git'))
				? (await $`git log -1 --pretty=format:%H`).trim()
				: ''
		let source = 'source_build'

		if (!s.local && !s.verify && !s.no_registry) {
			const unpacked = await tryPkgSvelteDev(sha, producerPath)
			if (unpacked) source = 'provider:pkg.svelte.dev'
		}

		if (source === 'source_build') {
			setPhase('producer_build')
			setCwd(path.join(producerPath, 'packages', 'svelte'))
			await $`pnpm install --frozen-lockfile`
			const prevPublish = process.env.PUBLISH
			process.env.PUBLISH = '1'
			try {
				await $`pnpm run build`
			} finally {
				process.env.PUBLISH = prevPublish
			}
			if (s.verify) {
				await $`pnpm run test`
			}
		}

		const pkg = JSON.parse(fs.readFileSync(path.join(producerPath, 'packages', 'svelte', 'package.json'), 'utf8'))
		context.producerPath = producerPath
		context.producerVersion = String(pkg.version || '')
		context.producerMajor = parseMajorVersion(context.producerVersion || '5')
		return { major: context.producerMajor, version: context.producerVersion, source, producerPath }
	}

	function buildRunOptions(args: { spec: any; prepared: any; stagedDir: string; suiteWorkspace: string }): RunOptions {
		return {
			root: args.stagedDir,
			workspace: args.suiteWorkspace,
			sveltePath: args.prepared.producerPath,
			svelteMajor: args.prepared.major,
			release: args.spec.release || undefined,
			verify: Boolean(args.spec.verify),
			skipGit: false,
		}
	}

	return { context, prepareProducer, buildRunOptions }
}

async function tryPkgSvelteDev(sha: string, sveltePath: string): Promise<boolean> {
	if (!sha) return false
	const url = `https://pkg.svelte.dev/svelte/c/${sha}`
	let tarball: string | undefined
	for (let attempt = 0; attempt < 4 && !tarball; attempt++) {
		const res = await fetch(url, { method: 'HEAD', redirect: 'manual' })
		const loc = res.headers.get('location')
		if (loc && res.status >= 300 && res.status < 400) {
			tarball = loc
		} else if (res.status !== 503) {
			return false
		} else {
			const wait = Number(res.headers.get('retry-after')) || 15
			await new Promise((r) => setTimeout(r, Math.min(wait, 60) * 1000))
		}
	}
	if (!tarball) return false
	const file = path.join(sveltePath, 'svelte.tgz')
	const res = await fetch(tarball)
	if (!res.ok) return false
	fs.writeFileSync(file, Buffer.from(await res.arrayBuffer()))
	setCwd(sveltePath)
	await $`tar xzf ${file} --strip-components=1 -C packages/svelte`
	fs.rmSync(file, { force: true })
	return true
}
