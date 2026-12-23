import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react'
import { NavLink, Outlet, useNavigate, useParams } from 'react-router-dom'
import { useAuth } from '../../context/AuthContext'
import { staticUrl } from '../../utils/api'
import { TAB_ACCENT_PALETTE, randomTabAccent, tabAccentStyle } from '../../utils/tabAccent'
import { Contest, fetchContestDetail } from '../../utils/contestApi'

type ContestContextValue = {
  contest: Contest
  isParticipant: boolean
  isAdmin: boolean
  adminRole: 'admin' | 'observer' | null
  canEditAdminModules: boolean
  refreshContest: () => Promise<void>
}

const ContestContext = createContext<ContestContextValue | null>(null)

export function useContestContext(): ContestContextValue {
  const context = useContext(ContestContext)
  if (!context) {
    throw new Error('useContestContext must be used within ContestLayout')
  }
  return context
}

function formatTime(input?: string | null): string {
  if (!input) return '-'
  const date = new Date(input)
  if (Number.isNaN(date.getTime())) return '-'
  return date.toLocaleString('zh-CN', { hour12: false })
}

function buildTabClass(isActive: boolean): string {
  return `tab-pill text-sm ${isActive ? 'tab-pill--active' : ''}`
}

export default function ContestLayout() {
  const { contestId } = useParams()
  const navigate = useNavigate()
  const { user } = useAuth()
  const userID = user?.id
  const userRole = user?.role

  const [contest, setContest] = useState<Contest | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  const [tabAccent, setTabAccent] = useState(TAB_ACCENT_PALETTE[0])

  const handleNavTabClick = () => {
    setTabAccent((prev) => randomTabAccent(prev))
  }

  const refreshContest = useCallback(async () => {
    if (!contestId) return
    const data = await fetchContestDetail(contestId)
    setContest(data)
  }, [contestId])

  useEffect(() => {
    let active = true

    const run = async () => {
      if (!contestId) {
        setError('缺少赛事ID')
        setLoading(false)
        return
      }

      setLoading(true)
      setError('')
      try {
        const data = await fetchContestDetail(contestId)
        if (active) setContest(data)
      } catch (err) {
        const msg = err instanceof Error ? err.message : '获取赛事信息失败'
        if (active) setError(msg)
      } finally {
        if (active) setLoading(false)
      }
    }

    run()
    return () => {
      active = false
    }
  }, [contestId, userID, userRole])

  const isParticipant = contest?.is_participant === true
  const adminRole = contest?.admin_role ?? null
  const isAdmin = adminRole !== null
  const canEditAdminModules = adminRole === 'admin' && !contest?.cancelled_at

  const contestStatus = useMemo(() => {
    if (!contest) return 'unknown'
    if (contest.cancelled_at) return 'cancelled'
    const now = Date.now()
    const start = contest.start_time ? new Date(contest.start_time).getTime() : 0
    const end = contest.end_time ? new Date(contest.end_time).getTime() : Number.MAX_SAFE_INTEGER
    if (now < start) return 'upcoming'
    if (now >= end) return 'ended'
    return 'running'
  }, [contest])

  const statusText = { running: '进行中', upcoming: '未开始', ended: '已结束', cancelled: '已取消', unknown: '-' }[contestStatus]

  if (loading) {
    return <div className="p-10 text-center text-gray-500">赛事页面加载中...</div>
  }

  if (error || !contest) {
    return (
      <div className="rounded-xl border border-red-100 bg-red-50 p-6 space-y-3">
        <div className="text-red-700 font-semibold">{error || '赛事加载失败'}</div>
        <button
          type="button"
          onClick={() => navigate('/contests')}
          className="px-4 py-2 rounded-lg bg-white border border-red-200 text-red-700 text-sm"
        >
          返回赛事列表
        </button>
      </div>
    )
  }

  return (
    <ContestContext.Provider
      value={{
        contest,
        isParticipant,
        isAdmin,
        adminRole,
        canEditAdminModules,
        refreshContest,
      }}
    >
      <div className="space-y-6">
        <section className="overflow-hidden rounded-2xl border border-gray-100 bg-white shadow-sm">
          <div className="h-52 bg-gray-100">
            {contest.cover_image ? (
              <img src={staticUrl(contest.cover_image)} alt={contest.title} className="h-full w-full object-cover" />
            ) : (
              <div className="h-full w-full bg-gradient-to-r from-amber-100 to-orange-100" />
            )}
          </div>

          <div className="space-y-4 p-6">
            <div className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
              <div>
                <h1 className="text-2xl font-extrabold text-gray-900">{contest.title}</h1>
                <p className="mt-2 text-sm text-gray-600">{contest.summary_only ? '邀请制赛事。获得参赛资格后可查看详情。' : contest.description || '暂无赛事描述'}</p>
              </div>
              <span className="inline-flex w-fit rounded-full border border-amber-200 bg-amber-50 px-3 py-1 text-sm text-amber-800">{statusText}</span>
            </div>
            {contest.cancelled_at && (
              <div className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-900">
                <div>赛事已于 {formatTime(contest.cancelled_at)} 取消</div>
                {contest.cancellation_reason && <p className="mt-1 whitespace-pre-wrap">{contest.cancellation_reason}</p>}
              </div>
            )}

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="rounded-lg border border-gray-100 bg-gray-50 p-3 text-sm">
                <div className="text-gray-500">开始时间</div>
                <div className="mt-1 font-semibold text-gray-800">{formatTime(contest.start_time)}</div>
              </div>
              <div className="rounded-lg border border-gray-100 bg-gray-50 p-3 text-sm">
                <div className="text-gray-500">结束时间</div>
                <div className="mt-1 font-semibold text-gray-800">{formatTime(contest.end_time)}</div>
              </div>
              {!contest.summary_only && <div className="rounded-lg border border-gray-100 bg-gray-50 p-3 text-sm">
                <div className="text-gray-500">计分模式</div>
                <div className="mt-1 font-semibold text-gray-800">{contest.scoring_type || 'jeopardy'}</div>
              </div>}
            </div>
          </div>
        </section>

        <section className="rounded-2xl border border-amber-100 bg-white p-4 shadow-sm">
          <div className="flex flex-wrap gap-2">
            <NavLink to="." end onClick={handleNavTabClick} className={({ isActive }) => buildTabClass(isActive)} style={({ isActive }) => (isActive ? tabAccentStyle(tabAccent) : undefined)}>概览</NavLink>
            {((isParticipant && contestStatus === 'running') || isAdmin) && <NavLink to="problems" onClick={handleNavTabClick} className={({ isActive }) => buildTabClass(isActive)} style={({ isActive }) => (isActive ? tabAccentStyle(tabAccent) : undefined)}>题目</NavLink>}
            {!contest.summary_only && <NavLink to="board" onClick={handleNavTabClick} className={({ isActive }) => buildTabClass(isActive)} style={({ isActive }) => (isActive ? tabAccentStyle(tabAccent) : undefined)}>榜单</NavLink>}
            {(isParticipant || isAdmin) && <NavLink to="submissions" onClick={handleNavTabClick} className={({ isActive }) => buildTabClass(isActive)} style={({ isActive }) => (isActive ? tabAccentStyle(tabAccent) : undefined)}>我的提交</NavLink>}
            {(isParticipant || isAdmin) && <NavLink to="participants" onClick={handleNavTabClick} className={({ isActive }) => buildTabClass(isActive)} style={({ isActive }) => (isActive ? tabAccentStyle(tabAccent) : undefined)}>参赛者</NavLink>}
            {isAdmin && <NavLink to="admin" onClick={handleNavTabClick} className={({ isActive }) => buildTabClass(isActive)} style={({ isActive }) => (isActive ? tabAccentStyle(tabAccent) : undefined)}>管理</NavLink>}
          </div>
        </section>

        <Outlet />
      </div>
    </ContestContext.Provider>
  )
}
