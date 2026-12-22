<?php
declare(strict_types=1);

require_once __DIR__ . '/Monitor.php';

final class CommitkinProbeTest extends PHPUnit\Framework\TestCase {
    public function testWarningDelivery(): void {
        $data = json_encode(recordWarning(), JSON_THROW_ON_ERROR);
        self::assertNotFalse(file_put_contents('/tmp/observations.json', $data));
    }
}
