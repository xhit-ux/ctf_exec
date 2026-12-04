package repository

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

// SubmissionRepository 提交记录数据访问层
type SubmissionRepository struct {
	db *sql.DB
}

// NewSubmissionRepository 创建提交记录仓库实例
func NewSubmissionRepository(db *sql.DB) *SubmissionRepository {
	return &SubmissionRepository{db: db}
}

// CreateSubmission 创建提交记录
func (r *SubmissionRepository) CreateSubmission(userID string, req *models.CreateSubmissionRequest, platformScore int) (*models.Submission, error) {
	submissionID := uuid.New().String()
	now := time.Now()
	exec := r.db.Exec
	var tx *sql.Tx
	awarded := 0
	if req.IsCorrect && req.ContestID == nil {
		var err error
		tx, err = r.db.Begin()
		if err != nil {
			return nil, fmt.Errorf("开启练习授分事务失败: %w", err)
		}
		defer tx.Rollback()

		// 更新用户行会串行化同一用户的练习授分，重复解题时撤销这次更新。
		result, err := tx.Exec(`
			UPDATE users SET score = score + ?, solved_count = solved_count + 1, updated_at = NOW()
			WHERE id = ? AND is_active = 1
		`, platformScore, userID)
		if err != nil {
			return nil, fmt.Errorf("更新练习积分失败: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if affected != 1 {
			return nil, apperr.New(apperr.ErrForbidden, "当前用户无法提交")
		}

		var solved bool
		if err := tx.QueryRow(`
			SELECT EXISTS(SELECT 1 FROM submissions
				WHERE user_id = ? AND problem_id = ? AND contest_id IS NULL AND is_correct = 1)
		`, userID, req.ProblemID).Scan(&solved); err != nil {
			return nil, fmt.Errorf("查询练习解题记录失败: %w", err)
		}
		if solved {
			return nil, apperr.New(apperr.ErrConflict, "你已经解决过这个题目了")
		}
		exec = tx.Exec
		awarded = platformScore
	}

	query := `
		INSERT INTO submissions (id, user_id, team_id, problem_id, contest_id, flag, is_correct, score_awarded, ip_address, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`

	_, err := exec(query, submissionID, userID, req.TeamID, req.ProblemID, req.ContestID, req.Flag, req.IsCorrect, awarded, normalizeIPAddress(req.IPAddress), now)
	if err != nil {
		return nil, fmt.Errorf("创建提交记录失败: %w", err)
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("保存练习授分失败: %w", err)
		}
	}

	uid := userID
	return &models.Submission{
		ID:           submissionID,
		UserID:       &uid,
		TeamID:       req.TeamID,
		ContestID:    req.ContestID,
		ProblemID:    req.ProblemID,
		Flag:         req.Flag,
		IsCorrect:    req.IsCorrect,
		ScoreAwarded: awarded,
		IPAddress:    normalizeIPAddress(req.IPAddress),
		CreatedAt:    now,
	}, nil
}

// GetSubmissionsByUserID 获取用户的提交记录
func (r *SubmissionRepository) GetSubmissionsByUserID(userID string) ([]*models.Submission, error) {
	var submissions []*models.Submission
	query := `
		SELECT s.id, s.user_id, s.team_id, s.problem_id, s.contest_id, s.flag, s.is_correct, s.score_awarded,
		       s.ip_address, s.created_at, p.title
		FROM submissions s
		LEFT JOIN problems p ON s.problem_id = p.id
		WHERE s.user_id = ?
		ORDER BY s.created_at DESC
	`

	rows, err := r.db.Query(query, userID)
	if err != nil {
		return nil, fmt.Errorf("查询提交记录失败: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		s := &models.Submission{}
		var userIDVal sql.NullString
		var teamID sql.NullString
		var problemIDVal sql.NullString
		var contestID sql.NullString
		var ipAddress sql.NullString
		var problemTitle sql.NullString
		err := rows.Scan(&s.ID, &userIDVal, &teamID, &problemIDVal, &contestID, &s.Flag, &s.IsCorrect, &s.ScoreAwarded,
			&ipAddress, &s.CreatedAt, &problemTitle)
		if err != nil {
			return nil, fmt.Errorf("扫描提交记录失败: %w", err)
		}
		if userIDVal.Valid {
			v := userIDVal.String
			s.UserID = &v
		}
		if teamID.Valid {
			v := teamID.String
			s.TeamID = &v
		}
		if contestID.Valid {
			v := contestID.String
			s.ContestID = &v
		}
		if ipAddress.Valid {
			s.IPAddress = ipAddress.String
		}
		if problemIDVal.Valid {
			s.ProblemID = problemIDVal.String
		}
		if problemTitle.Valid {
			s.ProblemTitle = problemTitle.String
		}
		submissions = append(submissions, s)
	}

	return submissions, nil
}

// HasCorrectSubmissionInContest 校验用户在赛事中是否已正确解过该题。
func (r *SubmissionRepository) HasCorrectSubmissionInContest(userID, contestID string, problemID string) (bool, error) {
	var cnt int
	err := r.db.QueryRow(`
		SELECT COUNT(1)
		FROM submissions
		WHERE user_id = ? AND contest_id = ? AND problem_id = ? AND is_correct = 1
	`, userID, contestID, problemID).Scan(&cnt)
	if err != nil {
		return false, fmt.Errorf("查询赛事解题记录失败: %w", err)
	}

	return cnt > 0, nil
}
