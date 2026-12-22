<?php
declare(strict_types=1);

const ARCHIVE = '/inputs/change.zip';

function check(bool $condition, string $message): void {
    if (!$condition) {
        throw new RuntimeException($message);
    }
}

function command(array $args, bool $required = true): int {
    // Prefix subprocess output so only the adapter can emit protocol markers.
    $process = proc_open($args, [0 => ['file', '/dev/null', 'r'], 1 => ['pipe', 'w'], 2 => ['redirect', 1]], $pipes);
    check(is_resource($process), 'Could not start ' . $args[0]);
    while (($line = fgets($pipes[1])) !== false) {
        fwrite(STDERR, '| ' . rtrim($line, "\r\n") . "\n");
    }
    fclose($pipes[1]);
    $code = proc_close($process);
    check(!$required || $code === 0, $args[0] . ' ' . ($args[1] ?? '') . ' failed');
    return $code;
}

function composer(string ...$args): void {
    command(['composer', '--no-plugins', '--no-scripts', '--no-interaction', ...$args]);
}

function metadata(string $file): stdClass {
    $data = json_decode(file_get_contents($file), false, flags: JSON_THROW_ON_ERROR);
    check($data instanceof stdClass, "Invalid metadata in $file");
    return $data;
}

function lockedPackages(stdClass $lock): array {
    return [...$lock->packages, ...($lock->{'packages-dev'} ?? [])];
}

function ordinaryLibrary(stdClass $package, string $name): void {
    check($package->name === $name && ($package->type ?? 'library') === 'library', 'Expected a Composer library named ' . $name);
}

function localSetup(string $key): void {
    if ($setup = getenv($key)) {
        command(['sh', '-ec', $setup]);
    }
}

function installedFiles(string $path, bool $excludeGit = false): array {
    $files = [];
    $entries = new RecursiveDirectoryIterator($path, FilesystemIterator::SKIP_DOTS);
    if ($excludeGit) {
        // Composer can fall back to a cached Git checkout. Its administrative files vary by clone.
        $entries = new RecursiveCallbackFilterIterator($entries, static fn($file) => $file->getFilename() !== '.git');
    }
    $tree = new RecursiveIteratorIterator($entries);
    foreach ($tree as $file) {
        check($file->isFile() && !$file->isLink(), 'Unsupported entry in installed package');
        $files[substr($file->getPathname(), strlen($path) + 1)] = hash_file('sha256', $file->getPathname());
    }
    ksort($files);
    return $files;
}

function archiveFiles(ZipArchive $zip): array {
    $files = [];
    for ($i = 0; $i < $zip->numFiles; $i++) {
        $name = $zip->getNameIndex($i);
        if (str_ends_with($name, '/')) {
            continue;
        }
        check(!isset($files[$name]) && !str_starts_with($name, '/') && !in_array('..', explode('/', $name), true), 'Invalid package ZIP entry');
        $stream = $zip->getStream($name);
        $ctx = hash_init('sha256');
        check(is_resource($stream), 'Unreadable package ZIP entry');
        hash_update_stream($ctx, $stream);
        fclose($stream);
        $files[$name] = hash_final($ctx);
    }
    ksort($files);
    return $files;
}

function installArtifact(string $name): string {
    $root = metadata('composer.json');
    $lock = metadata('composer.lock');
    check(!file_exists('vendor') && !is_link('vendor'), 'Verification requires a clean Composer installation');
    $others = [];
    $target = null;
    foreach ([$root, ...lockedPackages($lock)] as $entry) {
        check(!isset($entry->replace->$name) && !isset($entry->provide->$name), 'Target is replaced or provided by another package');
    }
    foreach (lockedPackages($lock) as $entry) {
        if ($entry->name !== $name) {
            $others[$entry->name] = $entry;
            continue;
        }
        ordinaryLibrary($entry, $name);
        check($target === null && ($entry->dist->type ?? '') === 'zip' && str_starts_with($entry->dist->url ?? '', 'https://')
            && (preg_match('/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/iD', $entry->dist->reference ?? '') ||
                preg_match('/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/iD', $entry->source->reference ?? '') ||
                preg_match('/^[a-f0-9]{40}$/iD', $entry->dist->shasum ?? '')), 'Expected one locked registry ZIP for the target');
        $target = $entry;
    }
    check($target !== null, 'Target package is missing from composer.lock');
    $zip = new ZipArchive;
    check($zip->open(ARCHIVE) === true, 'Invalid producer ZIP');
    $package = json_decode($zip->getFromName('composer.json'), false, flags: JSON_THROW_ON_ERROR);
    ordinaryLibrary($package, $name);
    $files = archiveFiles($zip);
    $zip->close();
    $digest = hash_file('sha256', ARCHIVE);
    $package->version ??= $target->version;
    $package->dist = (object)['type' => 'zip', 'url' => 'file://' . ARCHIVE, 'reference' => substr($digest, 0, 40), 'shasum' => sha1_file(ARCHIVE)];
    unset($package->source);
    // Give the offline solver only the revision under test and the app's locked packages.
    $root->repositories = [['type' => 'package', 'package' => [$package, ...array_values($others)]], ['packagist.org' => false]];
    check(file_put_contents('composer.json', json_encode($root, JSON_THROW_ON_ERROR)) !== false, 'Could not write composer.json');
    composer('update', $name, '--no-install', '--no-audit', '--no-progress');
    composer('install', '--prefer-dist', '--no-progress');
    composer('check-platform-reqs');
    localSetup('COMMITKIN_SETUP');

    require 'vendor/composer/InstalledVersions.php';
    $graph = [];
    $installed = null;
    foreach (lockedPackages(metadata('composer.lock')) as $entry) {
        $path = Composer\InstalledVersions::getInstallPath($entry->name);
        if ($entry->name === $name) {
            $installed = realpath($path);
            check($entry->dist->url === $package->dist->url && $entry->dist->reference === $package->dist->reference
                && Composer\InstalledVersions::getReference($name) === $package->dist->reference
                && $installed && installedFiles($installed) === $files, 'Installed target differs from the producer archive');
            $version = $entry->version;
        } else {
            check(isset($others[$entry->name]) && $entry->version === $others[$entry->name]->version
                && ($entry->source ?? null) == ($others[$entry->name]->source ?? null)
                && ($entry->dist ?? null) == ($others[$entry->name]->dist ?? null), 'Composer changed a locked dependency');
            $graph[$entry->name] = [$entry, $path ? installedFiles(realpath($path), true) : null];
        }
    }
    check($installed && count($graph) === count($others), 'Composer changed the package selection');
    ksort($graph);
    echo 'COMMITKIN_PACKAGE ', json_encode(['artifact' => $digest, 'installed' => $digest, 'selected_version' => $version,
        'dependencies' => hash('sha256', json_encode($graph, JSON_THROW_ON_ERROR))]), "\n";
    return $installed;
}

function phpunitArgs(): array {
    $args = json_decode(getenv('COMMITKIN_COMMAND'), true, flags: JSON_THROW_ON_ERROR);
    if (($args[0] ?? null) === 'php') {
        array_shift($args);
    }
    check(in_array(array_shift($args), ['vendor/bin/phpunit', './vendor/bin/phpunit'], true), 'Expected vendor/bin/phpunit');
    for ($i = 0; $i < count($args); $i++) {
        $arg = $args[$i];
        if (preg_match('/^(--filter|--testsuite|--configuration|-c)(?:=(.*))?$/D', $arg, $match)) {
            $value = $match[2] ?? ($args[++$i] ?? '');
            check($value !== '' && !str_starts_with($value, '-'), 'Missing PHPUnit option value');
        } else {
            check(preg_match('~^[\w./-]+$~D', $arg) === 1 && !str_starts_with($arg, '/') && !str_starts_with($arg, '-')
                && !in_array('..', explode('/', $arg), true), 'Unsupported PHPUnit argument');
        }
    }
    return $args;
}

function testApp(string $name, bool $counts): int {
    $args = phpunitArgs();
    $path = installArtifact($name);
    $results = runPhpunit($path, $args, $counts);
    $report = ['passed' => count($results['passed']), 'failures' => $results['failures']];
    if ($counts) {
        $report['phpunit'] = ['assertions' => $results['assertions'], 'skipped' => $results['skipped']];
    }
    echo 'COMMITKIN_RESULTS ', json_encode($report, JSON_THROW_ON_ERROR), "\n";
    return $results['failures'] ? 1 : 0;
}

function runPhpunit(string $path, array $args, bool $counts, ?array $selected = null): array {
    // Each attempt starts in a new container. Keep the report outside the consumer checkout.
    $dir = '/tmp/phpunit-' . bin2hex(random_bytes(12));
    check(mkdir($dir, 0700), 'Could not create the PHPUnit report directory');
    putenv("COMMITKIN_TARGET_PATH=$path/");
    putenv("COMMITKIN_LOADED_FILE=$dir/loaded");
    check(file_put_contents("$dir/observe.php", <<<'HOOK'
<?php
register_shutdown_function(static function () {
    foreach (get_included_files() as $file) {
        if (str_starts_with($file, getenv('COMMITKIN_TARGET_PATH'))) {
            file_put_contents(getenv('COMMITKIN_LOADED_FILE'), 'yes');
            break;
        }
    }
});
HOOK) !== false, 'Could not write the PHPUnit load observer');
    if ($selected === null) {
        echo "COMMITKIN_TEST_START\n";
    }
    $status = command(['php', '-d', "auto_prepend_file=$dir/observe.php", 'vendor/bin/phpunit', '--log-junit', "$dir/results.xml", ...$args], false);
    check(is_file("$dir/loaded") && is_file("$dir/results.xml"), 'PHPUnit must load the target package and produce a fresh JUnit report');
    $doc = new DOMDocument;
    check($doc->load("$dir/results.xml", LIBXML_NONET) && !$doc->doctype && in_array($doc->documentElement->tagName, ['testsuites', 'testsuite'], true), 'Invalid JUnit report');
    $skipped = $assertions = 0;
    $passed = $failures = $files = [];
    foreach ($doc->getElementsByTagName('testcase') as $case) {
        $class = $case->getAttribute('class') ?: $case->getAttribute('classname');
        $test = $case->getAttribute('name');
        $file = realpath($case->getAttribute('file'));
        check($class !== '' && $test !== '' && $file && is_file($file) && str_starts_with($file, getcwd() . '/') &&
            !str_starts_with($file, getcwd() . '/vendor/'), 'Missing downstream test identity');
        $relative = substr($file, strlen(getcwd()) + 1);
        $files[$relative] = true;
        if ($counts) {
            $number = $case->getAttribute('assertions');
            check(preg_match('/^[0-9]+$/D', $number) === 1, 'Missing PHPUnit assertion count');
            $assertions += (int) $number;
        }
        $problem = $case->getElementsByTagName('failure')->item(0) ?? $case->getElementsByTagName('error')->item(0);
        if ($problem) {
            check(!preg_match('/RiskyTest|IncompleteTest|SkippedTest|PHPUnit.*Warning/i', $problem->getAttribute('type')), 'Inconclusive PHPUnit testcase');
            $failures[] = "$class::$test " . trim($problem->textContent);
        } elseif (!$case->getElementsByTagName('skipped')->length && !$case->getElementsByTagName('warning')->length) {
            $passed[] = "$relative / $class::$test";
        } else {
            $skipped++;
        }
    }
    check(($status === 0 && $passed && !$failures) || (in_array($status, [1, 2], true) && $failures), 'No conclusive PHPUnit result');
    if ($selected !== null) {
        $actual = array_keys($files);
        sort($actual);
        sort($selected);
        check($actual === $selected, 'Missing or unexpected PHPUnit files');
    }
    return compact('passed', 'failures', 'assertions', 'skipped');
}

if (realpath($_SERVER['SCRIPT_FILENAME']) !== __FILE__) {
    return;
}

try {
    [, $mode, $file] = $argv;
    mkdir('/work', 0755, true);
    command(['tar', 'xf', '/inputs/source.tar', '--strip-components=1', '-C', '/work']);
    $path = realpath('/work/' . $file);
    check($path && str_starts_with($path, '/work/') && is_file($path), 'Missing selected Composer manifest or lockfile');
    chdir(dirname($path));
    putenv('COMPOSER_CACHE_DIR=/opt/commitkin/composer-cache');
    putenv('COMPOSER_ALLOW_SUPERUSER=1');
    putenv('COMPOSER_MAX_PARALLEL_HTTP=6');
    if ($mode === 'prepare') {
        composer('validate', '--no-check-publish', '--check-lock');
        composer('install', '--prefer-dist', '--download-only', '--no-progress');
        exit(0);
    }
    putenv('COMPOSER_DISABLE_NETWORK=1');
    if ($mode === 'build') {
        localSetup('COMMITKIN_BUILD_SETUP');
        ordinaryLibrary(metadata('composer.json'), $argv[3]);
        composer('archive', '--format=zip', '--dir=/output', '--file=change');
        exit(0);
    }
    check($mode === 'test', 'Unknown Composer adapter mode');
    composer('validate', '--no-check-publish', '--check-lock');
    exit(testApp($argv[3], ($argv[4] ?? '') === '--counts'));
} catch (Throwable $error) {
    // Prefix the trace like subprocess output so it cannot emit protocol markers.
    fwrite(STDERR, preg_replace('/^/m', '| ', (string) $error) . "\n");
    echo 'COMMITKIN_PHP_ERROR ', json_encode($error->getMessage(), JSON_INVALID_UTF8_SUBSTITUTE), "\n";
    exit(2);
}
