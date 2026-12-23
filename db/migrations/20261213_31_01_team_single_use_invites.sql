ALTER TABLE teams MODIFY invite_code VARCHAR(32) NULL;

UPDATE teams SET invite_code = NULL WHERE dissolved_at IS NOT NULL AND invite_code IS NOT NULL;

SET @add_invite_member_joined = IF(
    EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE() AND table_name = 'teams' AND column_name = 'invite_member_joined'),
    'SELECT 1',
    'ALTER TABLE teams ADD COLUMN invite_member_joined BOOLEAN NOT NULL DEFAULT FALSE'
);
PREPARE add_invite_member_joined FROM @add_invite_member_joined;
EXECUTE add_invite_member_joined;
DEALLOCATE PREPARE add_invite_member_joined;

SET @add_joined_invite_digest = IF(
    EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE() AND table_name = 'team_members' AND column_name = 'joined_invite_digest'),
    'SELECT 1',
    'ALTER TABLE team_members ADD COLUMN joined_invite_digest BINARY(32) NULL'
);
PREPARE add_joined_invite_digest FROM @add_joined_invite_digest;
EXECUTE add_joined_invite_digest;
DEALLOCATE PREPARE add_joined_invite_digest;
