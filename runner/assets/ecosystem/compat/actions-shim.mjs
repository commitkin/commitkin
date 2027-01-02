// Minimal no-op shim for @actions/core and @actions/cache when running unchanged
// upstream ecosystem CI modules outside GitHub Actions.
export function startGroup(name) { console.log(`--- ${name}`) }
export function endGroup() {}
export function info(msg) { console.log(msg) }
export function warning(msg) { console.warn(msg) }
export function error(msg) { console.error(msg) }
export function setFailed(msg) { console.error(msg); process.exitCode = 1 }
export function getInput() { return '' }
export function setOutput() {}
export async function restoreCache() { return undefined }
export async function saveCache() { return 0 }
export default { startGroup, endGroup, info, warning, error, setFailed, getInput, setOutput, restoreCache, saveCache }
