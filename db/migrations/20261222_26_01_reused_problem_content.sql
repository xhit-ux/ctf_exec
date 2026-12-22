SET @has_content_locked = (
    SELECT COUNT(*) FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'problem_placements' AND COLUMN_NAME = 'content_locked'
);
SET @add_content_locked = IF(@has_content_locked = 0,
    'ALTER TABLE problem_placements ADD COLUMN content_locked BOOLEAN NOT NULL DEFAULT FALSE AFTER legacy_review_required',
    'DO 0');
PREPARE add_content_locked_stmt FROM @add_content_locked;
EXECUTE add_content_locked_stmt;
DEALLOCATE PREPARE add_content_locked_stmt;
