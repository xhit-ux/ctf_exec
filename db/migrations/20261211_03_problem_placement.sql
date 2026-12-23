CREATE TABLE IF NOT EXISTS problem_versions (
    id CHAR(36) NOT NULL PRIMARY KEY,
    problem_id CHAR(36) NOT NULL,
    revision INT NOT NULL,
    title_at_publication VARCHAR(128) NOT NULL,
    platform_score_at_publication INT NOT NULL,
    problem_status_at_publication VARCHAR(16) NOT NULL,
    content_state VARCHAR(16) NOT NULL DEFAULT 'reference',
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    UNIQUE KEY uniq_problem_version_revision (problem_id, revision),
    UNIQUE KEY uniq_problem_version_identity (problem_id, id),
    CONSTRAINT chk_problem_version_revision CHECK (revision > 0),
    CONSTRAINT chk_problem_version_content_state CHECK (content_state IN ('reference', 'preserved'))
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS problem_placements (
    problem_id CHAR(36) NOT NULL PRIMARY KEY,
    problem_version_id CHAR(36) NOT NULL,
    scope VARCHAR(16) NOT NULL DEFAULT 'platform',
    contest_id CHAR(36) NULL,
    platform_status_before_contest VARCHAR(16) NULL,
    platform_score_before_contest INT NULL,
    platform_version_before_contest CHAR(36) NULL,
    revision BIGINT NOT NULL DEFAULT 1,
    legacy_review_required TINYINT(1) NOT NULL DEFAULT 0,
    updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
    CONSTRAINT fk_placement_problem FOREIGN KEY (problem_id) REFERENCES problems(id) ON DELETE CASCADE,
    CONSTRAINT fk_placement_version FOREIGN KEY (problem_id, problem_version_id)
        REFERENCES problem_versions(problem_id, id),
    CONSTRAINT fk_placement_platform_version FOREIGN KEY (problem_id, platform_version_before_contest)
        REFERENCES problem_versions(problem_id, id),
    CONSTRAINT fk_placement_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE RESTRICT,
    CONSTRAINT chk_placement_revision CHECK (revision > 0),
    CONSTRAINT chk_placement_scope CHECK (
        (scope = 'platform' AND contest_id IS NULL AND platform_version_before_contest IS NULL)
        OR (scope = 'contest' AND contest_id IS NOT NULL AND platform_version_before_contest IS NOT NULL)
    )
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS contest_challenge_archive (
    id CHAR(36) NOT NULL PRIMARY KEY,
    contest_id CHAR(36) NOT NULL,
    problem_id CHAR(36) NOT NULL,
    problem_version_id CHAR(36) NULL,
    title_at_binding VARCHAR(128) NULL,
    sort_order INT NOT NULL,
    source_type VARCHAR(16) NOT NULL DEFAULT 'legacy',
    association_status VARCHAR(16) NOT NULL DEFAULT 'legacy',
    public_at DATETIME(6) NULL,
    review_required TINYINT(1) NOT NULL DEFAULT 1,
    captured_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    active_problem_id CHAR(36) GENERATED ALWAYS AS (
        IF(association_status = 'active', problem_id, NULL)
    ) STORED,
    legacy_problem_id CHAR(36) GENERATED ALWAYS AS (
        IF(source_type = 'legacy', problem_id, NULL)
    ) STORED,
    UNIQUE KEY uniq_active_contest_problem (active_problem_id),
    UNIQUE KEY uniq_legacy_contest_problem (contest_id, legacy_problem_id),
    KEY idx_archive_contest (contest_id, sort_order, id),
    CONSTRAINT chk_archive_source CHECK (source_type IN ('legacy', 'original', 'platform')),
    CONSTRAINT chk_archive_status CHECK (association_status IN ('legacy', 'active', 'removed', 'settled')),
    CONSTRAINT chk_archive_review CHECK (review_required IN (0, 1)),
    CONSTRAINT chk_archive_active_version CHECK (
        association_status <> 'active' OR (problem_version_id IS NOT NULL AND title_at_binding IS NOT NULL)
    ),
    CONSTRAINT fk_archive_version FOREIGN KEY (problem_id, problem_version_id)
        REFERENCES problem_versions(problem_id, id),
    CONSTRAINT fk_archive_contest FOREIGN KEY (contest_id) REFERENCES contests(id) ON DELETE CASCADE
) ENGINE=InnoDB;

INSERT INTO problem_versions (
    id, problem_id, revision, title_at_publication, platform_score_at_publication,
    problem_status_at_publication, content_state, created_at
)
SELECT UUID(), p.id, 1, p.title, p.platform_score, p.status, 'reference', p.updated_at
FROM problems p
WHERE p.status IN ('ready', 'hidden') AND p.source_problem_id IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM problem_versions v WHERE v.problem_id = p.id
  );

INSERT INTO problem_placements (
    problem_id, problem_version_id, scope, revision, legacy_review_required
)
SELECT p.id, v.id, 'platform', 1,
       EXISTS (SELECT 1 FROM contest_challenges cc WHERE cc.challenge_id = p.id)
FROM problems p
JOIN problem_versions v ON v.problem_id = p.id AND v.revision = 1
WHERE p.status IN ('ready', 'hidden') AND p.source_problem_id IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM problem_placements placement WHERE placement.problem_id = p.id
  );

INSERT INTO contest_challenge_archive (id, contest_id, problem_id, sort_order)
SELECT UUID(), cc.contest_id, cc.challenge_id, cc.sort_order
FROM contest_challenges cc
WHERE NOT EXISTS (
    SELECT 1 FROM contest_challenge_archive archive
    WHERE archive.contest_id = cc.contest_id
      AND archive.problem_id = cc.challenge_id
      AND archive.source_type = 'legacy'
);
