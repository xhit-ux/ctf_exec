CREATE TABLE IF NOT EXISTS contest_rule_history (
    config_version BIGINT NOT NULL PRIMARY KEY,
    effective_at DATETIME(6) NULL COMMENT 'UTC，首次启用历史记录时的基准配置无起始时间',
    submission_grace_seconds TINYINT UNSIGNED NOT NULL,
    team_creation_min_platform_score INT NOT NULL,
    KEY idx_contest_rules_effective (effective_at, config_version),
    CHECK (config_version > 0),
    CHECK (submission_grace_seconds <= 60),
    CHECK (team_creation_min_platform_score >= 0)
) ENGINE=InnoDB;

INSERT INTO contest_rule_history (config_version, submission_grace_seconds, team_creation_min_platform_score)
SELECT v.config_value, g.config_value, s.config_value
FROM site_settings v
JOIN site_settings g ON g.config_key='contest_submission_grace_seconds'
JOIN site_settings s ON s.config_key='team_creation_min_platform_score'
WHERE v.config_key='site_config_version' AND NOT EXISTS (SELECT 1 FROM contest_rule_history);
