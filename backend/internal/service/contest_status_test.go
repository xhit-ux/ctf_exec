package service

import (
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/models"
)

func TestContestStatusAtSubmissionBoundaries(t *testing.T) {
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	contest := &models.Contest{StartTime: &start, EndTime: &end}
	for _, test := range []struct {
		at   time.Time
		want string
	}{
		{start.Add(-time.Nanosecond), "upcoming"},
		{start, "running"},
		{start.Add(time.Minute), "running"},
		{end.Add(-time.Nanosecond), "running"},
		{end, "ended"},
		{end.Add(time.Nanosecond), "ended"},
	} {
		if got := contestStatusAt(contest, test.at); got != test.want {
			t.Errorf("时间 %s 的状态为 %s，预期 %s", test.at, got, test.want)
		}
	}
}
