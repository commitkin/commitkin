#!/usr/bin/env node
// Commitkin unified Ecosystem CI worker entrypoint.
// Executes inside an isolated disposable container (no credentials, no host FS access).

import fs from 'node:fs'
import path from 'node:path'
import { pathToFileURL } from 'node:url'
import { initRuntimeState, state } from './utils.ts'
import { stopRegistry } from './registry.ts'
import { createSvelteAdapter } from './adapters/svelte.ts'
import { createVitestAdapter } from './adapters/vitest.ts'
import { createViteAdapter } from './adapters/vite.ts'
import { createVueAdapter } from './adapters/vue.ts'
import { createNuxtAdapter } from './adapters/nuxt.ts'

const specPath = process.argv[2]
const outPath = process.argv[3]
if (!specPath || !outPath) {
	console.error('usage: runtime.ts <spec.json> <result.json>')
	process.exit(2)
}

const spec = JSON.parse(fs.readFileSync(specPath, 'utf8'))

const result: Record<string, any> = {
	action: spec.action || 'run_suite',
	adapter: spec.adapter,
	suite: spec.suite || '',
	status: 'passed',
	skipped: false,
	skip_reason: '',
	failed_phase: '',
	error: '',
	package_manager: '',
	package_manager_version: '',
	node_version: process.version,
	producer_major: 0,
	producer_version: '',
	producer_source: '',
	producer_dir: '',
	producer_release: '',
	producer_pr_new: '',
	downstream_repo: '',
	resolved_revisions: {},
	overrides_applied: {},
	companions_built: [],
	commands_executed: [],
	phases: [],
	verification: state.verification,
	expected_failure_reason: '',
	disable_workflow: null,
}

function writeResult() {
	result.package_manager = state.detectedPM
	result.package_manager_version = state.detectedPMVersion
	result.downstream_repo = state.downstreamRepo
	result.resolved_revisions = state.resolvedRevisions
	result.overrides_applied = state.overridesApplied
	result.companions_built = state.companionsBuilt
	result.commands_executed = state.commandsExecuted
	result.phases = state.phases
	result.verification = state.verification
	fs.mkdirSync(path.dirname(outPath), { recursive: true })
	fs.writeFileSync(outPath, JSON.stringify(result, null, 2) + '\n', 'utf8')
}

async function createAdapter(name: string) {
	switch (name) {
		case 'svelte':
			return createSvelteAdapter(spec)
		case 'vitest':
			return createVitestAdapter(spec)
		case 'vite':
			return createViteAdapter(spec)
		case 'vue':
			return createVueAdapter(spec)
		case 'nuxt':
			return createNuxtAdapter(spec)
		default:
			throw new Error(`Unsupported ecosystem adapter: ${name}`)
	}
}

async function main() {
	const stagedDir = spec.staged_dir || '/staged'
	const workspace = spec.workspace || '/work/workspace'
	const adapterBundle = await createAdapter(spec.adapter)

	initRuntimeState({
		adapter: adapterBundle.context,
		stagedDir,
		workspace,
		pinnedRevisions: spec.pinned_revisions || {},
		extraEnv: spec.env || {},
	})

	if (spec.action === 'plan_suite') {
		const suitePath = path.join(stagedDir, 'tests', `${spec.suite}.ts`)
		const mod = await import(pathToFileURL(suitePath).href)
		const major = Number(spec.producer_major || adapterBundle.context.producerMajor || 0)
		if (mod.skip != null) {
			if (typeof mod.skip === 'string') {
				result.skipped = true
				result.skip_reason = mod.skip
			} else if (typeof mod.skip === 'object' && major && mod.skip[major]) {
				result.skipped = true
				result.skip_reason = String(mod.skip[major])
			}
		}
		if (mod.disableWorkflow) {
			result.disable_workflow = mod.disableWorkflow
		}
		if (typeof mod.rolldownViteExpectedFailureReason === 'string') {
			result.expected_failure_reason = mod.rolldownViteExpectedFailureReason.trim()
		}
		return
	}

	if (spec.action === 'build_producer') {
		const built = await adapterBundle.prepareProducer(spec)
		result.producer_major = built.major
		result.producer_version = built.version
		result.producer_source = built.source
		result.producer_dir = built.producerPath || ''
		result.producer_release = built.release || spec.release || ''
		result.producer_pr_new = built.prNew || ''
		return
	}

	// Default action: run_suite (executes the byte-identical tests/<suite>.ts module!).
	const prepared = await adapterBundle.prepareProducer(spec)
	result.producer_major = prepared.major
	result.producer_version = prepared.version
	result.producer_source = prepared.source

	const suitePath = path.join(stagedDir, 'tests', `${spec.suite}.ts`)
	if (!fs.existsSync(suitePath)) {
		throw new Error(`Suite module not found: ${suitePath}`)
	}
	const mod = await import(pathToFileURL(suitePath).href)

	if (mod.disableWorkflow) {
		result.disable_workflow = mod.disableWorkflow
	}
	if (typeof mod.rolldownViteExpectedFailureReason === 'string') {
		result.expected_failure_reason = mod.rolldownViteExpectedFailureReason.trim()
	}

	// Honor upstream suite skip export (e.g. Nuxt major gating & bridge).
	if (mod.skip != null) {
		let skipReason = ''
		if (typeof mod.skip === 'string') {
			skipReason = mod.skip
		} else if (typeof mod.skip === 'object' && prepared.major && mod.skip[prepared.major]) {
			skipReason = String(mod.skip[prepared.major])
		}
		if (skipReason) {
			result.status = 'skipped'
			result.skipped = true
			result.skip_reason = skipReason
			return
		}
	}

	const suiteWorkspace = path.resolve(workspace, spec.suite)
	fs.mkdirSync(suiteWorkspace, { recursive: true })

	const runOptions = adapterBundle.buildRunOptions({
		spec,
		prepared,
		stagedDir,
		suiteWorkspace,
	})

	await mod.test(runOptions)
}

try {
	await main()
} catch (err: any) {
	result.status = state.failedStatus || 'infra_failure'
	result.failed_phase = state.failedPhase || state.currentPhase
	result.error = state.failedError || err?.message || String(err)
} finally {
	await stopRegistry()
	writeResult()
}

process.exit(result.status === 'passed' || result.status === 'skipped' ? 0 : 1)
