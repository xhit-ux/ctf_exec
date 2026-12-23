package repository

import (
	"testing"
	"time"
)

func TestTeamIntroductionShanghaiDate(t *testing.T) {
	midnightUTC := time.Date(2026, time.December, 12, 16, 0, 0, 0, time.UTC)
	if date := teamIntroductionEditDate(midnightUTC.Add(-time.Nanosecond)); date != "2026-12-12" {
		t.Fatalf("上海午夜前日期为 %s", date)
	}
	if date := teamIntroductionEditDate(midnightUTC); date != "2026-12-13" {
		t.Fatalf("上海午夜日期为 %s", date)
	}
}
