package repository

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

type ContestAdmissionInput struct {
	ContestID     string
	UserID        string
	RoundID       string
	RequestID     string
	ProblemID     string
	ContentDigest [32]byte
	ReceivedAt    time.Time
	IPAddress     string
}

func contestRequestExistsTx(ctx context.Context, tx *sql.Tx, input ContestAdmissionInput) (bool, error) {
	var roundID, problemID string
	var digest []byte
	err := tx.QueryRowContext(ctx, `SELECT round_id, problem_id, content_digest FROM contest_submission_requests
		WHERE contest_id=? AND user_id=? AND request_key=? FOR UPDATE`, input.ContestID, input.UserID, input.RequestID).Scan(&roundID, &problemID, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if roundID != input.RoundID || problemID != input.ProblemID || !bytes.Equal(digest, input.ContentDigest[:]) {
		return false, apperr.New(apperr.ErrConflict, "请求编号已用于其他轮次或答案")
	}
	return true, nil
}

func (r *SubmissionRepository) AdmitContestSubmission(ctx context.Context, input ContestAdmissionInput,
	evaluate func(*models.ProblemSubmissionMeta, *models.ContestParticipantScope) (bool, error)) (*models.ContestSubmissionReceipt, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	contests := NewContestRepository(r.db)
	check, err := contests.LockContestRoundTx(ctx, tx, input.ContestID, input.RoundID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperr.New(apperr.ErrBadRequest, "赛事轮次无效")
		}
		return nil, err
	}
	if err := contests.recordContestRoundBoundariesTx(ctx, tx, *check); err != nil {
		return nil, err
	}
	exists, err := contestRequestExistsTx(ctx, tx, input)
	if err != nil {
		return nil, err
	}
	var admissionError error
	if !exists {
		if err := r.recordContestAdmissionTx(ctx, tx, *check, input, evaluate); err != nil {
			if !isContestAdmissionRejection(err) {
				return nil, err
			}
			admissionError = err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	receipt, err := r.GetContestSubmissionReceipt(ctx, input.ContestID, input.UserID, input.RequestID)
	if err != nil {
		return nil, err
	}
	return receipt, admissionError
}

func isContestAdmissionRejection(err error) bool {
	return errors.Is(err, apperr.ErrBadRequest) || errors.Is(err, apperr.ErrForbidden) || errors.Is(err, apperr.ErrTooManyRequests)
}

func (r *SubmissionRepository) recordContestAdmissionTx(ctx context.Context, tx *sql.Tx, check ContestRoundCheck, input ContestAdmissionInput,
	evaluate func(*models.ProblemSubmissionMeta, *models.ContestParticipantScope) (bool, error)) error {
	request := ContestSubmissionRequest{
		ContestID: input.ContestID, UserID: input.UserID, RoundID: input.RoundID,
		RequestKey: input.RequestID, ProblemID: input.ProblemID, ContentDigest: input.ContentDigest,
		ReceivedAt: input.ReceivedAt, CheckedAt: check.CheckedAt, Decision: "rejected",
	}
	reason := "赛事未开始或已停止受理新的提交"
	request.Reason = &reason
	if check.Cancelled {
		reason = "赛事已取消，不能受理新的提交"
		return r.recordOutsideContestWindowTx(ctx, tx, check, request)
	}
	limit := check.Round.EndsAt.Add(time.Duration(check.Round.SubmissionGraceSeconds) * time.Second)
	if check.CheckedAt.Before(check.Round.StartsAt) || !check.CheckedAt.Before(limit) {
		return r.recordOutsideContestWindowTx(ctx, tx, check, request)
	}
	meta, scope, rejection, err := contestAdmissionBasisTx(ctx, tx, input)
	if err != nil {
		return err
	}
	if scope != nil {
		request.TeamID = scope.TeamID
	}
	if meta != nil {
		request.ProblemVersionID = rejection.versionID
	}
	if rejection.reason != "" {
		request.Reason = &rejection.reason
		_, err := NewContestRepository(r.db).RecordContestSubmissionRequestTx(ctx, tx, check, request)
		return err
	}
	correct, err := evaluate(meta, scope)
	if err != nil {
		if isContestAdmissionRejection(err) {
			reason := err.Error()
			request.Reason = &reason
			if _, saveErr := NewContestRepository(r.db).RecordContestSubmissionRequestTx(ctx, tx, check, request); saveErr != nil {
				return saveErr
			}
		}
		return err
	}
	return r.persistAcceptedContestSubmissionTx(ctx, tx, check, request, meta.Title, correct, input.IPAddress)
}

func (r *SubmissionRepository) recordOutsideContestWindowTx(ctx context.Context, tx *sql.Tx, check ContestRoundCheck, request ContestSubmissionRequest) error {
	scope, err := readContestAdmissionScopeTx(ctx, tx, request.ContestID, request.UserID)
	if err != nil {
		return err
	}
	if scope != nil {
		request.TeamID = scope.TeamID
	}
	_, versionID, err := readContestAdmissionProblemTx(ctx, tx, request.ContestID, request.ProblemID)
	if err != nil {
		return err
	}
	request.ProblemVersionID = versionID
	_, err = NewContestRepository(r.db).RecordContestSubmissionRequestTx(ctx, tx, check, request)
	return err
}

type contestAdmissionRejection struct {
	versionID string
	reason    string
}

func contestAdmissionBasisTx(ctx context.Context, tx *sql.Tx, input ContestAdmissionInput) (*models.ProblemSubmissionMeta, *models.ContestParticipantScope, contestAdmissionRejection, error) {
	scope, err := readContestAdmissionScopeTx(ctx, tx, input.ContestID, input.UserID)
	if err != nil || scope == nil {
		return nil, nil, contestAdmissionRejection{reason: "当前用户不具备本场赛事参赛资格"}, err
	}
	meta, versionID, err := readContestAdmissionProblemTx(ctx, tx, input.ContestID, input.ProblemID)
	if err != nil || meta == nil || meta.Status != "ready" {
		return meta, scope, contestAdmissionRejection{versionID: versionID, reason: "题目不在当前赛事开放范围内"}, err
	}
	if meta.FlagType == "dynamic" {
		return meta, scope, contestAdmissionRejection{versionID: versionID, reason: "未找到本轮赛事范围内的有效实例依据"}, nil
	}
	satisfied, err := contestPrerequisitesSatisfiedTx(ctx, tx, input.ContestID, input.UserID, input.ProblemID, versionID, scope.TeamID)
	if err != nil || !satisfied {
		return meta, scope, contestAdmissionRejection{versionID: versionID, reason: "前置题目尚未全部解出"}, err
	}
	return meta, scope, contestAdmissionRejection{versionID: versionID}, nil
}

func (r *SubmissionRepository) persistAcceptedContestSubmissionTx(ctx context.Context, tx *sql.Tx, check ContestRoundCheck,
	request ContestSubmissionRequest, title string, correct bool, ip string) error {
	contests := NewContestRepository(r.db)
	submissionID, taskID := uuid.NewString(), uuid.NewString()
	data, err := json.Marshal(map[string]string{"request_id": request.RequestKey, "submission_id": submissionID, "user_id": request.UserID, "problem_id": request.ProblemID})
	if err != nil {
		return err
	}
	sequence, err := contests.AppendContestEventTx(ctx, tx, ContestEvent{
		ContestID: request.ContestID, EventKey: "submission-accepted:" + submissionID, RoundID: &request.RoundID,
		EventType: "submission_accepted", Visibility: "participant", EventAt: check.CheckedAt, Data: data,
	})
	if err != nil {
		return err
	}
	request.Decision, request.Reason = "accepted", nil
	request.AcceptedEventSequence, request.PendingTaskID, request.SubmissionID = &sequence, &taskID, &submissionID
	if _, err := contests.RecordContestSubmissionRequestTx(ctx, tx, check, request); err != nil {
		return err
	}
	cfg, err := readContestChallengeScoringConfig(request.ContestID, request.ProblemID,
		tx.QueryRowContext(ctx, contestChallengeScoringQuery+" FOR SHARE", request.ContestID, request.ProblemID))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO contest_pending_submissions
		(id,contest_id,user_id,request_key,is_correct,problem_title,ip_address,
		contest_score,is_dynamic_score,initial_score,min_score,decay_constant) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		taskID, request.ContestID, request.UserID, request.RequestKey, correct, title, normalizeIPAddress(ip),
		cfg.ContestScore, cfg.IsDynamicScore, cfg.InitialScore, cfg.MinScore, cfg.DecayConstant)
	return err
}
