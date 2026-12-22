<?php
declare(strict_types=1);

final class CommitkinProbeTest extends PHPUnit\Framework\TestCase {
    public function testWarningDelivery(): void {
        $data = json_encode(Monitor::recordWarning(), JSON_THROW_ON_ERROR);
        self::assertNotFalse(file_put_contents('/tmp/observations.json', $data));
    }
}
