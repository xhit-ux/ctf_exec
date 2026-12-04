package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
)

// ApplyMigrations 按文件名顺序应用 SQL 文件并保存内容摘要。
func ApplyMigrations(ctx context.Context, database *sql.DB, files fs.FS) error {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return fmt.Errorf("读取迁移目录失败: %w", err)
	}
	conn, err := database.Conn(ctx)
	if err != nil {
		return fmt.Errorf("连接迁移数据库失败: %w", err)
	}
	defer conn.Close()

	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(CONCAT('ctf-exec:', SHA1(DATABASE())), 30)`).Scan(&locked); err != nil {
		return fmt.Errorf("获取迁移锁失败: %w", err)
	}
	if !locked {
		return errors.New("等待迁移锁超时")
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(releaseCtx, `SELECT RELEASE_LOCK(CONCAT('ctf-exec:', SHA1(DATABASE())))`)
	}()

	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version VARCHAR(191) NOT NULL PRIMARY KEY,
		checksum CHAR(64) NOT NULL,
		applied_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6)
	) ENGINE=InnoDB`); err != nil {
		return fmt.Errorf("初始化迁移记录失败: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		if err := applyMigration(ctx, conn, files, entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, files fs.FS, name string) error {
	contents, err := fs.ReadFile(files, name)
	if err != nil {
		return fmt.Errorf("读取迁移 %s 失败: %w", name, err)
	}
	contents = bytes.ReplaceAll(contents, []byte("\r\n"), []byte("\n"))
	hash := sha256.Sum256(contents)
	checksum := hex.EncodeToString(hash[:])
	var saved string
	err = conn.QueryRowContext(ctx, `SELECT checksum FROM schema_migrations WHERE version = ?`, name).Scan(&saved)
	if err == nil {
		if saved != checksum {
			return fmt.Errorf("已执行的迁移 %s 内容发生变化", name)
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("查询迁移 %s 的执行记录失败: %w", name, err)
	}
	if _, err := conn.ExecContext(ctx, string(contents)); err != nil {
		return fmt.Errorf("执行迁移 %s 失败: %w", name, err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO schema_migrations (version, checksum) VALUES (?, ?)`, name, checksum); err != nil {
		return fmt.Errorf("保存迁移 %s 执行记录失败: %w", name, err)
	}
	return nil
}
