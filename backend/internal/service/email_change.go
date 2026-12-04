package service

import (
	"context"
	"fmt"
	"log"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/redis/go-redis/v9"
)

var emailChangeCodePattern = regexp.MustCompile(`^[0-9]{6}$`)

func (s *AuthServiceImpl) emailChangeUser(userID, rawEmail string) (*models.User, string, error) {
	email := normalizeEmail(rawEmail)
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 {
		return nil, "", apperr.New(apperr.ErrBadRequest, "请输入有效的新邮箱")
	}
	user, err := s.userRepo.GetUserByID(userID)
	if err != nil {
		return nil, "", err
	}
	if !user.IsActive {
		return nil, "", apperr.New(apperr.ErrForbidden, "当前账号无法更换邮箱")
	}
	if strings.EqualFold(user.Email, email) {
		return nil, "", apperr.New(apperr.ErrBadRequest, "新邮箱需要与当前邮箱不同")
	}
	return user, email, nil
}

func emailChangeKey(userID string) string {
	return "auth:email_change:" + userID
}

func (s *AuthServiceImpl) emailChangeHash(user *models.User, sessionID, email, code string) string {
	target := strings.Join([]string{user.ID, sessionID, user.Email, user.PasswordHash, email}, "\x00")
	return s.hashScopedEmailCode("email_change", target, code)
}

func (s *AuthServiceImpl) SendEmailChangeCode(ctx context.Context, userID, sessionID, clientIP string, req *models.SendEmailChangeCodeRequest) error {
	if strings.TrimSpace(s.emailCfg.ResendAPIKey) == "" || strings.TrimSpace(s.emailCfg.ResendFromEmail) == "" {
		return apperr.New(apperr.ErrForbidden, "当前站点暂未开放邮箱更换")
	}
	if sessionID == "" || req.CurrentPassword == "" || len(req.CurrentPassword) > 72 {
		return apperr.New(apperr.ErrBadRequest, "请输入当前密码")
	}
	user, email, err := s.emailChangeUser(userID, req.Email)
	if err != nil {
		return err
	}
	if err := s.loginGuard.EnsureNotLocked(ctx, clientIP, userID); err != nil {
		return err
	}
	if err := utils.VerifyPassword(user.PasswordHash, req.CurrentPassword); err != nil {
		accountLocked, ipLocked := s.loginGuard.RecordFailure(ctx, clientIP, userID)
		if accountLocked || ipLocked {
			if lockErr := s.loginGuard.EnsureNotLocked(ctx, clientIP, userID); lockErr != nil {
				return lockErr
			}
		}
		return apperr.New(apperr.ErrBadRequest, "当前密码错误")
	}
	exists, err := s.userRepo.UserExistsByEmail(email)
	if err != nil {
		return wrapServiceError("检查新邮箱失败", err)
	}
	if exists {
		return apperr.New(apperr.ErrConflict, "该邮箱已被其他账号使用")
	}
	key := emailChangeKey(userID)
	cooldown := max(15, s.emailCfg.VerificationSendCooldownSecs)
	allowed, err := s.redisClient.SetNX(ctx, key+":cooldown", "1", time.Duration(cooldown)*time.Second).Result()
	if err != nil {
		return wrapServiceError("邮箱更换频率检查失败", err)
	}
	if !allowed {
		return apperr.NewWithRetryAfter(apperr.ErrTooManyRequests, "验证码发送过于频繁，请稍后重试", cooldown)
	}
	if err := s.checkAndIncreaseDailyLimit(ctx, email); err != nil {
		return err
	}
	code, err := generateNumericCode(6)
	if err != nil {
		return wrapServiceError("生成邮箱更换验证码失败", err)
	}
	expiresIn := min(600, s.emailCfg.VerificationCodeTTLSeconds)
	if expiresIn <= 0 {
		return apperr.New(apperr.ErrInternal, "邮箱验证码有效时间配置无效")
	}
	if _, err := s.redisClient.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Set(ctx, key, s.emailChangeHash(user, sessionID, email, code), time.Duration(expiresIn)*time.Second)
		pipe.Del(ctx, key+":fail")
		return nil
	}); err != nil {
		return wrapServiceError("储存邮箱更换验证码失败", err)
	}
	message := map[string]any{
		"from":    s.emailCfg.ResendFromEmail,
		"to":      []string{email},
		"subject": "CTF 平台邮箱更换验证码",
		"text":    fmt.Sprintf("邮箱更换验证码：%s，%d 秒内有效。如非本人操作请忽略。", code, expiresIn),
	}
	return s.sendResendEmail(ctx, message, "")
}

func (s *AuthServiceImpl) ConfirmEmailChange(ctx context.Context, userID, sessionID string, req *models.ConfirmEmailChangeRequest) error {
	code := strings.TrimSpace(req.Code)
	if sessionID == "" || !emailChangeCodePattern.MatchString(code) {
		return apperr.New(apperr.ErrBadRequest, "请输入六位邮箱验证码")
	}
	user, email, err := s.emailChangeUser(userID, req.Email)
	if err != nil {
		return err
	}
	key := emailChangeKey(userID)
	if err := s.consumeEmailCode(key, key+":fail", s.emailChangeHash(user, sessionID, email, code)); err != nil {
		return err
	}
	return s.userRepo.UpdateVerifiedEmail(ctx, user.ID, user.Email, user.PasswordHash, email)
}

func (s *AuthServiceImpl) DeliverEmailChangeNotices(ctx context.Context) {
	if strings.TrimSpace(s.emailCfg.ResendAPIKey) == "" || strings.TrimSpace(s.emailCfg.ResendFromEmail) == "" {
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.deliverEmailChangeNotice(ctx); err != nil {
				log.Printf("发送原邮箱变更通知失败: %v", err)
			}
		}
	}
}

func (s *AuthServiceImpl) deliverEmailChangeNotice(ctx context.Context) error {
	notice, err := s.userRepo.ClaimEmailChangeNotice(ctx)
	if err != nil || notice == nil {
		return err
	}
	payload := map[string]any{
		"from":    s.emailCfg.ResendFromEmail,
		"to":      []string{notice.Recipient},
		"subject": "CTF 平台邮箱已变更",
		"text":    "你的 CTF 平台账号已经更换邮箱。如非本人操作，请联系站点管理员。",
	}
	if err := s.sendResendEmail(ctx, payload, notice.ID); err != nil {
		return err
	}
	return s.userRepo.DeleteEmailChangeNotice(ctx, notice.ID)
}
