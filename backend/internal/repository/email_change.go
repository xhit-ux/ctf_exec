package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func (r *UserRepository) UpdateVerifiedEmail(ctx context.Context, userID, oldEmail, passwordHash, newEmail string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
		UPDATE users SET email = ?, is_verified = 1, updated_at = NOW()
		WHERE id = ? AND COALESCE(email, '') = ? AND BINARY password_hash = BINARY ? AND is_active = 1
	`, newEmail, userID, oldEmail, passwordHash)
	if err != nil {
		var dbErr *mysql.MySQLError
		if errors.As(err, &dbErr) && dbErr.Number == 1062 {
			return apperr.New(apperr.ErrConflict, "该邮箱已被其他账号使用")
		}
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return apperr.New(apperr.ErrConflict, "账号信息已变更，请重新申请验证码")
	}
	if oldEmail != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO email_change_notices (id, recipient) VALUES (?, ?)`, uuid.NewString(), oldEmail); err != nil {
			return fmt.Errorf("保存原邮箱通知失败: %w", err)
		}
	}
	return tx.Commit()
}

type EmailChangeNotice struct {
	ID        string
	Recipient string
}

func (r *UserRepository) ClaimEmailChangeNotice(ctx context.Context) (*EmailChangeNotice, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var notice EmailChangeNotice
	err = tx.QueryRowContext(ctx, `
		SELECT id, recipient FROM email_change_notices WHERE retry_at <= CURRENT_TIMESTAMP(6)
		ORDER BY retry_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
	`).Scan(&notice.ID, &notice.Recipient)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_change_notices SET retry_at = CURRENT_TIMESTAMP(6) + INTERVAL 5 MINUTE WHERE id = ?`, notice.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &notice, nil
}

func (r *UserRepository) DeleteEmailChangeNotice(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM email_change_notices WHERE id = ?`, id)
	return err
}
