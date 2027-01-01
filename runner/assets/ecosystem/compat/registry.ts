// On-demand isolated Verdaccio local registry for Vue's local-build fallback
// and suites that import { REGISTRY_ADDRESS } from '../registry.ts'.

import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'

export const REGISTRY_PORT = 6173
export const REGISTRY_ADDRESS = `http://localhost:${REGISTRY_PORT}/`

let serverInstance: any = null
let storageDir: string | null = null

export async function startRegistry(): Promise<any> {
	if (serverInstance) {
		return serverInstance
	}
	const { runServer } = await import('verdaccio')
	storageDir = fs.mkdtempSync(path.join(os.tmpdir(), 'commitkin-verdaccio-'))
	const config = {
		storage: storageDir,
		self_path: storageDir,
		uplinks: {
			npmjs: {
				url: 'https://registry.npmjs.org/',
				max_fails: 5,
				maxage: '10m',
				timeout: '60s',
			},
		},
		packages: {
			'vue': { access: '$all', publish: '$all', proxy: 'npmjs' },
			'@vue/*': { access: '$all', publish: '$all', proxy: 'npmjs' },
			'@*/*': { access: '$all', publish: '$all', proxy: 'npmjs' },
			'**': { access: '$all', publish: '$all', proxy: 'npmjs' },
		},
		log: { type: 'stdout', format: 'pretty', level: 'error' },
		security: {
			api: { legacy: true },
		},
	}

	const app = await runServer(config)
	await new Promise<void>((resolve, reject) => {
		const timer = setTimeout(() => reject(new Error('Verdaccio failed to start within 60s')), 60_000)
		app.listen(REGISTRY_PORT, '127.0.0.1', () => {
			clearTimeout(timer)
			resolve()
		})
		app.on('error', (err: Error) => {
			clearTimeout(timer)
			reject(err)
		})
	})
	serverInstance = app
	return app
}

export async function stopRegistry(): Promise<void> {
	if (serverInstance) {
		const srv = serverInstance
		serverInstance = null
		await new Promise<void>((resolve) => {
			try {
				srv.close(() => resolve())
			} catch {
				resolve()
			}
		})
	}
	if (storageDir) {
		try {
			fs.rmSync(storageDir, { recursive: true, force: true })
		} catch {
			// ignore
		}
		storageDir = null
	}
}
