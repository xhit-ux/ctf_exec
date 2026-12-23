ALTER TABLE problem_placements
    DROP CHECK chk_placement_scope,
    ADD CONSTRAINT chk_placement_scope CHECK (
        (scope = 'platform' AND contest_id IS NULL
            AND platform_status_before_contest IS NULL
            AND platform_score_before_contest IS NULL
            AND platform_version_before_contest IS NULL)
        OR (scope = 'contest' AND contest_id IS NOT NULL AND (
            (platform_status_before_contest IS NULL
                AND platform_score_before_contest IS NULL
                AND platform_version_before_contest IS NULL)
            OR (platform_status_before_contest IS NOT NULL
                AND platform_score_before_contest IS NOT NULL
                AND platform_version_before_contest IS NOT NULL)
        ))
    );
