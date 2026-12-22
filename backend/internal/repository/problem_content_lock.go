package repository

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/ctf_exec/backend/internal/apperr"
)

const problemContentLockQuery = `SELECT p.source_problem_id, COALESCE(placement.content_locked, FALSE)
	FROM problems p LEFT JOIN problem_placements placement ON placement.problem_id=p.id WHERE p.id=?`

func checkProblemContentLocked(queryRow func(string, ...any) *sql.Row, problemID, lock string) error {
	var sourceID sql.NullString
	var locked bool
	if err := queryRow(problemContentLockQuery+lock, strings.TrimSpace(problemID)).Scan(&sourceID, &locked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "题目不存在")
		}
		return err
	}
	if sourceID.Valid && !locked {
		var unused sql.NullString
		if err := queryRow(problemContentLockQuery+lock, sourceID.String).Scan(&unused, &locked); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if locked {
		return apperr.New(apperr.ErrConflict, "复用赛题的内容和平台分值已锁定")
	}
	return nil
}

func (r *ProblemRepository) RequireEditableProblemContent(problemID string) error {
	return checkProblemContentLocked(r.db.QueryRow, problemID, "")
}

func (r *ProblemRepository) beginProblemContentEdit(problemID string) (*sql.Tx, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	if err := checkProblemContentLocked(tx.QueryRow, problemID, " FOR UPDATE"); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}
