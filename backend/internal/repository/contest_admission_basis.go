package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ctf_exec/backend/internal/models"
)

func readContestAdmissionScopeTx(ctx context.Context, tx *sql.Tx, contestID, userID string) (*models.ContestParticipantScope, error) {
	var user, team sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT cp.user_id, cp.team_id FROM contest_roster_members roster
		JOIN contest_participants cp ON cp.id=roster.participant_id AND cp.contest_id=roster.contest_id
		JOIN users u ON u.id=roster.user_id AND u.is_active=1
		WHERE roster.contest_id=? AND roster.user_id=? AND cp.status='approved' FOR UPDATE`, contestID, userID).Scan(&user, &team)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	scope := &models.ContestParticipantScope{}
	if team.Valid {
		scope.TeamID = &team.String
	} else if user.Valid && user.String == userID {
		scope.UserID = &userID
	} else {
		return nil, nil
	}
	return scope, nil
}

func readContestAdmissionProblemTx(ctx context.Context, tx *sql.Tx, contestID, problemID string) (*models.ProblemSubmissionMeta, string, error) {
	meta := &models.ProblemSubmissionMeta{}
	var versionID string
	var flagType, flagRule, hash, pattern sql.NullString
	var snapshot []byte
	err := tx.QueryRowContext(ctx, `SELECT p.id, a.title_at_binding, v.platform_score_at_publication, p.status, p.deploy_mode,
		pf.flag_type, pf.flag_rule, pf.flag_hash, pf.flag_pattern, v.id, v.content_snapshot
		FROM contest_challenges cc JOIN contest_challenge_archive a
		ON a.contest_id=cc.contest_id AND a.problem_id=cc.challenge_id AND a.association_status='active'
		JOIN problems p ON p.id=cc.challenge_id
		JOIN problem_versions v ON v.problem_id=p.id AND v.id=a.problem_version_id
		JOIN problem_placements placement ON placement.problem_id=p.id AND placement.scope='contest'
			AND placement.contest_id=cc.contest_id AND placement.problem_version_id=v.id
		LEFT JOIN problem_flags pf ON pf.problem_id=p.id
		WHERE cc.contest_id=? AND cc.challenge_id=? FOR SHARE`, contestID, problemID).Scan(
		&meta.ID, &meta.Title, &meta.PlatformScore, &meta.Status, &meta.DeployMode,
		&flagType, &flagRule, &hash, &pattern, &versionID, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	meta.FlagType, meta.FlagRule = flagType.String, flagRule.String
	meta.FlagHash, meta.FlagPattern = strings.TrimSpace(hash.String), strings.TrimSpace(pattern.String)
	valid, err := applyContestProblemSnapshot(meta, snapshot)
	if err != nil || !valid {
		return nil, versionID, err
	}
	return meta, versionID, nil
}

func applyContestProblemSnapshot(meta *models.ProblemSubmissionMeta, data []byte) (bool, error) {
	if len(data) == 0 {
		return meta.FlagType != "" && meta.FlagRule != "", nil
	}
	var snapshot struct {
		DeployMode string `json:"deploy_mode"`
		Flag       *struct {
			Type    string `json:"type"`
			Rule    string `json:"rule"`
			Hash    string `json:"hash"`
			Pattern string `json:"pattern"`
		} `json:"flag"`
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return false, err
	}
	if snapshot.Flag == nil {
		return false, nil
	}
	meta.DeployMode = snapshot.DeployMode
	meta.FlagType, meta.FlagRule = snapshot.Flag.Type, snapshot.Flag.Rule
	meta.FlagHash, meta.FlagPattern = snapshot.Flag.Hash, snapshot.Flag.Pattern
	return meta.FlagType != "" && meta.FlagRule != "", nil
}

func contestPrerequisitesSatisfiedTx(ctx context.Context, tx *sql.Tx, contestID, userID, problemID, versionID string, teamID *string) (bool, error) {
	var satisfied bool
	err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (
		SELECT 1 FROM (
			SELECT CONVERT(pr.prerequisite_id USING utf8mb4) COLLATE utf8mb4_unicode_ci AS prerequisite_id
				FROM problem_prerequisites pr JOIN problem_versions v
				ON v.id=? AND v.problem_id=pr.problem_id
				WHERE pr.problem_id=? AND v.content_snapshot IS NULL
			UNION ALL
			SELECT CONVERT(saved.prerequisite_id USING utf8mb4) COLLATE utf8mb4_unicode_ci
				FROM problem_versions v CROSS JOIN JSON_TABLE(
				v.content_snapshot, '$.prerequisites[*]' COLUMNS(prerequisite_id CHAR(36) PATH '$')) saved
				WHERE v.id=? AND v.problem_id=?
		) pr WHERE NOT EXISTS (
			SELECT 1 FROM submissions s WHERE s.contest_id=?
			AND s.problem_id COLLATE utf8mb4_unicode_ci=pr.prerequisite_id AND s.is_correct=1
			AND (s.team_id=? OR (s.team_id IS NULL AND ? IS NULL AND s.user_id=?))
		))`, versionID, problemID, versionID, problemID, contestID, teamID, teamID, userID).Scan(&satisfied)
	return satisfied, err
}
