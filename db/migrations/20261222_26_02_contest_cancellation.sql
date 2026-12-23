SET @has_cancellation = (
    SELECT COUNT(*) FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'contests' AND COLUMN_NAME = 'cancelled_at'
);
SET @add_cancellation = IF(@has_cancellation = 0,
    'ALTER TABLE contests ADD COLUMN cancelled_at DATETIME(6) NULL AFTER end_time, ADD COLUMN cancellation_reason VARCHAR(500) NULL AFTER cancelled_at',
    'DO 0');
PREPARE add_cancellation_stmt FROM @add_cancellation;
EXECUTE add_cancellation_stmt;
DEALLOCATE PREPARE add_cancellation_stmt;
