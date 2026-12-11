CREATE TABLE IF NOT EXISTS site_settings (
    config_key VARCHAR(64) PRIMARY KEY,
    config_value TEXT NOT NULL,
    updated_by CHAR(36),
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE SET NULL
) ENGINE=InnoDB;

INSERT INTO site_settings (config_key, config_value)
VALUES ('site_name', 'CTF Exec 内网测试'),
       ('registration_enabled', 'true'),
       ('email_verification_required', 'false');
