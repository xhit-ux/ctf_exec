CREATE TABLE IF NOT EXISTS team_membership_history (
    id CHAR(36) NOT NULL PRIMARY KEY,
    team_id CHAR(36) NOT NULL,
    user_id CHAR(36) NOT NULL,
    role_in_team VARCHAR(16) NOT NULL,
    started_at DATETIME(6) NOT NULL,
    ended_at DATETIME(6) NULL,
    joined_invite_digest BINARY(32) NULL,
    KEY idx_team_history_team (team_id, started_at),
    UNIQUE KEY uniq_team_history_join_invite (user_id, joined_invite_digest),
    CONSTRAINT fk_team_history_team FOREIGN KEY (team_id) REFERENCES teams(id) ON DELETE CASCADE
) ENGINE=InnoDB;

SET @has_current_invite_digest = EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'team_members' AND column_name = 'joined_invite_digest'
);
SET @backfill_team_history = CONCAT(
    'INSERT INTO team_membership_history (id, team_id, user_id, role_in_team, started_at, joined_invite_digest)
     SELECT UUID(), tm.team_id, tm.user_id, tm.role_in_team, tm.joined_at, ',
    IF(@has_current_invite_digest, 'tm.joined_invite_digest', 'NULL'),
    ' FROM team_members tm
      JOIN teams t ON t.id = tm.team_id AND t.dissolved_at IS NULL
      WHERE NOT EXISTS (
          SELECT 1 FROM team_membership_history h
          WHERE h.team_id = tm.team_id AND h.user_id = tm.user_id AND h.ended_at IS NULL
      )'
);
PREPARE backfill_team_history FROM @backfill_team_history;
EXECUTE backfill_team_history;
DEALLOCATE PREPARE backfill_team_history;

SET @drop_current_invite_digest = IF(
    @has_current_invite_digest,
    'ALTER TABLE team_members DROP COLUMN joined_invite_digest',
    'SELECT 1'
);
PREPARE drop_current_invite_digest FROM @drop_current_invite_digest;
EXECUTE drop_current_invite_digest;
DEALLOCATE PREPARE drop_current_invite_digest;
