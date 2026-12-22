package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

type SiteConfigRepository struct {
	db *sql.DB
}

func NewSiteConfigRepository(db *sql.DB) *SiteConfigRepository {
	return &SiteConfigRepository{db: db}
}

func parseBool(raw string, defaultValue bool) bool {
	if raw == "" {
		return defaultValue
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return defaultValue
	}
	return parsed
}

// GetSiteConfig 查询站点配置。
func (r *SiteConfigRepository) GetSiteConfig() (*models.SiteConfig, error) {
	cfg := &models.SiteConfig{
		SiteName:                  "CTF Platform",
		SiteNotice:                "",
		RegistrationEnabled:       true,
		EmailVerificationRequired: true,
		DefaultContestVisibility:  "public",
	}

	rows, err := r.db.Query(`SELECT config_key, config_value FROM site_settings`)
	if err != nil {
		return nil, fmt.Errorf("查询站点配置失败: %w", err)
	}
	defer rows.Close()
	configFields := 0

	for rows.Next() {
		var key, value string
		if scanErr := rows.Scan(&key, &value); scanErr != nil {
			return nil, fmt.Errorf("读取站点配置失败: %w", scanErr)
		}

		switch key {
		case "site_name":
			cfg.SiteName = value
		case "site_notice":
			cfg.SiteNotice = value
		case "registration_enabled":
			cfg.RegistrationEnabled = parseBool(value, true)
		case "email_verification_required":
			cfg.EmailVerificationRequired = parseBool(value, true)
		case "default_contest_visibility":
			cfg.DefaultContestVisibility = value
		case "contest_submission_grace_seconds":
			configFields++
			cfg.ContestSubmissionGraceSeconds, err = strconv.Atoi(value)
			if err != nil || cfg.ContestSubmissionGraceSeconds < 0 || cfg.ContestSubmissionGraceSeconds > 60 {
				return nil, fmt.Errorf("站点提交缓冲配置无效")
			}
		case "team_creation_min_platform_score":
			configFields++
			cfg.TeamCreationMinPlatformScore, err = strconv.ParseInt(value, 10, 64)
			if err != nil || cfg.TeamCreationMinPlatformScore < 0 || cfg.TeamCreationMinPlatformScore > math.MaxInt32 {
				return nil, fmt.Errorf("站点建队门槛配置无效")
			}
		case "site_config_version":
			configFields++
			cfg.ConfigVersion, err = strconv.ParseInt(value, 10, 64)
			if err != nil || cfg.ConfigVersion < 1 {
				return nil, fmt.Errorf("站点配置版本无效")
			}
		}
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历站点配置失败: %w", err)
	}
	if configFields != 3 {
		return nil, fmt.Errorf("站点配置迁移未完成")
	}

	return cfg, nil
}

// GetContestRulesForUpdate 在调用者的业务事务中锁定配置版本及参数。
func (r *SiteConfigRepository) GetContestRulesForUpdate(tx *sql.Tx) (models.ContestRules, error) {
	var rules models.ContestRules
	var raw string
	if err := tx.QueryRow(`SELECT config_value FROM site_settings WHERE config_key='site_config_version' FOR UPDATE`).Scan(&raw); err != nil {
		return rules, fmt.Errorf("锁定站点配置版本失败: %w", err)
	}
	var err error
	rules.ConfigVersion, err = strconv.ParseInt(raw, 10, 64)
	if err != nil || rules.ConfigVersion < 1 {
		return rules, fmt.Errorf("站点配置版本无效")
	}
	if err := tx.QueryRow(`SELECT config_value FROM site_settings WHERE config_key='contest_submission_grace_seconds' FOR UPDATE`).Scan(&raw); err != nil {
		return rules, fmt.Errorf("读取站点提交缓冲配置失败: %w", err)
	}
	rules.SubmissionGraceSeconds, err = strconv.Atoi(raw)
	if err != nil || rules.SubmissionGraceSeconds < 0 || rules.SubmissionGraceSeconds > 60 {
		return rules, fmt.Errorf("站点提交缓冲配置无效")
	}
	if err := tx.QueryRow(`SELECT config_value FROM site_settings WHERE config_key='team_creation_min_platform_score' FOR UPDATE`).Scan(&raw); err != nil {
		return rules, fmt.Errorf("读取站点建队门槛配置失败: %w", err)
	}
	rules.TeamCreationMinPlatformScore, err = strconv.ParseInt(raw, 10, 64)
	if err != nil || rules.TeamCreationMinPlatformScore < 0 || rules.TeamCreationMinPlatformScore > math.MaxInt32 {
		return rules, fmt.Errorf("站点建队门槛配置无效")
	}
	return rules, nil
}

// GetContestRulesAtTx 在配置版本锁内按开赛时刻读规则，延迟建轮也沿用原版本。
func (r *SiteConfigRepository) GetContestRulesAtTx(ctx context.Context, tx *sql.Tx, startsAt time.Time) (models.ContestRules, error) {
	var rules models.ContestRules
	err := tx.QueryRowContext(ctx, `SELECT config_version, submission_grace_seconds, team_creation_min_platform_score
		FROM contest_rule_history WHERE effective_at IS NULL OR effective_at <= ?
		ORDER BY effective_at DESC, config_version DESC LIMIT 1 FOR SHARE`,
		startsAt.UTC().Format("2006-01-02 15:04:05.000000")).Scan(
		&rules.ConfigVersion, &rules.SubmissionGraceSeconds, &rules.TeamCreationMinPlatformScore)
	if err != nil {
		return rules, fmt.Errorf("读取开赛时站点参数失败: %w", err)
	}
	return rules, nil
}

// UpdateSiteConfig 更新站点配置并写入审计日志。
func (r *SiteConfigRepository) UpdateSiteConfig(operatorID string, cfg models.SiteConfig, req models.UpdateSiteConfigRequest, ipAddress string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}

	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	rules, err := r.GetContestRulesForUpdate(tx)
	if err != nil {
		return err
	}
	previous := rules
	if req.ContestSubmissionGraceSeconds.Present {
		rules.SubmissionGraceSeconds = int(req.ContestSubmissionGraceSeconds.Value)
	}
	if req.TeamCreationMinPlatformScore.Present {
		rules.TeamCreationMinPlatformScore = req.TeamCreationMinPlatformScore.Value
	}
	if rules.ConfigVersion == math.MaxInt64 {
		err = fmt.Errorf("站点配置版本已达到上限")
		return err
	}

	upsert := `
		INSERT INTO site_settings (config_key, config_value, updated_by, updated_at)
		VALUES (?, ?, ?, NOW())
		ON DUPLICATE KEY UPDATE config_value = VALUES(config_value), updated_by = VALUES(updated_by), updated_at = NOW()
	`

	entries := map[string]string{
		"site_name":                        cfg.SiteName,
		"site_notice":                      cfg.SiteNotice,
		"registration_enabled":             strconv.FormatBool(cfg.RegistrationEnabled),
		"email_verification_required":      strconv.FormatBool(cfg.EmailVerificationRequired),
		"default_contest_visibility":       cfg.DefaultContestVisibility,
		"contest_submission_grace_seconds": strconv.Itoa(rules.SubmissionGraceSeconds),
		"team_creation_min_platform_score": strconv.FormatInt(rules.TeamCreationMinPlatformScore, 10),
	}

	for key, value := range entries {
		if _, execErr := tx.Exec(upsert, key, value, operatorID); execErr != nil {
			err = fmt.Errorf("更新站点配置失败: %w", execErr)
			return err
		}
	}
	if _, execErr := tx.Exec(`UPDATE site_settings SET config_value=?, updated_by=?, updated_at=NOW() WHERE config_key='site_config_version'`,
		strconv.FormatInt(rules.ConfigVersion+1, 10), operatorID); execErr != nil {
		err = fmt.Errorf("更新站点配置版本失败: %w", execErr)
		return err
	}

	details, marshalErr := json.Marshal(map[string]any{
		"before": map[string]any{
			"contest_submission_grace_seconds": previous.SubmissionGraceSeconds,
			"team_creation_min_platform_score": previous.TeamCreationMinPlatformScore,
		},
		"after":          entries,
		"config_version": rules.ConfigVersion + 1,
	})
	if marshalErr != nil {
		err = fmt.Errorf("序列化站点配置审计详情失败: %w", marshalErr)
		return err
	}

	insertLog := `
		INSERT INTO user_activity_logs (id, user_id, action_type, target_id, details, ip_address, created_at)
		VALUES (?, ?, 'site_config_update', NULL, ?, ?, ?)
	`
	if _, execErr := tx.Exec(insertLog, uuid.New().String(), operatorID, string(details), ipAddress, time.Now()); execErr != nil {
		err = fmt.Errorf("写入站点配置审计日志失败: %w", execErr)
		return err
	}
	if _, execErr := tx.Exec(`INSERT INTO contest_rule_history
		(config_version, effective_at, submission_grace_seconds, team_creation_min_platform_score)
		VALUES (?, UTC_TIMESTAMP(6), ?, ?)`, rules.ConfigVersion+1, rules.SubmissionGraceSeconds, rules.TeamCreationMinPlatformScore); execErr != nil {
		err = fmt.Errorf("保存站点规则版本失败: %w", execErr)
		return err
	}

	if commitErr := tx.Commit(); commitErr != nil {
		return fmt.Errorf("提交事务失败: %w", commitErr)
	}

	return nil
}
