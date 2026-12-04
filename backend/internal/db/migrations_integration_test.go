//go:build integration

package db

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestApplyMigrationsSerializesAndChecksHistory(t *testing.T) {
	cfg, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || cfg.DBName == "" {
		t.Fatal("请配置独立测试库 CTF_TEST_MYSQL")
	}
	cfg.MultiStatements = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	database := sql.OpenDB(connector)
	defer database.Close()

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- ApplyMigrations(t.Context(), database, os.DirFS("testdata/migrations"))
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var applied int
	if err := database.QueryRowContext(t.Context(),
		`SELECT applied_count FROM integration_migration_probe WHERE id = 1`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Fatalf("同一版本被执行 %d 次", applied)
	}
	err = ApplyMigrations(t.Context(), database, os.DirFS("testdata/changed-migrations"))
	if err == nil || !strings.Contains(err.Error(), "已执行的迁移") {
		t.Fatalf("变更已执行迁移文件时应报错 %v", err)
	}
}
