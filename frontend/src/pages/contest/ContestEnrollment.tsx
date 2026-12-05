import React, { useEffect, useState } from 'react'
import { Link, useLocation, useParams } from 'react-router-dom'
import { useAuth } from '../../context/AuthContext'
import { apiUrl } from '../../utils/api'
import { apiFetch } from '../../utils/authClient'
import { ContestEnrollment as Enrollment, fetchContestEnrollment, joinContest, leaveContest } from '../../utils/contestApi'
import { fromUnknownError } from '../../utils/error'

type Team = { id: string; name: string; leader_id: string }

export function ContestEnrollmentForm({ contestID, inviteRequired, closed = false, onChanged }: {
  contestID: string
  inviteRequired: boolean
  closed?: boolean
  onChanged?: () => Promise<void>
}) {
  const location = useLocation()
  const { isAuthenticated, user } = useAuth()
  const [enrollment, setEnrollment] = useState<Enrollment | null>(null)
  const [team, setTeam] = useState<Team | null>(null)
  const [joinType, setJoinType] = useState<'user' | 'team'>('user')
  const [inviteCode, setInviteCode] = useState(() => new URLSearchParams(location.hash.slice(1)).get('invite') || '')
  const [request, setRequest] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')

  useEffect(() => {
    if (!isAuthenticated) return
    let current = true
    setError('')
    setEnrollment(null)
    const load = async () => {
      try {
        const [info, response] = await Promise.all([
          fetchContestEnrollment(contestID),
          apiFetch(apiUrl('/api/teams/my')),
        ])
        const currentTeam = response.ok ? await response.json() as Team | null : null
        if (current) {
          setEnrollment(info)
          setTeam(currentTeam?.id ? currentTeam : null)
        }
      } catch (err) {
        if (current) setError(fromUnknownError(err, '获取报名状态失败'))
      }
    }
    void load()
    return () => { current = false }
  }, [contestID, isAuthenticated, request])

  if (!isAuthenticated) {
    return <Link to="/login" state={{ from: location }} className="btn-primary inline-flex">登录后报名</Link>
  }

  const teamID = enrollment?.status ? enrollment.team_id : joinType === 'team' ? team?.id : undefined
  const teamRequired = enrollment?.status ? Boolean(enrollment.team_id) : joinType === 'team'
  const needsCaptain = teamRequired && (!teamID || team?.id !== teamID || team.leader_id !== user?.id)
  const disabled = !enrollment || busy || closed || needsCaptain

  const apply = async () => {
    setBusy(true)
    setError('')
    setMessage('')
    try {
      if (enrollment?.status) {
        await leaveContest(contestID, { team_id: teamID })
        setEnrollment({ status: '' })
        setMessage('已撤回报名')
      } else {
        const result = await joinContest(contestID, { team_id: teamID, invite_code: inviteCode.trim() })
        setEnrollment({ status: result.status, team_id: teamID })
        setMessage(result.message)
      }
      await onChanged?.()
    } catch (err) {
      setError(fromUnknownError(err, '报名操作失败'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="glass-soft p-4 space-y-3">
      <h2 className="text-sm font-semibold text-gray-800">报名操作</h2>
      {!enrollment && !error && <p className="text-sm">正在读取报名状态</p>}
      {enrollment && (
        <>
          {!enrollment.status && (
            <div className="space-y-3">
              <label className="block text-sm">
                报名主体
                <select value={joinType} onChange={(event) => setJoinType(event.target.value as typeof joinType)} className="glass-input mt-1 block">
                  <option value="user">个人</option>
                  <option value="team">团队</option>
                </select>
              </label>
              {inviteRequired && (
                <label className="block text-sm">
                  邀请码
                  <input value={inviteCode} onChange={(event) => setInviteCode(event.target.value)} autoComplete="off" className="glass-input mt-1 block" />
                </label>
              )}
            </div>
          )}
          {enrollment.status === 'pending' && <p role="status">报名等待审核</p>}
          {enrollment.status === 'rejected' && <p role="status">报名已拒绝</p>}
          {enrollment.status === 'approved' && <p role="status">已获得参赛资格</p>}
          {closed && <p>赛事报名和退赛已截止。</p>}
          {needsCaptain && <p>团队报名和退赛由队长办理。</p>}
          <div className="flex flex-wrap gap-2">
            <button type="button" className="btn-primary disabled:opacity-50" onClick={() => void apply()} disabled={disabled || (!enrollment.status && inviteRequired && !inviteCode.trim())}>
              {enrollment.status === 'approved' ? '退赛' : enrollment.status ? '撤回报名' : '报名'}
            </button>
            {enrollment.status === 'pending' && <button type="button" className="btn-secondary" disabled={busy} onClick={() => setRequest((value) => value + 1)}>刷新审核状态</button>}
          </div>
          {enrollment.status === 'approved' && !onChanged && <Link to={`/contest/${contestID}`} className="font-semibold text-amber-700">进入赛事</Link>}
        </>
      )}
      {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
      {error && !enrollment && <button type="button" className="btn-secondary" onClick={() => setRequest((value) => value + 1)}>重试</button>}
      {message && <p role="status" className="text-sm text-green-700">{message}</p>}
    </div>
  )
}

export default function ContestEnrollmentPage() {
  const { contestId } = useParams()
  if (!contestId) return null
  return (
    <section className="glass-card p-6 space-y-4">
      <h1 className="text-2xl font-bold">赛事邀请</h1>
      <ContestEnrollmentForm key={contestId} contestID={contestId} inviteRequired />
    </section>
  )
}
