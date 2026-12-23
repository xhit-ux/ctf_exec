SET @add_last_dissolved_leader = IF(
    EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE() AND table_name = 'teams' AND column_name = 'last_dissolved_leader_id'),
    'SELECT 1',
    'ALTER TABLE teams ADD COLUMN last_dissolved_leader_id CHAR(36) NULL'
);
PREPARE add_last_dissolved_leader FROM @add_last_dissolved_leader;
EXECUTE add_last_dissolved_leader;
DEALLOCATE PREPARE add_last_dissolved_leader;

UPDATE teams
SET last_dissolved_leader_id = leader_id
WHERE dissolved_at IS NOT NULL AND last_dissolved_leader_id IS NULL AND leader_id IS NOT NULL;

UPDATE team_creation_eligibility e
SET first_membership_status = 'used'
WHERE first_membership_status <> 'used'
  AND EXISTS (SELECT 1 FROM teams t WHERE t.creator_id = e.user_id OR t.last_dissolved_leader_id = e.user_id);
