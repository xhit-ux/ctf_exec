package models

import (
	"bytes"
	"encoding/json"
	"fmt"
)

type OptionalSiteConfigInteger struct {
	Present bool
	Value   int64
}

func (value *OptionalSiteConfigInteger) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return fmt.Errorf("站点整数配置不能为 null")
	}
	if err := json.Unmarshal(data, &value.Value); err != nil {
		return err
	}
	value.Present = true
	return nil
}

// SiteConfig 站点全局配置（root 可管理）。
type SiteConfig struct {
	SiteName                      string `json:"site_name"`
	SiteNotice                    string `json:"site_notice"`
	RegistrationEnabled           bool   `json:"registration_enabled"`
	EmailVerificationRequired     bool   `json:"email_verification_required"`
	DefaultContestVisibility      string `json:"default_contest_visibility"`
	ContestSubmissionGraceSeconds int    `json:"contest_submission_grace_seconds"`
	TeamCreationMinPlatformScore  int64  `json:"team_creation_min_platform_score"`
	ConfigVersion                 int64  `json:"config_version"`
}

type ContestRules struct {
	SubmissionGraceSeconds       int
	TeamCreationMinPlatformScore int64
	ConfigVersion                int64
}

// UpdateSiteConfigRequest 更新站点配置请求。
type UpdateSiteConfigRequest struct {
	SiteName                      string                    `json:"site_name"`
	SiteNotice                    string                    `json:"site_notice"`
	RegistrationEnabled           *bool                     `json:"registration_enabled"`
	EmailVerificationRequired     *bool                     `json:"email_verification_required"`
	DefaultContestVisibility      string                    `json:"default_contest_visibility"`
	ContestSubmissionGraceSeconds OptionalSiteConfigInteger `json:"contest_submission_grace_seconds"`
	TeamCreationMinPlatformScore  OptionalSiteConfigInteger `json:"team_creation_min_platform_score"`
}
