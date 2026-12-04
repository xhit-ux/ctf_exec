package models

import "testing"

func TestContestChallengeScoreForSolveCount(t *testing.T) {
	for _, tc := range []struct {
		initial, minimum, decay, solves, want int
	}{
		{500, 100, 10, 0, 500},
		{500, 100, 10, 1, 496},
		{500, 100, 10, 2, 484},
		{500, 100, 10, 10, 100},
		{500, 100, 10, 11, 100},
		{100, 0, 3, 1, 89},
		{100, 0, 3, 2, 56},
		{25, 0, 35, 28, 9},
	} {
		cfg := ContestChallenge{
			IsDynamicScore: true,
			InitialScore:   &tc.initial,
			MinScore:       &tc.minimum,
			DecayConstant:  &tc.decay,
		}
		if got := cfg.ScoreForSolveCount(tc.solves); got != tc.want {
			t.Errorf("初始分 %d，最低分 %d，衰减系数 %d，解题数 %d，得到 %d 分，预期 %d 分",
				tc.initial, tc.minimum, tc.decay, tc.solves, got, tc.want)
		}
	}
}
