export type ProcessEnv = Record<string, string | undefined>

export interface Overrides {
	[key: string]: string | boolean
}

export type Task = string | { script: string; args?: string[] } | (() => Promise<any>)

export interface DisableWorkflow {
	scheduled?: string
	selected?: string
}

export interface EnvironmentData {
	root: string
	workspace: string
	cwd: string
	env: ProcessEnv
	sveltePath?: string
	vitestPath?: string
	vitePath?: string
	vuePath?: string
	nuxtPath?: string
}

export interface RunOptions {
	workspace: string
	root: string
	verify?: boolean
	skipGit?: boolean
	release?: string
	agent?: string
	agentVersion?: string
	build?: Task | Task[]
	test?: Task | Task[]
	e2e?: Task | Task[]
	beforeInstall?: Task | Task[]
	afterInstall?: Task | Task[]
	beforeBuild?: Task | Task[]
	beforeTest?: Task | Task[]
	stackPath?: string
	projectPath?: string
	[key: string]: any

	// Framework-specific fields passed through transparently by adapters
	sveltePath?: string
	svelteMajor?: number
	vitestPath?: string
	vitestMajor?: number
	vitePath?: string
	viteMajor?: number
	rolldownRelease?: string
	vuePath?: string
	vueVersion?: string
	overrideVueVersion?: string
	patchFiles?: Record<string, (content: string, overrides: Overrides) => string>
	nuxtPath?: string
	nuxtMajor?: number
	nuxtRepo?: string
	nightly?: string
	prNew?: string
	nitroRef?: string
	h3Ref?: string
	installDirs?: string[]
	repo?: string
}

export interface RepoOptions {
	repo: string
	dir?: string
	branch?: string
	tag?: string
	commit?: string
	shallow?: boolean
	overrides?: Overrides
}

export interface CommandOptions {
	suites?: string[]
	repo?: string
	branch?: string
	tag?: string
	commit?: string
	release?: string
	verify?: boolean
	skipGit?: boolean
	local?: boolean
	rolldownRef?: string
	nightly?: string
	prNew?: string
	nitroRef?: string
	h3Ref?: string
}
