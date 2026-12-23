package service

import (
	"context"
	"log"
	"time"
)

func (s *SubmissionServiceImpl) ProcessPendingContestSubmissions(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := s.submissionRepo.CloseDueContestRounds(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("记录赛事截止事件失败: %v", err)
		}
		for range 100 {
			processed, err := s.submissionRepo.ProcessNextContestSubmission(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("处理已受理赛事提交失败: %v", err)
				break
			}
			if !processed {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
