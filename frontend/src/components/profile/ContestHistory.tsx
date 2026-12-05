import React, { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { apiUrl } from '../../utils/api'
import { apiFetch } from '../../utils/authClient'

type ContestHistoryEntry = {
  contest_id: string
  title: string
  end_time: string
  rank: number
  score: number
  participant_count: number
  team: boolean
}

type ContestHistoryResponse = {
  items: ContestHistoryEntry[]
  has_more: boolean
}

type ContestHistoryProps = {
  subject: { username: string } | { teamID: string }
  embedded?: boolean
}

export default function ContestHistory({ subject, embedded = false }: ContestHistoryProps) {
  const endpoint = 'teamID' in subject
    ? `/api/teams/${encodeURIComponent(subject.teamID)}/contest-history`
    : `/api/users/profile/${encodeURIComponent(subject.username)}/contest-history`
  const [page, setPage] = useState(1)
  const [retry, setRetry] = useState(0)
  const [result, setResult] = useState<ContestHistoryResponse | null>(null)
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    setResult(null)
    setFailed(false)
    apiFetch(apiUrl(`${endpoint}?page=${page}`), { signal: controller.signal }, { disableGlobalError: true })
      .then(async (response) => {
        if (!response.ok) throw new Error('无法读取赛事履历')
        const history: ContestHistoryResponse = await response.json()
        if (!controller.signal.aborted) setResult(history)
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true)
      })
    return () => controller.abort()
  }, [endpoint, page, retry])

  return (
    <section className={embedded ? 'space-y-4' : 'mt-8 space-y-4 border-t border-slate-100 pt-8'}>
      {!embedded && <h3 className="text-lg font-semibold text-slate-950">赛事履历</h3>}
      {failed && (
        <div className="flex items-center gap-3 text-sm" role="alert">
          <p>无法读取赛事履历。</p>
          <button type="button" className="btn-secondary" onClick={() => setRetry(retry + 1)}>重试</button>
        </div>
      )}
      {!failed && !result && <p className="text-sm text-slate-500" role="status">正在读取赛事履历...</p>}
      {result && result.items.length === 0 && <p className="text-sm text-slate-500">暂无已结束的赛事记录。</p>}
      {result && result.items.length > 0 && (
        <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
          {result.items.map((contest) => (
            <Link
              key={contest.contest_id}
              to={`/contest/${encodeURIComponent(contest.contest_id)}/scoreboard`}
              className="block rounded-[24px] border border-slate-200/80 bg-white p-5 transition hover:border-sky-400"
            >
              <p className="text-xs text-slate-500">{new Date(contest.end_time).toLocaleDateString('zh-CN')}</p>
              <h4 className="mt-2 break-words text-lg font-semibold text-slate-950">{contest.title}</h4>
              <dl className="mt-4 grid grid-cols-2 gap-3 text-sm">
                <div className="rounded-2xl bg-slate-50 p-3">
                  <dt className="text-slate-500">排名</dt>
                  <dd className="mt-1 font-semibold text-sky-700">{contest.rank} / {contest.participant_count} {contest.team ? '队' : '人'}</dd>
                </div>
                <div className="rounded-2xl bg-slate-50 p-3">
                  <dt className="text-slate-500">积分</dt>
                  <dd className="mt-1 font-semibold text-slate-950">{contest.score}</dd>
                </div>
              </dl>
            </Link>
          ))}
        </div>
      )}
      {result && (page > 1 || result.has_more) && (
        <div className="flex items-center gap-3">
          <button type="button" className="btn-secondary" onClick={() => setPage(page - 1)} disabled={page === 1}>上一页</button>
          <span className="text-sm text-slate-500">第 {page} 页</span>
          <button type="button" className="btn-secondary" onClick={() => setPage(page + 1)} disabled={!result.has_more}>下一页</button>
        </div>
      )}
    </section>
  )
}
