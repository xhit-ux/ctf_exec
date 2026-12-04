package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"log"
	"os"
	"time"

	"github.com/ctf_exec/backend/internal/db"
	"github.com/go-sql-driver/mysql"
)

func main() {
	dir := flag.String("dir", "../db/migrations", "SQL 迁移目录")
	timeout := flag.Duration("timeout", 5*time.Minute, "数据库迁移超时")
	flag.Parse()

	if err := migrate(*dir, *timeout); err != nil {
		log.Fatal(err)
	}
	log.Print("数据库迁移检查通过")
}

func migrate(dir string, timeout time.Duration) error {
	cfg, err := mysql.ParseDSN(os.Getenv("CTF_MIGRATION_MYSQL_DSN"))
	if err != nil || cfg.DBName == "" {
		return errors.New("CTF_MIGRATION_MYSQL_DSN 必须指定有效的 MySQL 数据库")
	}
	cfg.MultiStatements = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return err
	}
	database := sql.OpenDB(connector)
	defer database.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return db.ApplyMigrations(ctx, database, os.DirFS(dir))
}
