import { registerHooks } from 'node:module';
import { appendFileSync, realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

registerHooks({
  load(url, context, nextLoad) {
    const result = nextLoad(url, context);
    if (url.startsWith('file:')) {
      const file = realpathSync(fileURLToPath(url));
      if (file.startsWith(process.env.COMMITKIN_TARGET + '/') && !file.endsWith('.json')) {
        appendFileSync('/tmp/imports', JSON.stringify([process.argv[1], file]) + '\n');
      }
    }
    return result;
  }
});
