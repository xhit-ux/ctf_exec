SET @has_public_at = (
    SELECT COUNT(*) FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'contest_challenges' AND COLUMN_NAME = 'public_at'
);
SET @add_public_at = IF(@has_public_at = 0,
    'ALTER TABLE contest_challenges ADD COLUMN public_at DATETIME(6) NULL AFTER challenge_id',
    'DO 0');
PREPARE add_public_at_stmt FROM @add_public_at;
EXECUTE add_public_at_stmt;
DEALLOCATE PREPARE add_public_at_stmt;
