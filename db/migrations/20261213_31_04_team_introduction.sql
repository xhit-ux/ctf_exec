SET @add_team_introduction = IF(
    EXISTS (SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE() AND table_name = 'teams' AND column_name = 'introduction'),
    'SELECT 1',
    'ALTER TABLE teams ADD COLUMN introduction TEXT NOT NULL DEFAULT (''oh!flag!!''),
     ADD COLUMN introduction_revision INT UNSIGNED NOT NULL DEFAULT 1,
     ADD COLUMN leader_introduction_edit_date DATE NULL'
);
PREPARE add_team_introduction FROM @add_team_introduction;
EXECUTE add_team_introduction;
DEALLOCATE PREPARE add_team_introduction;
