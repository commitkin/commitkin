// Runtime stub module for upstream tests/*.ts files that import type names
// without the `type` keyword (e.g. `import { RunOptions } from '../types'`).
// Node's built-in type stripping only erases `import type`, so exporting
// undefined placeholders here preserves 100% byte-identical upstream files.

export const RunOptions = undefined
export const Overrides = undefined
export const RepoOptions = undefined
export const Task = undefined
export const EnvironmentData = undefined
export const ProcessEnv = undefined
export const DisableWorkflow = undefined
export const CommandOptions = undefined
export const TestOptions = undefined
