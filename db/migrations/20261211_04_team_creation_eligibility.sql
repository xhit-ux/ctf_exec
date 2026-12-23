SET @add_team_creator = IF(
    EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE() AND table_name = 'teams' AND column_name = 'creator_id'),
    'SELECT 1',
    'ALTER TABLE teams ADD COLUMN creator_id CHAR(36) NULL'
);
PREPARE add_team_creator FROM @add_team_creator;
EXECUTE add_team_creator;
DEALLOCATE PREPARE add_team_creator;

CREATE TABLE IF NOT EXISTS team_creation_eligibility (
    user_id CHAR(36) NOT NULL PRIMARY KEY,
    first_membership_status VARCHAR(16) NOT NULL,
    first_membership_kind VARCHAR(16) NULL,
    created_count TINYINT UNSIGNED NOT NULL DEFAULT 0,
    created_count_verified TINYINT(1) NOT NULL DEFAULT 0,
    first_membership_at DATETIME(6) NULL,
    CONSTRAINT chk_team_first_membership_status CHECK (first_membership_status IN ('available', 'used', 'review_required')),
    CONSTRAINT chk_team_first_membership_kind CHECK (first_membership_kind IS NULL OR first_membership_kind IN ('create', 'join')),
    CONSTRAINT chk_team_created_count CHECK (created_count <= 3),
    CONSTRAINT fk_team_creation_eligibility_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

INSERT IGNORE INTO team_creation_eligibility (user_id, first_membership_status)
SELECT id, 'review_required' FROM users;

UPDATE team_creation_eligibility e
SET first_membership_status = 'used'
WHERE e.first_membership_status = 'review_required'
  AND (EXISTS (SELECT 1 FROM team_members tm WHERE tm.user_id = e.user_id)
       OR EXISTS (SELECT 1 FROM contest_roster_members roster
                  JOIN contest_participants cp ON cp.id = roster.participant_id
                  WHERE roster.user_id = e.user_id AND cp.team_id IS NOT NULL));
