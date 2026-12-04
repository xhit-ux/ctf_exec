import React, { useEffect, useMemo, useState } from 'react'
import { useAuth } from '../../context/AuthContext'
import { apiUrl } from '../../utils/api'
import { apiFetch } from '../../utils/authClient'
import { fromUnknownError } from '../../utils/error'
import { fetchContestParticipants, joinContest, leaveContest } from '../../utils/contestApi'
import { TAB_ACCENT_PALETTE, randomTabAccent, tabAccentStyle } from '../../utils/tabAccent'
import { useContestContext } from './ContestLayout'

type TeamBasic = {
  id: string
  name: string
  leader_id: string
}

export default function ContestOverview() {
  const { contest, isParticipant, isAdmin, refreshContest } = useContestContext()
  const { isAuthenticated, user } = useAuth()

  const [team, setTeam] = useState<TeamBasic | null>(null)
  const [joinType, setJoinType] = useState<'user' | 'team'>('user')
  const [tabAccent, setTabAccent] = useState(TAB_ACCENT_PALETTE[0])
  const [actionLoading, setActionLoading] = useState(false)
  const [actionError, setActionError] = useState('')
  const [actionSuccess, setActionSuccess] = useState('')
  const [participantsCount, setParticipantsCount] = useState<number | null>(null)

  const phase = useMemo(() => {
    const now = Date.now()
    const start = contest.start_time ? new Date(contest.start_time).getTime() : 0
    const end = contest.end_time ? new Date(contest.end_time).getTime() : Number.MAX_SAFE_INTEGER
    if (now < start) return '未开始'
    if (now >= end) return '已结束'
    return '进行中'
  }, [contest.end_time, contest.start_time])
  const registrationClosed = phase === '已结束' || (phase === '进行中' && !!contest.start_time)
  const needsCaptain = joinType === 'team' && (!team || team.leader_id !== user?.id)
  const canChangeRegistration = isAuthenticated && !actionLoading && !registrationClosed && !needsCaptain
  const canViewParticipants = isParticipant || isAdmin
  const showRegistration = contest.visibility === 'public' || isParticipant

  useEffect(() => {
    let active = true

    const loadTeam = async () => {
      if (!isAuthenticated || !showRegistration) {
        setTeam(null)
        return
      }

      try {
        const response = await apiFetch(apiUrl('/api/teams/my'))
        if (!response.ok) {
          if (active) setTeam(null)
          return
        }

        const payload = await response.json() as TeamBasic
        if (active && payload?.id) {
          setTeam(payload)
        }
      } catch {
        if (active) setTeam(null)
      }
    }

    const loadCount = async () => {
      if (!canViewParticipants) {
        setParticipantsCount(null)
        return
      }
      try {
        const data = await fetchContestParticipants(contest.id, 1, 1)
        if (active) setParticipantsCount(data.total)
      } catch {
        if (active) setParticipantsCount(null)
      }
    }

    loadTeam()
    loadCount()

    return () => {
      active = false
    }
  }, [contest.id, isAuthenticated, canViewParticipants, showRegistration])

  const handleJoin = async () => {
    setActionLoading(true)
    setActionError('')
    setActionSuccess('')
    try {
      if (joinType === 'team') {
        if (!team?.id) {
          throw new Error('请选择团队报名或先加入团队')
        }
        await joinContest(contest.id, { team_id: team.id })
      } else {
        await joinContest(contest.id)
      }
      setActionSuccess('报名成功')
      await refreshContest()
    } catch (err) {
      setActionError(fromUnknownError(err, '报名失败'))
    } finally {
      setActionLoading(false)
    }
  }

  const handleLeave = async () => {
    setActionLoading(true)
    setActionError('')
    setActionSuccess('')
    try {
      if (joinType === 'team') {
        if (!team?.id) {
          throw new Error('当前未加入团队')
        }
        await leaveContest(contest.id, { team_id: team.id })
      } else {
        await leaveContest(contest.id)
      }
      setActionSuccess('退赛成功')
      await refreshContest()
    } catch (err) {
      setActionError(fromUnknownError(err, '退赛失败'))
    } finally {
      setActionLoading(false)
    }
  }

  const handleJoinTypeChange = (nextJoinType: 'user' | 'team') => {
    setJoinType(nextJoinType)
    setTabAccent((prev) => randomTabAccent(prev))
  }

  if (contest.summary_only) return null

  return (
    <section className="glass-card p-6 space-y-5">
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

      {showRegistration && <div className="glass-soft p-4 space-y-3">
        <div className="text-sm font-semibold text-gray-800">报名操作</div>
        <div className="flex items-center gap-2">
          <button type="button" onClick={() => handleJoinTypeChange('user')} className={`tab-pill ${joinType === 'user' ? 'tab-pill--active' : ''}`} style={joinType === 'user' ? tabAccentStyle(tabAccent) : undefined}>个人</button>
          <button type="button" onClick={() => handleJoinTypeChange('team')} className={`tab-pill ${joinType === 'team' ? 'tab-pill--active' : ''}`} style={joinType === 'team' ? tabAccentStyle(tabAccent) : undefined}>团队</button>
          {joinType === 'team' && <span className="text-xs text-gray-500">{team ? `当前团队: ${team.name}` : '你当前没有团队'}</span>}
        </div>

        <div className="flex flex-wrap gap-3">
          {contest.visibility === 'public' && !isParticipant && <button type="button" disabled={!canChangeRegistration} onClick={handleJoin} className="btn-primary disabled:opacity-50">{actionLoading ? '处理中...' : '报名'}</button>}
          <button type="button" disabled={!canChangeRegistration} onClick={handleLeave} className="btn-secondary disabled:opacity-50">退赛</button>
          {!isAuthenticated && <span className="text-xs text-gray-500">请先登录后报名</span>}
          {isAuthenticated && registrationClosed && <span className="text-xs text-gray-500">赛事报名和退赛已截止。</span>}
          {isAuthenticated && !registrationClosed && needsCaptain && <span className="text-xs text-gray-500">团队报名和退赛由队长办理。</span>}
        </div>

        {actionError && <div className="rounded-lg border border-red-100 bg-red-50 px-3 py-2 text-sm text-red-600">{actionError}</div>}
        {actionSuccess && <div className="rounded-lg border border-green-100 bg-green-50 px-3 py-2 text-sm text-green-600">{actionSuccess}</div>}
      </div>}
    </section>
  )
}
