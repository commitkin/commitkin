<?php
declare(strict_types=1);

use Monolog\Handler\TestHandler;
use Monolog\Logger;

final class Monitor {
    public static function recordWarning(): array {
        $handler = new TestHandler(Logger::WARNING);
        $logger = new Logger('checkout', [$handler]);
        $logger->warning('Payment pending');

        return [
            'logged' => $handler->hasWarningRecords(),
            'alert' => $handler->getLevel() === Logger::WARNING,
        ];
    }
}
