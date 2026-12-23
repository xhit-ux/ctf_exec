ALTER TABLE contest_submission_requests MODIFY problem_version_id CHAR(36) NULL;

SET @contest_request_version_check = (
    SELECT COUNT(*) FROM information_schema.TABLE_CONSTRAINTS
    WHERE CONSTRAINT_SCHEMA=DATABASE() AND TABLE_NAME='contest_submission_requests'
        AND CONSTRAINT_NAME='chk_contest_request_version' AND CONSTRAINT_TYPE='CHECK'
);
SET @contest_request_version_sql = IF(@contest_request_version_check=0,
    'ALTER TABLE contest_submission_requests ADD CONSTRAINT chk_contest_request_version CHECK (decision = ''rejected'' OR problem_version_id IS NOT NULL)', 'DO 0');
PREPARE contest_request_version_statement FROM @contest_request_version_sql;
EXECUTE contest_request_version_statement;
DEALLOCATE PREPARE contest_request_version_statement;

CREATE TABLE IF NOT EXISTS contest_pending_submissions (
    id CHAR(36) NOT NULL PRIMARY KEY,
    contest_id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    request_key CHAR(36) NOT NULL,
    is_correct TINYINT(1) NOT NULL,
    problem_title VARCHAR(128) NOT NULL,
    contest_score INT NOT NULL,
    is_dynamic_score TINYINT(1) NOT NULL,
    initial_score INT NULL,
    min_score INT NULL,
    decay_constant INT NULL,
    instance_id CHAR(36) NULL,
    ip_address VARCHAR(45) NULL,
    processed_at DATETIME(6) NULL,
    completed_event_sequence BIGINT UNSIGNED NULL,
    UNIQUE KEY uniq_contest_pending_request (contest_id, user_id, request_key),
    KEY idx_contest_pending_processed (processed_at, id),
    CONSTRAINT fk_contest_pending_request FOREIGN KEY (contest_id, user_id, request_key)
        REFERENCES contest_submission_requests(contest_id, user_id, request_key) ON DELETE RESTRICT,
    CONSTRAINT chk_contest_pending_completed CHECK (
        (processed_at IS NULL AND completed_event_sequence IS NULL)
        OR (processed_at IS NOT NULL AND completed_event_sequence IS NOT NULL)
    )
) ENGINE=InnoDB;
