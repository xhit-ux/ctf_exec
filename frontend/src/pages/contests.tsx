import React, { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import PageHeader from '../components/common/PageHeader'
import { useAuth } from '../context/AuthContext'
import { staticUrl } from '../utils/api'
import { Contest, ContestStatus, fetchContests } from '../utils/contestApi'
import { fromUnknownError } from '../utils/error'

function getContestStatus(contest: Contest): ContestStatus {
  if (contest.cancelled_at) return 'cancelled'
  const now = Date.now()
  const start = contest.start_time ? new Date(contest.start_time).getTime() : 0
  const end = contest.end_time ? new Date(contest.end_time).getTime() : Number.MAX_SAFE_INTEGER

  if (now >= end) return 'ended'
  if (now < start) return 'upcoming'
  return 'running'
}

function statusLabel(status: ContestStatus): string {
  if (status === 'cancelled') return '已取消'
  if (status === 'upcoming') return '未开始'
  if (status === 'running') return '进行中'
  return '已结束'
}

function statusClass(status: ContestStatus): string {
  if (status === 'upcoming') return 'bg-amber-50 text-amber-700 border-amber-200'
  if (status === 'running') return 'bg-emerald-50 text-emerald-700 border-emerald-200'
  return 'bg-gray-100 text-gray-600 border-gray-200'
}

function formatTime(input?: string | null): string {
  if (!input) return '-'
  const t = new Date(input)
  if (Number.isNaN(t.getTime())) return '-'
  return t.toLocaleString('zh-CN', { hour12: false })
}

export default function Contests() {
  const { user } = useAuth()
  const userID = user?.id
  const userRole = user?.role
  const [contests, setContests] = useState<Contest[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [query, setQuery] = useState('')
  const [statusFilter, setStatusFilter] = useState<'' | ContestStatus>('')
  const [page, setPage] = useState(1)
  const [hasMore, setHasMore] = useState(false)
  const [retry, setRetry] = useState(0)

  useEffect(() => {
    let canceled = false

    const load = async () => {
      setLoading(true)
      setError('')
      try {
        const { items, hasMore: nextPageExists } = await fetchContests(page, query, statusFilter)
        if (!canceled) {
          setContests(items)
          setHasMore(nextPageExists)
        }
      } catch (err) {
        if (!canceled) {
          setError(fromUnknownError(err, '获取赛事列表失败'))
        }
      } finally {
        if (!canceled) {
          setLoading(false)
        }
      }
    }

    load()
    return () => {
      canceled = true
    }
  }, [page, query, statusFilter, retry, userID, userRole])

  return (
    <div className="space-y-6">
      <PageHeader
        title="赛事中心"
        subtitle="查看赛事详情、报名状态和比赛时间窗口"
        actions={(
          <div className="flex flex-col sm:flex-row gap-3 w-full lg:w-auto">
          <input
            value={query}
            onChange={(event) => {
              setQuery(event.target.value)
              setPage(1)
            }}
            placeholder="搜索赛事标题或简介"
            className="field-input w-full sm:w-72"
          />
          <select
            value={statusFilter}
            onChange={(event) => {
              setStatusFilter(event.target.value as '' | ContestStatus)
              setPage(1)
            }}
            className="field-select sm:w-[136px]"
          >
            <option value="">全部状态</option>
            <option value="upcoming">未开始</option>
            <option value="running">进行中</option>
            <option value="ended">已结束</option>
            <option value="cancelled">已取消</option>
          </select>
          </div>
        )}
      />

      {loading ? (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-6">
          {Array.from({ length: 6 }).map((_, idx) => (
            <div key={idx} className="h-64 rounded-2xl bg-white border border-gray-100 shadow-sm animate-pulse" />
          ))}
        </div>
      ) : error ? (
        <div role="alert" className="p-4 rounded-lg border border-red-200 bg-red-50 text-red-700 flex items-center justify-between gap-3">
          <span>{error}</span>
          <button type="button" className="btn-secondary" onClick={() => setRetry((value) => value + 1)}>重试</button>
        </div>
      ) : contests.length === 0 ? (
        <div className="section-card p-10 text-center text-gray-500">暂无符合条件的赛事</div>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-6">
          {contests.map((contest) => {
            const status = getContestStatus(contest)
            return (
              <Link
                key={contest.id}
                to={`/contest/${contest.id}`}
                className="group block rounded-2xl overflow-hidden border border-amber-100 bg-white shadow-sm hover:shadow-md transition"
              >
                <div className="h-36 bg-gray-100 overflow-hidden">
                  {contest.cover_image ? (
                    <img
                      src={staticUrl(contest.cover_image)}
                      alt={contest.title}
                      className="h-full w-full object-cover group-hover:scale-105 transition duration-300"
                    />
                  ) : (
                    <div className="h-full w-full bg-gradient-to-r from-amber-100 to-orange-100" />
                  )}
                </div>

                <div className="p-5 space-y-3">
                  <div className="flex items-center justify-between gap-3">
                    <h2 className="font-bold text-gray-900 line-clamp-1">{contest.title}</h2>
                    <span className={`text-xs px-2 py-1 rounded-full border ${statusClass(status)}`}>
                      {statusLabel(status)}
                    </span>
                  </div>

                  <p className="text-sm text-gray-600 line-clamp-2 min-h-[40px]">
                    {contest.summary_only ? '邀请制赛事' : contest.description || '暂无赛事描述'}
                  </p>

                  <div className="text-xs text-gray-500 space-y-1 pt-2 border-t border-gray-100">
                    <div>开始: {formatTime(contest.start_time)}</div>
                    <div>结束: {formatTime(contest.end_time)}</div>
                  </div>
                </div>
              </Link>
            )
          })}
        </div>
      )}
      {!loading && !error && (page > 1 || hasMore) && (
        <nav aria-label="赛事列表分页" className="flex items-center justify-center gap-3">
          <button type="button" className="btn-secondary disabled:opacity-50" disabled={page === 1} onClick={() => setPage(page - 1)}>上一页</button>
          <span className="text-sm text-gray-600">第 {page} 页</span>
          <button type="button" className="btn-secondary disabled:opacity-50" disabled={!hasMore} onClick={() => setPage(page + 1)}>下一页</button>
        </nav>
      )}
    </div>
  )
}
