import React, { useEffect, useState } from 'react'
import { fetchContestParticipants } from '../../utils/contestApi'
import { ContestEnrollmentForm } from './ContestEnrollment'
import { useContestContext } from './ContestLayout'

export default function ContestOverview() {
  const { contest, isParticipant, isAdmin, refreshContest } = useContestContext()
  const [participantsCount, setParticipantsCount] = useState<number | null>(null)
  const canViewParticipants = isParticipant || isAdmin
  const now = Date.now()
  const start = contest.start_time ? new Date(contest.start_time).getTime() : 0
  const end = contest.end_time ? new Date(contest.end_time).getTime() : Number.MAX_SAFE_INTEGER
  const phase = contest.cancelled_at ? '已取消' : now >= end ? '已结束' : now < start ? '未开始' : '进行中'
  const closed = now >= end || (Boolean(contest.start_time) && now >= start)

  useEffect(() => {
    let current = true
    setParticipantsCount(null)
    if (canViewParticipants) {
      void fetchContestParticipants(contest.id, 1, 1).then(({ total }) => {
        if (current) setParticipantsCount(total)
      }).catch(() => {
        if (current) setParticipantsCount(null)
      })
    }
    return () => { current = false }
  }, [contest.id, canViewParticipants])

  return (
    <section className="glass-card p-6 space-y-5">
      {!contest.summary_only && (
        <>
          <div>
            <h2 className="text-xl font-bold text-gray-900">赛事概览</h2>
            <p className="mt-2 whitespace-pre-wrap text-sm leading-6 text-gray-600">{contest.description || '暂无赛事描述'}</p>
          </div>
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-4 text-sm">
            <div className="glass-soft p-3"><div className="text-gray-500">赛事阶段</div><div className="mt-1 font-semibold text-gray-800">{phase}</div></div>
            <div className="glass-soft p-3"><div className="text-gray-500">可见性</div><div className="mt-1 font-semibold text-gray-800">{contest.visibility}</div></div>
            <div className="glass-soft p-3"><div className="text-gray-500">计分模式</div><div className="mt-1 font-semibold text-gray-800">{contest.scoring_type || 'jeopardy'}</div></div>
            {canViewParticipants && participantsCount !== null && <div className="glass-soft p-3"><div className="text-gray-500">报名数量</div><div className="mt-1 font-semibold text-gray-800">{participantsCount}</div></div>}
          </div>
        </>
      )}
      {!contest.cancelled_at && <ContestEnrollmentForm key={contest.id} contestID={contest.id} inviteRequired={contest.visibility !== 'public'} closed={closed} onChanged={refreshContest} />}
    </section>
  )
}
