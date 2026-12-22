SET @contest_request_clock_constraint = (
    SELECT COUNT(*) FROM information_schema.TABLE_CONSTRAINTS
    WHERE CONSTRAINT_SCHEMA = DATABASE() AND TABLE_NAME = 'contest_submission_requests'
        AND CONSTRAINT_NAME = 'chk_contest_request_times' AND CONSTRAINT_TYPE = 'CHECK'
);
SET @contest_request_clock_sql = IF(@contest_request_clock_constraint > 0,
    'ALTER TABLE contest_submission_requests DROP CHECK chk_contest_request_times', 'DO 0');
PREPARE contest_request_clock_statement FROM @contest_request_clock_sql;
EXECUTE contest_request_clock_statement;
DEALLOCATE PREPARE contest_request_clock_statement;
