CREATE TABLE IF NOT EXISTS email_change_notices (
    id        CHAR(36)     NOT NULL PRIMARY KEY,
    recipient VARCHAR(255) NOT NULL,
    retry_at  DATETIME(6)  NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    KEY idx_email_change_notices_retry_at (retry_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
