package authsession

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/cache"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Store 提供 JWT 会话创建、校验与撤销能力。
type Store struct {
	redisClient *redis.Client
	db          *sql.DB
}

// NewStore 创建会话存储。
func NewStore(redisClient *redis.Client, db *sql.DB) *Store {
	return &Store{redisClient: redisClient, db: db}
}

// CreateSession 注册新 JWT 会话，生命周期与 token 过期时间一致。
func (s *Store) CreateSession(ctx context.Context, claims *utils.Claims) error {
	if s == nil || s.redisClient == nil {
		return fmt.Errorf("session store unavailable")
	}
	if claims == nil || claims.UserID == "" || claims.ID == "" || claims.ExpiresAt == nil {
		return fmt.Errorf("invalid claims for session creation")
	}

	ttl := time.Until(claims.ExpiresAt.Time)
	if ttl <= 0 {
		return fmt.Errorf("token already expired")
	}

	sessionKey := cache.GetJWTSessionByJTIKey(claims.ID)
	userSetKey := cache.GetJWTUserSessionSetKey(claims.UserID)

	pipe := s.redisClient.TxPipeline()
	pipe.Set(ctx, sessionKey, claims.UserID, ttl)
	pipe.SAdd(ctx, userSetKey, claims.ID)
	pipe.Expire(ctx, userSetKey, ttl)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("create jwt session failed: %w", err)
	}

	return nil
}

func hashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreateRefreshSession 注册 refresh token 会话到持久化存储。
//
// accessJTI 是与之配对的 access token jti，写入 refresh_tokens.jti 列，
// 以便后续通过 access jti 即可定位并撤销对应的 refresh（单会话互踢等场景）。
// claims 为 refresh token 自身的 claims（user_id、expires_at 等）。
func (s *Store) CreateRefreshSession(ctx context.Context, claims *utils.Claims, rawToken, clientIP, userAgent, accessJTI string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("session store unavailable")
	}
	return createRefreshSession(ctx, s.db, claims, rawToken, clientIP, userAgent, accessJTI)
}

type refreshSessionWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func createRefreshSession(ctx context.Context, writer refreshSessionWriter, claims *utils.Claims, rawToken, clientIP, userAgent, accessJTI string) error {
	if claims == nil || claims.UserID == "" || claims.ID == "" || claims.ExpiresAt == nil || rawToken == "" {
		return fmt.Errorf("invalid claims for refresh session creation")
	}
	if accessJTI == "" {
		return fmt.Errorf("invalid access jti for refresh session creation")
	}

	expiresAt := claims.ExpiresAt.Time
	if time.Until(expiresAt) <= 0 {
		return fmt.Errorf("refresh token already expired")
	}

	query := `
		INSERT INTO refresh_tokens (id, user_id, token_hash, jti, expires_at, revoked, ip_address, user_agent, created_at)
		VALUES (?, ?, ?, ?, ?, 0, ?, ?, NOW())
	`
	if _, err := writer.ExecContext(
		ctx,
		query,
		uuid.New().String(),
		claims.UserID,
		hashRefreshToken(rawToken),
		accessJTI,
		expiresAt,
		normalizeIP(clientIP),
		truncateUserAgent(userAgent),
	); err != nil {
		return fmt.Errorf("create refresh session failed: %w", err)
	}

	return nil
}

func normalizeIP(raw string) string {
	ip := strings.TrimSpace(raw)
	if ip == "" {
		return ""
	}
	if len(ip) > 45 {
		return ip[:45]
	}
	return ip
}

func truncateUserAgent(ua string) string {
	ua = strings.TrimSpace(ua)
	if len(ua) > 512 {
		return ua[:512]
	}
	return ua
}

// IsSessionActive 校验 jti 会话是否仍有效且归属于当前用户。
func (s *Store) IsSessionActive(ctx context.Context, userID, jti string) (bool, error) {
	if s == nil || s.redisClient == nil {
		return false, fmt.Errorf("session store unavailable")
	}
	if userID == "" || jti == "" {
		return false, nil
	}

	sessionKey := cache.GetJWTSessionByJTIKey(jti)
	storedUserID, err := s.redisClient.Get(ctx, sessionKey).Result()
	if err == redis.Nil {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query jwt session failed: %w", err)
	}

	return storedUserID == userID, nil
}

// RevokeSession 撤销单个 jti 会话。
func (s *Store) RevokeSession(ctx context.Context, userID, jti string) error {
	if s == nil || s.redisClient == nil {
		return fmt.Errorf("session store unavailable")
	}
	if userID == "" || jti == "" {
		return nil
	}

	sessionKey := cache.GetJWTSessionByJTIKey(jti)
	userSetKey := cache.GetJWTUserSessionSetKey(userID)

	pipe := s.redisClient.TxPipeline()
	pipe.Del(ctx, sessionKey)
	pipe.SRem(ctx, userSetKey, jti)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("revoke jwt session failed: %w", err)
	}

	return nil
}

// RotateRefreshSession 轮换有效的刷新会话，返回旧 access 会话的 JTI。
func (s *Store) RotateRefreshSession(ctx context.Context, previousToken, newToken string, refreshClaims, accessClaims *utils.Claims, clientIP, userAgent string) (string, error) {
	if s == nil || s.db == nil {
		return "", fmt.Errorf("session store unavailable")
	}
	if previousToken == "" || refreshClaims == nil || accessClaims == nil || refreshClaims.UserID != accessClaims.UserID {
		return "", fmt.Errorf("invalid refresh session rotation")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	previousHash := hashRefreshToken(previousToken)
	var previousJTI string
	err = tx.QueryRowContext(ctx, `
		SELECT r.jti
		FROM refresh_tokens r
		JOIN users u ON r.user_id = u.id
		WHERE r.user_id = ? AND r.token_hash = ? AND r.revoked = 0
		  AND r.expires_at > NOW() AND u.is_active = 1 AND u.role = ?
		FOR UPDATE
	`, accessClaims.UserID, previousHash, accessClaims.Role).Scan(&previousJTI)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lock refresh session failed: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE refresh_tokens SET revoked = 1 WHERE token_hash = ?", previousHash); err != nil {
		return "", fmt.Errorf("consume refresh session failed: %w", err)
	}
	if err := createRefreshSession(ctx, tx, refreshClaims, newToken, clientIP, userAgent, accessClaims.ID); err != nil {
		return "", err
	}

	// Access 会话创建失败时回滚 SQL 事务，原刷新凭证仍可重试。
	if err = s.CreateSession(ctx, accessClaims); err == nil {
		err = tx.Commit()
	}
	if err != nil {
		_ = tx.Rollback()
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return "", errors.Join(err,
			s.RevokeSession(cleanupCtx, accessClaims.UserID, accessClaims.ID),
			s.RevokeRefreshSession(cleanupCtx, newToken, refreshClaims.UserID),
		)
	}
	return previousJTI, nil
}

// RevokeRefreshSessionByJTI 按 jti 撤销 refresh 会话（不需要原始 token），
// 用于 single_session 互踢、批量撤销等无明文场景。
func (s *Store) RevokeRefreshSessionByJTI(ctx context.Context, userID, jti string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("session store unavailable")
	}
	if userID == "" || jti == "" {
		return nil
	}

	query := `
		UPDATE refresh_tokens
		SET revoked = 1
		WHERE user_id = ? AND jti = ? AND revoked = 0
	`
	if _, err := s.db.ExecContext(ctx, query, userID, jti); err != nil {
		return fmt.Errorf("revoke refresh session by jti failed: %w", err)
	}
	return nil
}

// RevokeRefreshSession 撤销单个 refresh 会话。
//
// token_hash 具有 UNIQUE 约束，仅凭 user_id + token_hash 即可唯一定位记录。
func (s *Store) RevokeRefreshSession(ctx context.Context, rawToken, userID string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("session store unavailable")
	}
	if rawToken == "" || userID == "" {
		return nil
	}

	query := `
		UPDATE refresh_tokens
		SET revoked = 1
		WHERE user_id = ? AND token_hash = ? AND revoked = 0
	`
	if _, err := s.db.ExecContext(ctx, query, userID, hashRefreshToken(rawToken)); err != nil {
		return fmt.Errorf("revoke refresh session failed: %w", err)
	}

	return nil
}

// CleanupExpiredRefreshSessions 清理过期超过 retention 的 refresh token 记录。
func (s *Store) CleanupExpiredRefreshSessions(ctx context.Context, retention time.Duration) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("session store unavailable")
	}
	if retention < 0 {
		retention = 0
	}

	query := `
		DELETE FROM refresh_tokens
		WHERE expires_at < DATE_SUB(NOW(), INTERVAL ? SECOND)
	`
	result, err := s.db.ExecContext(ctx, query, int(retention.Seconds()))
	if err != nil {
		return 0, fmt.Errorf("cleanup expired refresh sessions failed: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read cleanup affected rows failed: %w", err)
	}

	return affected, nil
}

// StartRefreshTokenCleanupScheduler 启动 refresh token 清理任务。
func (s *Store) StartRefreshTokenCleanupScheduler(interval, retention time.Duration) {
	if s == nil || s.db == nil {
		log.Println("[refresh-cleanup] session store unavailable, scheduler skipped")
		return
	}
	if interval <= 0 {
		interval = 24 * time.Hour // 默认每天执行一次
	}

	go func() {
		ctx := context.Background()
		deleted, err := s.CleanupExpiredRefreshSessions(ctx, retention)
		if err != nil {
			log.Printf("[refresh-cleanup] initial cleanup failed: %v", err)
		} else {
			log.Printf("[refresh-cleanup] initial cleanup completed, deleted=%d", deleted)
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for range ticker.C {
			deleted, runErr := s.CleanupExpiredRefreshSessions(context.Background(), retention)
			if runErr != nil {
				log.Printf("[refresh-cleanup] scheduled cleanup failed: %v", runErr)
				continue
			}
			if deleted > 0 {
				log.Printf("[refresh-cleanup] scheduled cleanup completed, deleted=%d", deleted)
			}
		}
	}()
}

// RevokeAllUserSessions 撤销用户全部会话，常用于封禁、角色变更等高风险操作。
func (s *Store) RevokeAllUserSessions(ctx context.Context, userID string) error {
	if s == nil || s.redisClient == nil {
		return fmt.Errorf("session store unavailable")
	}
	if userID == "" {
		return nil
	}

	userSetKey := cache.GetJWTUserSessionSetKey(userID)
	jtis, err := s.redisClient.SMembers(ctx, userSetKey).Result()
	if err != nil && err != redis.Nil {
		return fmt.Errorf("list user jwt sessions failed: %w", err)
	}

	pipe := s.redisClient.TxPipeline()
	for _, jti := range jtis {
		if jti == "" {
			continue
		}
		pipe.Del(ctx, cache.GetJWTSessionByJTIKey(jti))
	}
	pipe.Del(ctx, userSetKey)
	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("revoke all jwt sessions failed: %w", err)
	}

	if s.db != nil {
		if _, err := s.db.ExecContext(ctx, `
			UPDATE refresh_tokens
			SET revoked = 1
			WHERE user_id = ? AND revoked = 0
		`, userID); err != nil {
			return fmt.Errorf("revoke all refresh sessions failed: %w", err)
		}
	}

	return nil
}
