<?php
declare(strict_types=1);

final class MonitorTest extends PHPUnit\Framework\TestCase {
    public function testWarningIsLogged(): void {
        self::assertTrue(Monitor::recordWarning()['logged']);
    }
}
