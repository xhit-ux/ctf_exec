CREATE TABLE IF NOT EXISTS contest_enrollment_policy (
    contest_id CHAR(36) NOT NULL PRIMARY KEY,
    review_required BOOLEAN NOT NULL DEFAULT FALSE,
    max_entries INT UNSIGNED NOT NULL DEFAULT 0,
    CONSTRAINT fk_enrollment_policy_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS contest_invitations (
    id CHAR(36) NOT NULL PRIMARY KEY,
    contest_id CHAR(36) NOT NULL,
    code_digest BINARY(32) NOT NULL,
    uses_remaining INT UNSIGNED NOT NULL,
    expires_at DATETIME NOT NULL,
    revoked_at DATETIME NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uniq_contest_invitation_code (contest_id, code_digest),
    CONSTRAINT fk_contest_invitation_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE CASCADE
) ENGINE=InnoDB;
