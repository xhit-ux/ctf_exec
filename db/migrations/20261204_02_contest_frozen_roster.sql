-- 在目标数据库备份完成后，由管理员在启动新版后端前执行。
-- 如遇到同一用户多支队伍或多份赛事报名，先核对历史记录，再重试本迁移。
CREATE TABLE IF NOT EXISTS contest_roster_members (
    contest_id     CHAR(36) NOT NULL,
    user_id        CHAR(36) NOT NULL,
    participant_id CHAR(36) NOT NULL,

    PRIMARY KEY (contest_id, user_id),
    CONSTRAINT fk_roster_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE CASCADE,
    CONSTRAINT fk_roster_participant FOREIGN KEY (participant_id) REFERENCES contest_participants(id) ON DELETE CASCADE
) ENGINE=InnoDB;

-- 已开始的赛事使用开赛前成员和已有赛内提交作为历史依据。
-- 如果一名用户对应多个参赛主体，主键会拒绝整个回填语句，由管理员核对原始报名记录。
INSERT INTO contest_roster_members (contest_id, user_id, participant_id)
SELECT candidate.contest_id, candidate.user_id, candidate.participant_id
FROM (
    SELECT cp.contest_id, cp.user_id, cp.id AS participant_id
    FROM contest_participants cp
    WHERE cp.user_id IS NOT NULL AND cp.status IN ('pending', 'approved')

    UNION

    SELECT cp.contest_id, tm.user_id, cp.id AS participant_id
    FROM contest_participants cp
    JOIN contests c ON c.id = cp.contest_id
    JOIN team_members tm ON tm.team_id = cp.team_id
    WHERE cp.status IN ('pending', 'approved')
      AND (c.start_time IS NULL OR c.start_time > CURRENT_TIMESTAMP OR tm.joined_at <= c.start_time)

    UNION

    SELECT cp.contest_id, s.user_id, cp.id AS participant_id
    FROM contest_participants cp
    JOIN submissions s ON s.contest_id = cp.contest_id AND s.team_id = cp.team_id
    WHERE s.user_id IS NOT NULL AND cp.status IN ('pending', 'approved')
) candidate
WHERE NOT EXISTS (
    SELECT 1 FROM contest_roster_members current_roster
    WHERE current_roster.contest_id = candidate.contest_id
      AND current_roster.user_id = candidate.user_id
      AND current_roster.participant_id = candidate.participant_id
);

SET @add_team_archive = IF(
    EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE() AND table_name = 'teams' AND column_name = 'dissolved_at'),
    'SELECT 1',
    'ALTER TABLE teams DROP INDEX uniq_teams_name, ADD COLUMN dissolved_at DATETIME NULL, ADD COLUMN active_name VARCHAR(100) GENERATED ALWAYS AS (IF(dissolved_at IS NULL, name, NULL)) STORED, ADD UNIQUE KEY uniq_teams_name (active_name)'
);
PREPARE add_team_archive FROM @add_team_archive;
EXECUTE add_team_archive;
DEALLOCATE PREPARE add_team_archive;

SET @add_membership_constraint = IF(
    EXISTS (SELECT 1 FROM information_schema.statistics
            WHERE table_schema = DATABASE() AND table_name = 'team_members' AND index_name = 'uniq_team_member_user'),
    'SELECT 1',
    'ALTER TABLE team_members ADD UNIQUE KEY uniq_team_member_user (user_id)'
);
PREPARE add_membership_constraint FROM @add_membership_constraint;
EXECUTE add_membership_constraint;
DEALLOCATE PREPARE add_membership_constraint;
