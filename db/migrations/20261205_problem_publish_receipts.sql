CREATE TABLE IF NOT EXISTS problem_publish_receipts (
    draft_problem_id     CHAR(36) NOT NULL PRIMARY KEY,
    published_problem_id CHAR(36) NOT NULL,
    FOREIGN KEY fk_problem_publish_receipts_target (published_problem_id)
        REFERENCES problems(id) ON DELETE CASCADE
) ENGINE=InnoDB;
