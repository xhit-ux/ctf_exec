package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type ContestRound struct {
	ID                     string
	ContestID              string
	RoundNumber            uint32
	ScheduleVersion        uint64
	StartsAt               time.Time
	EndsAt                 time.Time
	SubmissionGraceSeconds uint8
	SiteConfigVersion      uint64
}

type ContestRoundCheck struct {
	Round     ContestRound
	CheckedAt time.Time
	Cancelled bool
}

type ContestEvent struct {
	ContestID     string
	EventKey      string
	RoundID       *string
	EventType     string
	Visibility    string
	EventAt       time.Time
	Data          []byte
	StateChecksum *string
	SnapshotID    *string
}

type ContestSubmissionRequest struct {
	ContestID             string
	UserID                string
	RequestKey            string
	RoundID               string
	TeamID                *string
	ProblemID             string
	ProblemVersionID      string
	ContentDigest         [32]byte
	ReceivedAt            time.Time
	CheckedAt             time.Time
	Decision              string
	Reason                *string
	AcceptedEventSequence *uint64
	PendingTaskID         *string
	SubmissionID          *string
}

// CreateContestRoundTx 由开赛事务在站点配置行之后调用。
func (r *ContestRepository) CreateContestRoundTx(ctx context.Context, tx *sql.Tx, round ContestRound) (*ContestRound, error) {
	if round.ID == "" || round.ContestID == "" || round.ScheduleVersion == 0 || round.SiteConfigVersion == 0 ||
		round.SubmissionGraceSeconds > 60 || !round.EndsAt.After(round.StartsAt) {
		return nil, errors.New("赛事轮次参数无效")
	}
	if err := lockContestForRound(ctx, tx, round.ContestID); err != nil {
		return nil, err
	}
	existing, err := loadContestRoundForUpdate(ctx, tx, round.ContestID, round.ID)
	if err == nil {
		if !existing.matchesSchedule(round) {
			return nil, errors.New("轮次标识已用于其他赛程")
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("查询赛事轮次失败: %w", err)
	}
	var lastRound uint32
	err = tx.QueryRowContext(ctx, `SELECT round_number FROM contest_rounds WHERE contest_id = ?
		ORDER BY round_number DESC LIMIT 1 FOR UPDATE`, round.ContestID).Scan(&lastRound)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("查询最新赛事轮次失败: %w", err)
	}
	round.RoundNumber = lastRound + 1
	if round.RoundNumber == 0 {
		return nil, errors.New("赛事轮次编号已达到上限")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO contest_rounds
		(id, contest_id, round_number, schedule_version, starts_at, ends_at, submission_grace_seconds, site_config_version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, round.ID, round.ContestID, round.RoundNumber,
		round.ScheduleVersion, round.StartsAt.UTC().Format("2006-01-02 15:04:05.999999"),
		round.EndsAt.UTC().Format("2006-01-02 15:04:05.999999"),
		round.SubmissionGraceSeconds, round.SiteConfigVersion)
	if err != nil {
		return nil, fmt.Errorf("创建赛事轮次失败: %w", err)
	}
	return &round, nil
}

func (round ContestRound) matchesSchedule(other ContestRound) bool {
	return round.ScheduleVersion == other.ScheduleVersion && round.SubmissionGraceSeconds == other.SubmissionGraceSeconds &&
		round.SiteConfigVersion == other.SiteConfigVersion && sameDatabaseInstant(round.StartsAt, other.StartsAt) &&
		sameDatabaseInstant(round.EndsAt, other.EndsAt)
}

func loadContestRoundForUpdate(ctx context.Context, tx *sql.Tx, contestID, roundID string) (*ContestRound, error) {
	var round ContestRound
	var startsAt, endsAt string
	err := tx.QueryRowContext(ctx, `SELECT id, contest_id, round_number, schedule_version,
		DATE_FORMAT(starts_at, '%Y-%m-%d %H:%i:%s.%f'), DATE_FORMAT(ends_at, '%Y-%m-%d %H:%i:%s.%f'),
		submission_grace_seconds, site_config_version FROM contest_rounds WHERE id = ? AND contest_id = ? FOR UPDATE`,
		roundID, contestID).Scan(&round.ID, &round.ContestID, &round.RoundNumber, &round.ScheduleVersion,
		&startsAt, &endsAt, &round.SubmissionGraceSeconds, &round.SiteConfigVersion)
	if err != nil {
		return nil, err
	}
	round.StartsAt, err = parseDatabaseUTC(startsAt)
	if err != nil {
		return nil, err
	}
	round.EndsAt, err = parseDatabaseUTC(endsAt)
	return &round, err
}

// LockContestRoundTx 在赛事行之后锁轮次，再读取数据库时间。
func (r *ContestRepository) LockContestRoundTx(ctx context.Context, tx *sql.Tx, contestID, roundID string) (*ContestRoundCheck, error) {
	cancelled, err := lockContestStatusForRound(ctx, tx, contestID)
	if err != nil {
		return nil, err
	}
	round, err := loadContestRoundForUpdate(ctx, tx, contestID, roundID)
	if err != nil {
		return nil, fmt.Errorf("锁定赛事轮次失败: %w", err)
	}
	var checkedAtRaw string
	if err := tx.QueryRowContext(ctx, `SELECT DATE_FORMAT(UTC_TIMESTAMP(6), '%Y-%m-%d %H:%i:%s.%f')`).Scan(&checkedAtRaw); err != nil {
		return nil, fmt.Errorf("读取数据库受理检查时间失败: %w", err)
	}
	checkedAt, err := parseDatabaseUTC(checkedAtRaw)
	if err != nil {
		return nil, err
	}
	return &ContestRoundCheck{Round: *round, CheckedAt: checkedAt, Cancelled: cancelled}, nil
}

func lockContestForRound(ctx context.Context, tx *sql.Tx, contestID string) error {
	_, err := lockContestStatusForRound(ctx, tx, contestID)
	return err
}

func lockContestStatusForRound(ctx context.Context, tx *sql.Tx, contestID string) (bool, error) {
	var cancelled bool
	if err := tx.QueryRowContext(ctx, `SELECT cancelled_at IS NOT NULL FROM contests WHERE id=? FOR UPDATE`, contestID).Scan(&cancelled); err != nil {
		return false, fmt.Errorf("锁定赛事失败: %w", err)
	}
	return cancelled, nil
}

func sameDatabaseInstant(a, b time.Time) bool {
	return a.UTC().Truncate(time.Microsecond).Equal(b.UTC().Truncate(time.Microsecond))
}

func parseDatabaseUTC(value string) (time.Time, error) {
	parsed, err := time.Parse("2006-01-02 15:04:05.999999", value)
	if err != nil {
		return time.Time{}, fmt.Errorf("解析数据库 UTC 时间失败: %w", err)
	}
	return parsed, nil
}

func (event ContestEvent) validate() error {
	if event.ContestID == "" || event.EventKey == "" || event.EventType == "" || event.EventAt.IsZero() || len(event.Data) == 0 {
		return errors.New("赛事事件参数无效")
	}
	if event.Visibility != "internal" && event.Visibility != "public" && event.Visibility != "participant" {
		return errors.New("赛事事件可见范围无效")
	}
	return nil
}

func eventString(value *string) sql.NullString {
	if value == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *value, Valid: true}
}

func existingContestEvent(ctx context.Context, tx *sql.Tx, event ContestEvent, digest [32]byte) (uint64, error) {
	var existingSequence uint64
	var existingType, existingVisibility string
	var existingRound sql.NullString
	var existingDigest []byte
	var existingAtRaw string
	var existingChecksum, existingSnapshot sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT event_sequence, round_id, event_type, visibility, payload_digest,
		DATE_FORMAT(event_at, '%Y-%m-%d %H:%i:%s.%f'), state_checksum, snapshot_id
		FROM contest_events WHERE contest_id = ? AND event_key = ? FOR UPDATE`, event.ContestID, event.EventKey).Scan(
		&existingSequence, &existingRound, &existingType, &existingVisibility, &existingDigest, &existingAtRaw,
		&existingChecksum, &existingSnapshot)
	if err != nil {
		return 0, fmt.Errorf("查询赛事事件失败: %w", err)
	}
	existingAt, err := parseDatabaseUTC(existingAtRaw)
	if err != nil {
		return 0, err
	}
	if existingType != event.EventType || existingVisibility != event.Visibility ||
		existingRound != eventString(event.RoundID) ||
		existingChecksum.Valid != (event.StateChecksum != nil) ||
		existingSnapshot.Valid != (event.SnapshotID != nil) ||
		!bytes.Equal(existingDigest, digest[:]) ||
		!sameDatabaseInstant(existingAt, event.EventAt) {
		return 0, errors.New("赛事事件标识已用于其他内容")
	}
	if existingChecksum != eventString(event.StateChecksum) || existingSnapshot != eventString(event.SnapshotID) {
		return 0, errors.New("赛事事件标识已用于其他快照")
	}
	return existingSequence, nil
}

// AppendContestEventTx 与引发事件的业务更新使用同一事务。
func (r *ContestRepository) AppendContestEventTx(ctx context.Context, tx *sql.Tx, event ContestEvent) (uint64, error) {
	if err := event.validate(); err != nil {
		return 0, err
	}
	if err := lockContestForRound(ctx, tx, event.ContestID); err != nil {
		return 0, err
	}
	digest := sha256.Sum256(event.Data)
	existing, err := existingContestEvent(ctx, tx, event, digest)
	if !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	var lastSequence uint64
	err = tx.QueryRowContext(ctx, `SELECT event_sequence FROM contest_events WHERE contest_id = ?
		ORDER BY event_sequence DESC LIMIT 1 FOR UPDATE`, event.ContestID).Scan(&lastSequence)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("查询赛事事件序号失败: %w", err)
	}
	sequence := lastSequence + 1
	if sequence == 0 {
		return 0, errors.New("赛事事件序号已达到上限")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO contest_events
		(contest_id, event_sequence, event_key, round_id, event_type, visibility, event_at, event_data,
		 payload_digest, state_checksum, snapshot_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		event.ContestID, sequence, event.EventKey, event.RoundID, event.EventType, event.Visibility,
		event.EventAt.UTC().Format("2006-01-02 15:04:05.999999"), event.Data, digest[:], event.StateChecksum, event.SnapshotID)
	if err != nil {
		return 0, fmt.Errorf("保存赛事事件失败: %w", err)
	}
	return sequence, nil
}

func existingContestRequest(ctx context.Context, tx *sql.Tx, request ContestSubmissionRequest) (*ContestSubmissionRequest, error) {
	var previous ContestSubmissionRequest
	var previousVersionID sql.NullString
	var previousDigest []byte
	var receivedAtRaw, checkedAtRaw string
	err := tx.QueryRowContext(ctx, `SELECT round_id, team_id, problem_id, problem_version_id, content_digest,
		DATE_FORMAT(received_at, '%Y-%m-%d %H:%i:%s.%f'),
		DATE_FORMAT(checked_at, '%Y-%m-%d %H:%i:%s.%f'),
		decision, reason, accepted_event_sequence, pending_task_id, submission_id
		FROM contest_submission_requests WHERE contest_id = ? AND user_id = ? AND request_key = ? FOR UPDATE`,
		request.ContestID, request.UserID, request.RequestKey).Scan(&previous.RoundID, &previous.TeamID,
		&previous.ProblemID, &previousVersionID, &previousDigest, &receivedAtRaw,
		&checkedAtRaw, &previous.Decision, &previous.Reason, &previous.AcceptedEventSequence,
		&previous.PendingTaskID, &previous.SubmissionID)
	if err == nil {
		previous.ProblemVersionID = previousVersionID.String
		previous.ReceivedAt, err = parseDatabaseUTC(receivedAtRaw)
		if err != nil {
			return nil, err
		}
		previous.CheckedAt, err = parseDatabaseUTC(checkedAtRaw)
		if err != nil {
			return nil, err
		}
		if previous.RoundID != request.RoundID || previous.ProblemID != request.ProblemID ||
			(previous.TeamID == nil) != (request.TeamID == nil) ||
			previous.ProblemVersionID != request.ProblemVersionID || !bytes.Equal(previousDigest, request.ContentDigest[:]) {
			return nil, errors.New("请求标识已用于其他轮次或答案")
		}
		if previous.TeamID != nil && *previous.TeamID != *request.TeamID {
			return nil, errors.New("请求标识已用于其他参赛战队")
		}
		previous.ContestID, previous.UserID, previous.RequestKey = request.ContestID, request.UserID, request.RequestKey
		copy(previous.ContentDigest[:], previousDigest)
		return &previous, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("查询提交请求失败: %w", err)
	}
	return nil, nil
}

func (request ContestSubmissionRequest) validateDecision(round ContestRound) error {
	if request.Decision == "accepted" {
		return request.validateAcceptedDecision(round)
	}
	if request.Decision != "rejected" || request.Reason == nil || *request.Reason == "" ||
		request.AcceptedEventSequence != nil || request.PendingTaskID != nil || request.SubmissionID != nil {
		return errors.New("请求拒绝记录参数无效")
	}
	return nil
}

func (request ContestSubmissionRequest) validateAcceptedDecision(round ContestRound) error {
	limit := round.EndsAt.Add(time.Duration(round.SubmissionGraceSeconds) * time.Second)
	if request.ProblemVersionID == "" || request.CheckedAt.Before(round.StartsAt) || !request.CheckedAt.Before(limit) ||
		request.AcceptedEventSequence == nil || request.PendingTaskID == nil || request.SubmissionID == nil || request.Reason != nil {
		return errors.New("请求不符合本轮受理窗口或缺少待判依据")
	}
	return nil
}

// RecordContestSubmissionRequestTx 保存首次受理检查及可查询的拒绝记录。
func (r *ContestRepository) RecordContestSubmissionRequestTx(ctx context.Context, tx *sql.Tx,
	check ContestRoundCheck, request ContestSubmissionRequest) (*ContestSubmissionRequest, error) {
	if check.Round.ID != request.RoundID || check.Round.ContestID != request.ContestID ||
		!sameDatabaseInstant(check.CheckedAt, request.CheckedAt) || request.UserID == "" || request.RequestKey == "" ||
		request.ProblemID == "" || request.ReceivedAt.IsZero() {
		return nil, errors.New("提交请求与轮次检查不一致")
	}
	previous, err := existingContestRequest(ctx, tx, request)
	if err != nil || previous != nil {
		return previous, err
	}
	if check.Cancelled && request.Decision == "accepted" {
		return nil, errors.New("赛事已取消，不能受理新的提交")
	}
	if err := request.validateDecision(check.Round); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO contest_submission_requests
		(contest_id, user_id, request_key, round_id, team_id, problem_id, problem_version_id,
		 content_digest, received_at, checked_at, decision, reason, accepted_event_sequence,
		 pending_task_id, submission_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		request.ContestID, request.UserID, request.RequestKey, request.RoundID, request.TeamID,
		request.ProblemID, nullIfEmpty(request.ProblemVersionID), request.ContentDigest[:],
		request.ReceivedAt.UTC().Format("2006-01-02 15:04:05.999999"),
		request.CheckedAt.UTC().Format("2006-01-02 15:04:05.999999"), request.Decision,
		request.Reason, request.AcceptedEventSequence,
		request.PendingTaskID, request.SubmissionID)
	if err != nil {
		return nil, fmt.Errorf("保存提交请求失败: %w", err)
	}
	return &request, nil
}
