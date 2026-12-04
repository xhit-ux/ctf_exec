ALTER TABLE contest_challenges
    DROP CHECK chk_dynamic_params,
    ADD CONSTRAINT chk_dynamic_params CHECK (
        (is_dynamic_score = 0)
        OR (
            is_dynamic_score = 1
            AND initial_score  IS NOT NULL AND initial_score  > 0
            AND min_score      IS NOT NULL AND min_score      >= 0
            AND decay_constant IS NOT NULL AND decay_constant > 0
            AND min_score < initial_score
        )
    );
