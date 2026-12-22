<?php
declare(strict_types=1);

require_once __DIR__ . '/Monitor.php';

final class MonitorTest extends PHPUnit\Framework\TestCase {
    public function testWarningIsLogged(): void {
        self::assertTrue(recordWarning()['logged']);
    }
}
