CREATE TABLE IF NOT EXISTS contest_rounds (
    id CHAR(36) NOT NULL PRIMARY KEY,
    contest_id CHAR(36) NOT NULL,
    round_number INT UNSIGNED NOT NULL,
    schedule_version BIGINT UNSIGNED NOT NULL,
    starts_at DATETIME(6) NOT NULL,
    ends_at DATETIME(6) NOT NULL,
    submission_grace_seconds TINYINT UNSIGNED NOT NULL,
    site_config_version BIGINT UNSIGNED NOT NULL,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE KEY uniq_contest_round_id (contest_id, id),
    UNIQUE KEY uniq_contest_round_number (contest_id, round_number),
    CONSTRAINT chk_contest_round_grace CHECK (submission_grace_seconds <= 60),
    CONSTRAINT chk_contest_round_window CHECK (ends_at > starts_at),
    CONSTRAINT fk_contest_round_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE RESTRICT
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS contest_events (
    contest_id CHAR(36) NOT NULL,
    event_sequence BIGINT UNSIGNED NOT NULL,
    event_key VARCHAR(128) NOT NULL,
    round_id CHAR(36) NULL,
    event_type VARCHAR(48) NOT NULL,
    visibility VARCHAR(16) NOT NULL DEFAULT 'internal',
    event_at DATETIME(6) NOT NULL,
    recorded_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    event_data JSON NOT NULL,
    payload_digest BINARY(32) NOT NULL,
    state_checksum CHAR(64) NULL,
    snapshot_id CHAR(36) NULL,
    PRIMARY KEY (contest_id, event_sequence),
    UNIQUE KEY uniq_contest_event_key (contest_id, event_key),
    UNIQUE KEY uniq_contest_event_round_sequence (contest_id, round_id, event_sequence),
    KEY idx_contest_event_round (round_id, event_sequence),
    CONSTRAINT chk_contest_event_visibility CHECK (visibility IN ('internal', 'public', 'participant')),
    CONSTRAINT fk_contest_event_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE RESTRICT,
    CONSTRAINT fk_contest_event_round FOREIGN KEY (contest_id, round_id)
        REFERENCES contest_rounds(contest_id, id) ON DELETE RESTRICT
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS contest_submission_requests (
    contest_id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    request_key CHAR(36) NOT NULL,
    round_id CHAR(36) NOT NULL,
    team_id CHAR(36) NULL,
    problem_id CHAR(36) NOT NULL,
    problem_version_id CHAR(36) NOT NULL,
    content_digest BINARY(32) NOT NULL,
    received_at DATETIME(6) NOT NULL,
    checked_at DATETIME(6) NOT NULL,
    decision VARCHAR(16) NOT NULL,
    reason VARCHAR(64) NULL,
    accepted_event_sequence BIGINT UNSIGNED NULL,
    pending_task_id CHAR(36) NULL,
    submission_id CHAR(36) NULL,
    PRIMARY KEY (contest_id, user_id, request_key),
    KEY idx_contest_request_round (round_id, checked_at),
    UNIQUE KEY uniq_contest_request_submission (submission_id),
    UNIQUE KEY uniq_contest_request_task (pending_task_id),
    CONSTRAINT chk_contest_request_times CHECK (received_at <= checked_at),
    CONSTRAINT chk_contest_request_decision CHECK (
        (decision = 'accepted' AND accepted_event_sequence IS NOT NULL
            AND pending_task_id IS NOT NULL AND submission_id IS NOT NULL AND reason IS NULL)
        OR (decision = 'rejected' AND accepted_event_sequence IS NULL AND reason IS NOT NULL AND reason <> ''
            AND pending_task_id IS NULL AND submission_id IS NULL)
    ),
    CONSTRAINT fk_contest_request_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE RESTRICT,
    CONSTRAINT fk_contest_request_round FOREIGN KEY (contest_id, round_id)
        REFERENCES contest_rounds(contest_id, id) ON DELETE RESTRICT,
    CONSTRAINT fk_contest_request_event FOREIGN KEY (contest_id, round_id, accepted_event_sequence)
        REFERENCES contest_events(contest_id, round_id, event_sequence) ON DELETE RESTRICT
) ENGINE=InnoDB;
