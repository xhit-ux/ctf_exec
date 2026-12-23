CREATE TABLE IF NOT EXISTS site_settings (
    config_key VARCHAR(64) PRIMARY KEY,
    config_value TEXT NOT NULL,
    updated_by CHAR(36),
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE SET NULL
) ENGINE=InnoDB;

INSERT IGNORE INTO site_settings (config_key, config_value) VALUES
    ('site_config_version', '1'),
    ('contest_submission_grace_seconds', '30'),
    ('team_creation_min_platform_score', '1000');
