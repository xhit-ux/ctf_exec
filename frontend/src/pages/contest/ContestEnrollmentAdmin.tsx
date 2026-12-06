import React, { useEffect, useState } from 'react'
import {
  ContestEnrollmentPolicy, ContestInvitation, ContestParticipantItem, createContestInvitation, fetchContestInvitations, fetchContestParticipants,
  fetchContestReviewPolicy, revokeContestInvitation, reviewContestEnrollment, updateContestReviewPolicy,
} from '../../utils/contestApi'
import { fromUnknownError } from '../../utils/error'

const pageSize = 20
const labels: Record<string, string> = { pending: '待审核', approved: '已批准', rejected: '已拒绝' }

export default function ContestEnrollmentAdmin({ contestID }: { contestID: string }) {
  const [policy, setPolicy] = useState<ContestEnrollmentPolicy | null>(null)
  const [invitations, setInvitations] = useState<ContestInvitation[]>([])
  const [registrations, setRegistrations] = useState<ContestParticipantItem[]>([])
  const [invitePage, setInvitePage] = useState(1)
  const [registrationPage, setRegistrationPage] = useState(1)
  const [inviteTotal, setInviteTotal] = useState(0)
  const [registrationTotal, setRegistrationTotal] = useState(0)
  const [expires, setExpires] = useState('')
  const [uses, setUses] = useState('1')
  const [link, setLink] = useState('')
  const [reasons, setReasons] = useState<Record<string, string>>({})
  const [revision, setRevision] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let current = true
    const load = async () => {
      try {
        const [rules, invites, entries] = await Promise.all([
          fetchContestReviewPolicy(contestID),
          fetchContestInvitations(contestID, invitePage),
          fetchContestParticipants(contestID, registrationPage, pageSize),
        ])
        if (!current) return
        setPolicy(rules)
        setInvitations(invites.items)
        setInviteTotal(invites.total)
        setRegistrations(entries.items)
        setRegistrationTotal(entries.total)
      } catch (err) {
        if (current) setError(fromUnknownError(err, '加载报名管理失败'))
      }
    }
    void load()
    return () => { current = false }
  }, [contestID, invitePage, registrationPage, revision])

  const run = async (action: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try {
      await action()
      setRevision((value) => value + 1)
    } catch (err) {
      setError(fromUnknownError(err, '更新报名管理失败'))
    } finally {
      setBusy(false)
    }
  }

  const create = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    await run(async () => {
      const { code } = await createContestInvitation(contestID, Number(uses), new Date(expires).toISOString())
      const url = new URL(`/contest/${contestID}/enroll`, window.location.origin)
      url.hash = new URLSearchParams({ invite: code }).toString()
      setLink(url.toString())
      setInvitePage(1)
    })
  }

  return (
    <div className="space-y-6">
      {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
      {policy !== null && (
        <form className="flex flex-wrap items-end gap-3 glass-soft p-4" onSubmit={(event) => {
          event.preventDefault()
          void run(() => updateContestReviewPolicy(contestID, policy))
        }}>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={policy.review_required} disabled={busy}
              onChange={(event) => setPolicy({ ...policy, review_required: event.target.checked })} />
            新报名需要人工审核
          </label>
          <label className="text-sm">报名容量，0 表示不限
            <input className="glass-input mt-1 block" type="number" min={0} step={1} value={policy.max_entries} disabled={busy}
              onChange={(event) => setPolicy({ ...policy, max_entries: Number(event.target.value) })} />
          </label>
          <button className="btn-primary disabled:opacity-50" disabled={busy}>保存报名设置</button>
        </form>
      )}
      <section className="glass-soft p-4 space-y-3">
        <h3 className="font-semibold">赛事邀请</h3>
        <form className="flex flex-wrap items-end gap-3" onSubmit={(event) => void create(event)}>
          <label className="block text-sm">到期时间<input className="glass-input block" type="datetime-local" value={expires} onChange={(event) => setExpires(event.target.value)} required /></label>
          <label className="block text-sm">可使用次数<input className="glass-input block" type="number" min={1} step={1} value={uses} onChange={(event) => setUses(event.target.value)} required /></label>
          <button className="btn-primary disabled:opacity-50" disabled={busy}>创建邀请</button>
        </form>
        {link && <label className="block text-sm">邀请链接<input className="glass-input block w-full" readOnly value={link} onFocus={(event) => event.currentTarget.select()} /></label>}
        <ul className="space-y-2">
          {invitations.map((invitation) => {
            const revoked = Boolean(invitation.revoked_at)
            return (
              <li key={invitation.id} className="flex flex-wrap justify-between gap-2 border-b py-2 text-sm">
                <span>到期 {new Date(invitation.expires_at).toLocaleString('zh-CN')}，剩余 {invitation.uses_remaining} 次</span>
                {revoked ? <span>已撤销</span> : <button type="button" className="btn-secondary" disabled={busy} onClick={() => void run(() => revokeContestInvitation(contestID, invitation.id))}>撤销邀请</button>}
              </li>
            )
          })}
        </ul>
        {inviteTotal > pageSize && (
          <div className="flex gap-2">
            <button type="button" className="btn-secondary" disabled={invitePage <= 1} onClick={() => setInvitePage((page) => page - 1)}>上一页邀请</button>
            <button type="button" className="btn-secondary" disabled={invitePage * pageSize >= inviteTotal} onClick={() => setInvitePage((page) => page + 1)}>下一页邀请</button>
          </div>
        )}
      </section>
      <section className="glass-soft p-4 space-y-3">
        <h3 className="font-semibold">报名审核</h3>
        {registrations.length === 0 && <p className="text-sm">暂无报名记录</p>}
        <ul className="space-y-2">
          {registrations.map((entry) => (
            <li key={entry.id} className="flex flex-wrap items-center gap-3 border-b py-2 text-sm">
              <span className="font-semibold">{entry.team_name || entry.display_name || entry.username || entry.id}</span>
              <span>{labels[entry.status] || entry.status}</span>
              {entry.status === 'pending' && (
                <>
                  <input aria-label="审核原因" placeholder="审核原因" className="glass-input" value={reasons[entry.id] || ''} onChange={(event) => {
                    const value = event.target.value
                    setReasons((previous) => ({ ...previous, [entry.id]: value }))
                  }} />
                  <button type="button" className="btn-primary disabled:opacity-50" disabled={busy || !reasons[entry.id]?.trim()} onClick={() => void run(() => reviewContestEnrollment(contestID, entry.id, 'approved', reasons[entry.id]))}>批准</button>
                  <button type="button" className="btn-secondary disabled:opacity-50" disabled={busy || !reasons[entry.id]?.trim()} onClick={() => void run(() => reviewContestEnrollment(contestID, entry.id, 'rejected', reasons[entry.id]))}>拒绝</button>
                </>
              )}
            </li>
          ))}
        </ul>
        {registrationTotal > pageSize && (
          <div className="flex gap-2">
            <button type="button" className="btn-secondary" disabled={registrationPage <= 1} onClick={() => setRegistrationPage((page) => page - 1)}>上一页报名</button>
            <button type="button" className="btn-secondary" disabled={registrationPage * pageSize >= registrationTotal} onClick={() => setRegistrationPage((page) => page + 1)}>下一页报名</button>
          </div>
        )}
      </section>
    </div>
  )
}
