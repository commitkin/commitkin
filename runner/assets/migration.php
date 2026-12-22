<?php
declare(strict_types=1);

require __DIR__ . '/composer_suite.php';

function installLocked(string $name): array {
    putenv('COMPOSER_ALLOW_SUPERUSER=1');
    putenv('COMPOSER_MAX_PARALLEL_HTTP=6');
    composer('validate', '--no-check-publish', '--check-lock');
    composer('install', '--prefer-dist', '--no-progress', '--no-autoloader');
    composer('check-platform-reqs');

    $installed = [];
    foreach (metadata('vendor/composer/installed.json')->packages as $package) {
        $installed[$package->name] = $package;
    }
    $files = [];
    foreach (lockedPackages(metadata('composer.lock')) as $entry) {
        $package = $installed[$entry->name] ?? null;
        check($package && $package->version === $entry->version && $package->dist == $entry->dist
            && $package->{'installation-source'} === 'dist', 'Installed package differs from lock: ' . $entry->name);
        $path = realpath("vendor/$entry->name");
        check($path && $path === getcwd() . "/vendor/$entry->name", 'Unexpected Composer install path');
        $files[$entry->name] = installedFiles($path);
        check($files[$entry->name] !== [], 'Empty Composer package');
    }
    check(count($files) === count($installed), 'Unexpected Composer packages');
    ksort($files);
    $target = $installed[$name];
    ordinaryLibrary($target, $name);
    $version = shell_exec('composer --no-plugins --no-scripts --no-ansi --version 2>/dev/null');
    check(preg_match('/^Composer version (\S+)/', (string) $version, $matches) === 1, 'Missing Composer version');
    check(file_put_contents('vendor/.commitkin-target', $name) !== false, 'Could not record target');
    return [
        'php' => PHP_VERSION, 'composer' => $matches[1],
        'version' => ltrim($target->version, 'v'), 'integrity' => $target->dist->reference,
        'entry' => "vendor/$name", 'files' => hash('sha256', json_encode($files, JSON_THROW_ON_ERROR)),
    ];
}

$mode = $argv[1];
if ($mode === 'install') {
    $result = installLocked($argv[2]);
} else {
    $name = file_get_contents('vendor/.commitkin-target');
    $selected = array_slice($argv, 2);
    $result = runPhpunit(realpath("vendor/$name"), ['--do-not-cache-result', ...$selected], true, $selected);
    if ($mode === 'probe') {
        check(!$result['failures'] && !$result['skipped'], 'Protected PHPUnit probe did not fully pass');
    }
}
echo json_encode($result, JSON_THROW_ON_ERROR), "\n";
