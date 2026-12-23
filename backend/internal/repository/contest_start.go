package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/google/uuid"
)

type contestSchedule struct {
	startsAt  *time.Time
	endsAt    *time.Time
	now       time.Time
	cancelled bool
}

func lockContestScheduleTx(ctx context.Context, tx *sql.Tx, contestID string) (*contestSchedule, error) {
	var startRaw, endRaw sql.NullTime
	schedule := &contestSchedule{}
	err := tx.QueryRowContext(ctx, `SELECT start_time, end_time, cancelled_at IS NOT NULL FROM contests WHERE id=? FOR UPDATE`,
		contestID).Scan(&startRaw, &endRaw, &schedule.cancelled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.New(apperr.ErrNotFound, "赛事不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取赛事赛程失败: %w", err)
	}
	for _, item := range []struct {
		raw    sql.NullTime
		target **time.Time
	}{{startRaw, &schedule.startsAt}, {endRaw, &schedule.endsAt}} {
		if item.raw.Valid {
			at := item.raw.Time.UTC()
			*item.target = &at
		}
	}
	schedule.now, err = contestPublicationClock(ctx, tx)
	return schedule, err
}

func (r *ContestRepository) latestContestRound(ctx context.Context, contestID string) (*ContestRound, error) {
	var round ContestRound
	var startsAt, endsAt string
	err := r.db.QueryRowContext(ctx, `SELECT id, contest_id, round_number, schedule_version,
		DATE_FORMAT(starts_at, '%Y-%m-%d %H:%i:%s.%f'), DATE_FORMAT(ends_at, '%Y-%m-%d %H:%i:%s.%f'),
		submission_grace_seconds, site_config_version FROM contest_rounds WHERE contest_id=?
		ORDER BY round_number DESC LIMIT 1`, contestID).Scan(&round.ID, &round.ContestID, &round.RoundNumber,
		&round.ScheduleVersion, &startsAt, &endsAt, &round.SubmissionGraceSeconds, &round.SiteConfigVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取赛事轮次失败: %w", err)
	}
	round.StartsAt, err = parseDatabaseUTC(startsAt)
	if err != nil {
		return nil, err
	}
	round.EndsAt, err = parseDatabaseUTC(endsAt)
	return &round, err
}

// EnsureContestRound 在首次正式访问时补建已开赛轮次，已有轮次不锁全局配置。
func (r *ContestRepository) EnsureContestRound(ctx context.Context, contestID string) (*ContestRound, error) {
	round, err := r.latestContestRound(ctx, contestID)
	if err != nil || round != nil {
		return round, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := NewSiteConfigRepository(r.db).GetContestRulesForUpdate(tx); err != nil {
		return nil, err
	}
	round, err = r.EnsureContestRoundTx(ctx, tx, contestID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return round, nil
}

// EnsureContestRoundTx 由已按配置、赛事顺序加锁的事务调用，供开赛资料记录共用。
func (r *ContestRepository) EnsureContestRoundTx(ctx context.Context, tx *sql.Tx, contestID string) (*ContestRound, error) {
	schedule, err := lockContestScheduleTx(ctx, tx, contestID)
	if err != nil {
		return nil, err
	}
	var roundID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM contest_rounds WHERE contest_id=?
		ORDER BY round_number DESC LIMIT 1 FOR UPDATE`, contestID).Scan(&roundID)
	if err == nil {
		check, err := r.LockContestRoundTx(ctx, tx, contestID, roundID)
		if err != nil {
			return nil, err
		}
		return &check.Round, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if schedule.cancelled || schedule.startsAt == nil || schedule.endsAt == nil || schedule.now.Before(*schedule.startsAt) {
		return nil, nil
	}
	rules, err := NewSiteConfigRepository(r.db).GetContestRulesAtTx(ctx, tx, *schedule.startsAt)
	if err != nil {
		return nil, err
	}
	if rules.SubmissionGraceSeconds < 0 || rules.SubmissionGraceSeconds > 60 || rules.ConfigVersion < 1 {
		return nil, errors.New("开赛时站点规则无效")
	}
	if !schedule.now.Before(schedule.endsAt.Add(time.Duration(rules.SubmissionGraceSeconds) * time.Second)) {
		return nil, nil
	}
	round, err := r.CreateContestRoundTx(ctx, tx, ContestRound{
		ID: uuid.NewString(), ContestID: contestID, ScheduleVersion: 1,
		StartsAt: *schedule.startsAt, EndsAt: *schedule.endsAt,
		SubmissionGraceSeconds: uint8(rules.SubmissionGraceSeconds), SiteConfigVersion: uint64(rules.ConfigVersion),
	})
	if err != nil {
		return nil, err
	}
	return round, r.recordRoundStartTx(ctx, tx, round)
}

func (r *ContestRepository) recordRoundStartTx(ctx context.Context, tx *sql.Tx, round *ContestRound) error {
	data, err := json.Marshal(map[string]any{"round_id": round.ID, "schedule_version": round.ScheduleVersion})
	if err != nil {
		return err
	}
	_, err = r.AppendContestEventTx(ctx, tx, ContestEvent{
		ContestID: round.ContestID, EventKey: "round-start:" + round.ID, RoundID: &round.ID,
		EventType: "round_started", Visibility: "public", EventAt: round.StartsAt, Data: data,
	})
	return err
}

func (r *ContestRepository) updateContestRoundEndTx(ctx context.Context, tx *sql.Tx, round *ContestRound, endsAt, at time.Time, operatorID string) error {
	if sameDatabaseInstant(round.EndsAt, endsAt) {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE contest_rounds SET ends_at=?, schedule_version=schedule_version+1 WHERE id=?`,
		endsAt.UTC().Format(contestPublicationTimeLayout), round.ID); err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{
		"previous_end_time": round.EndsAt, "end_time": endsAt,
		"schedule_version": round.ScheduleVersion + 1, "operator_id": operatorID,
	})
	if err != nil {
		return err
	}
	_, err = r.AppendContestEventTx(ctx, tx, ContestEvent{
		ContestID: round.ContestID, EventKey: fmt.Sprintf("round-schedule:%s:%d", round.ID, round.ScheduleVersion+1),
		RoundID: &round.ID, EventType: "schedule_changed", Visibility: "public", EventAt: at, Data: data,
	})
	return err
}
