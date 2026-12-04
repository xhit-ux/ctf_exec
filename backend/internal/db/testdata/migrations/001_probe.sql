CREATE TABLE IF NOT EXISTS integration_migration_probe (
    id INT NOT NULL PRIMARY KEY,
    applied_count INT NOT NULL DEFAULT 0
) ENGINE=InnoDB;
INSERT INTO integration_migration_probe (id, applied_count) VALUES (1, 1)
ON DUPLICATE KEY UPDATE applied_count = applied_count + 1;
