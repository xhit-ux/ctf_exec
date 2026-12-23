SET @has_content_snapshot = (
    SELECT COUNT(*) FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'problem_versions' AND COLUMN_NAME = 'content_snapshot'
);
SET @add_content_snapshot = IF(@has_content_snapshot = 0,
    'ALTER TABLE problem_versions ADD COLUMN content_snapshot JSON NULL AFTER content_state',
    'DO 0');
PREPARE add_content_snapshot_stmt FROM @add_content_snapshot;
EXECUTE add_content_snapshot_stmt;
DEALLOCATE PREPARE add_content_snapshot_stmt;
