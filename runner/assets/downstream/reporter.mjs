import path from 'node:path';

export default async function* reporter(events) {
  const report = {passed: [], skipped: [], failed: [], failures: [], propagated: [], errors: 0};
  const entries = new Set();
  const ancestry = new Map();
  for await (const {type, data} of events) {
    if (!['test:start', 'test:pass', 'test:fail'].includes(type)) continue;
    if (!data.file || path.resolve(data.name) === path.resolve(data.file)) {
      if (type === 'test:fail') report.errors++;
      continue;
    }
    const entry = path.resolve(data.entryFile ?? data.file);
    // start/pass/fail are in reporting order, including for concurrent subtests.
    const parents = ancestry.get(entry) ?? [];
    const location = [data.file, data.line, data.column, data.name];
    if (type === 'test:start') {
      parents[data.nesting] = location;
      ancestry.set(entry, parents);
      continue;
    }
    const failure = data.details.error?.failureType;
    const suite = data.details.type === 'suite';
    if (type === 'test:fail' && failure !== 'subtestsFailed' && (suite || failure !== 'testCodeFailure')) {
      // Hook failures, cancellations and timeouts are incomplete runs.
      report.errors++;
      continue;
    }
    if (suite) continue;
    const id = JSON.stringify([entry, ...parents.slice(0, data.nesting), location]);
    if (data.skip || data.todo) {
      report.skipped.push(id);
      continue;
    }
    if (failure === 'subtestsFailed') {
      report.propagated.push(id);
      continue;
    }
    entries.add(entry);
    if (type === 'test:pass') report.passed.push(id);
    else {
      const error = data.details.error.cause ?? data.details.error;
      report.failed.push(id);
      report.failures.push([id, error.name, error.message ?? String(error)].join(' '));
    }
  }
  yield JSON.stringify({...report, entries: [...entries]});
}
