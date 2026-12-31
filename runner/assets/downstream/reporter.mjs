import path from 'node:path';

export default async function* reporter(events) {
  const report = {passed: [], skipped: [], failed: [], failures: [], errors: 0};
  for await (const {type, data} of events) {
    if (!['test:pass', 'test:fail'].includes(type) || data.details.type === 'suite') continue;
    if (!data.file || path.resolve(data.name) === path.resolve(data.file)) {
      if (type === 'test:fail') report.errors++;
      continue;
    }
    const id = [data.file, data.line, data.name].join(':');
    if (data.skip || data.todo) report.skipped.push(id);
    else if (type === 'test:pass') report.passed.push(id);
    else if (data.details.error.failureType !== 'subtestsFailed') {
      const error = data.details.error.cause ?? data.details.error;
      report.failed.push(id);
      report.failures.push([id, error.name, error.message].join(' '));
    }
  }
  yield JSON.stringify(report);
}
