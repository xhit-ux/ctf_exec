package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ctf_exec/backend/internal/models"
)

const practiceSolved = `EXISTS (
	SELECT 1 FROM submissions s
	WHERE s.problem_id = p.id AND s.user_id = ? AND s.is_correct = 1 AND s.contest_id IS NULL
)`

const practiceLocked = `EXISTS (
	SELECT 1 FROM problem_prerequisites pr
	WHERE pr.problem_id = p.id AND NOT EXISTS (
		SELECT 1 FROM submissions s
		WHERE s.problem_id = pr.prerequisite_id AND s.user_id = ? AND s.is_correct = 1 AND s.contest_id IS NULL
	)
)`

const practiceProblemPlacement = `NOT EXISTS (
	SELECT 1 FROM problem_placements placement WHERE placement.problem_id=p.id AND placement.scope='contest'
)`

// ListPublicProblems 读取公开题目摘要及当前用户在练习范围内的进度。
func (r *ProblemRepository) ListPublicProblems(ctx context.Context, query models.ProblemListQuery) (models.ProblemListPage, error) {
	page := models.ProblemListPage{
		Items:    []models.ProblemSummary{},
		Page:     max(1, query.Page),
		PageSize: min(100, max(1, query.PageSize)),
	}
	where := []string{"p.status = 'ready'", "p.source_problem_id IS NULL", practiceProblemPlacement}
	var filterArgs []any
	for _, filter := range []struct{ expression, value string }{
		{"p.category = ?", query.Category},
		{"p.difficulty = ?", query.Difficulty},
		{"p.type = ?", query.Type},
		{"EXISTS (SELECT 1 FROM problem_tags pt WHERE pt.problem_id = p.id AND pt.tag = ?)", query.Tag},
	} {
		if filter.value != "" {
			where = append(where, filter.expression)
			filterArgs = append(filterArgs, filter.value)
		}
	}
	if query.Keyword != "" {
		where = append(where, `(LOCATE(?, p.title) > 0 OR LOCATE(?, p.description) > 0
			OR EXISTS (SELECT 1 FROM problem_tags pt WHERE pt.problem_id = p.id AND LOCATE(?, pt.tag) > 0))`)
		filterArgs = append(filterArgs, query.Keyword, query.Keyword, query.Keyword)
	}
	var selectArgs []any
	solved, locked := "FALSE", "FALSE"
	if query.UserID != "" {
		solved, locked = practiceSolved, practiceLocked
		selectArgs = append(selectArgs, query.UserID, query.UserID)
	}
	for _, filter := range []struct {
		expression string
		value      *bool
	}{{practiceSolved, query.Solved}, {practiceLocked, query.Locked}} {
		if filter.value != nil {
			where = append(where, filter.expression+" = ?")
			filterArgs = append(filterArgs, query.UserID, *filter.value)
		}
	}
	source := " FROM problems p WHERE " + strings.Join(where, " AND ")

	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*)"+source, filterArgs...).Scan(&page.Total); err != nil {
		return page, err
	}
	page.TotalPages = (page.Total + page.PageSize - 1) / page.PageSize
	page.Page = min(page.Page, max(1, page.TotalPages))
	if page.Total == 0 {
		return page, tx.Commit()
	}

	sort := "p.updated_at DESC, p.id ASC"
	switch query.Sort {
	case "score":
		sort = "p.platform_score DESC, " + sort
	case "solves":
		sort = "solves_count DESC, " + sort
	}
	listSQL := `
		SELECT p.id, p.title, p.category, p.difficulty, p.type, p.platform_score,
		       COALESCE((SELECT JSON_ARRAYAGG(pt.tag) FROM problem_tags pt WHERE pt.problem_id = p.id), JSON_ARRAY()),
		       ` + solved + ` AS is_solved, ` + locked + ` AS is_locked,
		       (SELECT COUNT(DISTINCT s.user_id) FROM submissions s
		        WHERE s.problem_id = p.id AND s.is_correct = 1 AND s.contest_id IS NULL) AS solves_count` +
		source + " ORDER BY " + sort + " LIMIT ? OFFSET ?"
	args := append(selectArgs, filterArgs...)
	args = append(args, page.PageSize, (page.Page-1)*page.PageSize)
	rows, err := tx.QueryContext(ctx, listSQL, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var item models.ProblemSummary
		var tags []byte
		if err := rows.Scan(&item.ID, &item.Title, &item.Category, &item.Difficulty, &item.Type, &item.PlatformScore,
			&tags, &item.IsSolved, &item.IsLocked, &item.SolvesCount); err != nil {
			return page, err
		}
		if err := json.Unmarshal(tags, &item.Tags); err != nil {
			return page, fmt.Errorf("读取题目标签失败: %w", err)
		}
		slices.Sort(item.Tags)
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if err := rows.Close(); err != nil {
		return page, err
	}
	return page, tx.Commit()
}
