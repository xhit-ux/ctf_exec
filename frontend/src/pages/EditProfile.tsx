import React, { useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useAuth } from '../context/AuthContext'
import ProfilePanel from '../components/profile/ProfilePanel'
import { UpdateProfileRequest } from '../types/profile'
import { confirmEmailChange, fetchUserProfile, sendEmailChangeCode, updateProfile } from '../utils/profileApi'
import { parseProfilePreferences } from '../components/profile/profileUtils'
import { useProfilePage } from './Profile'

type FormField = HTMLInputElement | HTMLTextAreaElement

const INPUT_CLASS =
  'glass-input w-full rounded-2xl px-4 py-3 text-sm text-slate-900 placeholder:text-slate-400'

function EmailChangeForm({ onCancel, onSaved }: { onCancel: () => void; onSaved: (email: string) => void }) {
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [sent, setSent] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const submit = async (event: React.FormEvent) => {
    event.preventDefault()
    setBusy(true)
    setError('')
    const address = email.trim().toLowerCase()
    try {
      if (sent) {
        await confirmEmailChange(address, code)
        onSaved(address)
      } else {
        await sendEmailChangeCode(address, password)
        setPassword('')
        setSent(true)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : '更换邮箱失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <ProfilePanel title="更换邮箱">
      <form id="email-change" onSubmit={submit} className="space-y-4">
        <label className="block space-y-2 text-sm text-slate-700">
          <span>新邮箱</span>
          <input type="email" value={email} onChange={(event) => setEmail(event.target.value)}
            readOnly={sent} required maxLength={254} autoComplete="email" autoFocus className={INPUT_CLASS} />
        </label>
        {sent ? (
          <label className="block space-y-2 text-sm text-slate-700">
            <span>新邮箱收到的验证码</span>
            <input value={code} onChange={(event) => setCode(event.target.value)} required
              pattern="[0-9]{6}" maxLength={6} inputMode="numeric" autoComplete="one-time-code" className={INPUT_CLASS} />
          </label>
        ) : (
          <label className="block space-y-2 text-sm text-slate-700">
            <span>当前密码</span>
            <input type="password" value={password} onChange={(event) => setPassword(event.target.value)}
              required autoComplete="current-password" className={INPUT_CLASS} />
          </label>
        )}
        {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
        <div className="flex flex-wrap gap-3">
          <button type="submit" disabled={busy} className="rounded-xl bg-slate-900 px-4 py-2 text-sm text-white disabled:opacity-60">
            {busy ? '处理中' : sent ? '确认更换' : '发送验证码'}
          </button>
          {sent && (
            <button type="button" disabled={busy} onClick={() => { setCode(''); setError(''); setSent(false) }}
              className="rounded-xl border border-slate-300 px-4 py-2 text-sm">重新申请验证码</button>
          )}
          <button type="button" disabled={busy} onClick={onCancel}
            className="rounded-xl border border-slate-300 px-4 py-2 text-sm">取消</button>
        </div>
      </form>
    </ProfilePanel>
  )
}

export const EditProfile: React.FC = () => {
  const { refreshUser } = useAuth()
  const { profile, setProfile } = useProfilePage()
  const navigate = useNavigate()
  const profilePath = `/profile/${profile.username}`

  const [saving, setSaving] = useState(false)
  const [showEmailChange, setShowEmailChange] = useState(false)
  const [emailChanged, setEmailChanged] = useState(false)
  const [error, setError] = useState('')
  const editing = useRef(false)

  const [formData, setFormData] = useState<UpdateProfileRequest>(() => {
    const prefs = parseProfilePreferences(profile.preferences)
    return {
      display_name: profile.display_name || '',
      email: profile.email || '',
      bio: profile.bio || '',
      website_url: profile.website_url || '',
      organization: profile.organization || '',
      country: profile.country || '',
      email_public: prefs.email_public || false,
      activity_public: prefs.activity_public,
      hide_online_status: prefs.hide_online_status,
      github_url: prefs.github_url || '',
      social_links: prefs.social_links || [],
    }
  })

  useEffect(() => {
    editing.current = true
    return () => { editing.current = false }
  }, [])

  const handleChange = (event: React.ChangeEvent<FormField>) => {
    const { name, value } = event.target
    setFormData((current) => ({ ...current, [name]: value }))
  }

  const handleToggle = (event: React.ChangeEvent<HTMLInputElement>) => {
    const { name, checked } = event.target
    setFormData((current) => ({ ...current, [name]: checked }))
  }

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault()
    setSaving(true)
    setError('')

    try {
      await updateProfile(formData)
    } catch (err) {
      setError(err instanceof Error ? err.message : '保存失败')
      setSaving(false)
      return
    }
    void refreshUser?.()
    try {
      const updated = await fetchUserProfile(profile.username)
      if (editing.current) {
        setProfile(updated)
        navigate(profilePath, { replace: true })
      }
    } catch {
      setError('资料已保存，暂时无法读取更新后的资料。')
      setSaving(false)
    }
  }

  const completionStats = useMemo(() => {
    const filled = [
      formData.display_name,
      formData.email,
      formData.bio,
      formData.website_url,
      formData.organization,
      formData.country,
      formData.github_url,
    ].filter((item) => item && item.trim()).length

    return {
      filled,
      total: 7,
    }
  }, [formData])

  return (
    <>
        <form onSubmit={handleSubmit} className="space-y-6">
          {profile.profile_locked_until && (
            <p className="rounded-2xl bg-amber-50 px-5 py-4 text-sm text-amber-900">
              参赛期间公开资料和头像已锁定，预计于 {new Date(profile.profile_locked_until).toLocaleString('zh-CN')} 解锁。更换邮箱不受影响。
            </p>
          )}
          <div className="grid gap-4 md:grid-cols-3">
            <div className="rounded-[24px] glass-card px-5 py-5">
              <div className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">资料完成度</div>
              <div className="mt-3 text-3xl font-semibold text-slate-950">
                {completionStats.filled}/{completionStats.total}
              </div>
              <div className="mt-2 text-sm text-slate-500">已填写的基础资料字段</div>
            </div>
            <div className="rounded-[24px] glass-card px-5 py-5">
              <div className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">粉丝可见</div>
              <div className="mt-3 text-3xl font-semibold text-slate-950">{formData.email_public ? '开启' : '关闭'}</div>
              <div className="mt-2 text-sm text-slate-500">邮箱公开状态会同步影响主页资料区</div>
            </div>
            <div className="rounded-[24px] glass-card px-5 py-5">
              <div className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">保存去向</div>
              <div className="mt-3 text-3xl font-semibold text-slate-950">@{profile.username}</div>
              <div className="mt-2 text-sm text-slate-500">保存后会直接回到你的个人主页</div>
            </div>
          </div>

          {error && (
            <div className="rounded-[24px] border border-rose-100 bg-rose-50 px-5 py-4 text-sm text-rose-600">{error}</div>
          )}

          <ProfilePanel
            title="基础资料"
          >
            <div className="grid gap-5 lg:grid-cols-2">
              <div className="space-y-2">
                <label className="text-sm font-medium text-slate-700">显示名称</label>
                <input
                  type="text"
                  name="display_name"
                  value={formData.display_name}
                  onChange={handleChange}
                  required
                  className={INPUT_CLASS}
                  placeholder="想让别人如何称呼你"
                />
              </div>

              <div className="space-y-2">
                <label htmlFor="profile-email" className="text-sm font-medium text-slate-700">电子邮箱</label>
                <input
                  id="profile-email"
                  type="email"
                  name="email"
                  value={formData.email}
                  readOnly
                  className={INPUT_CLASS}
                  placeholder="尚未设置邮箱"
                />
                <button type="button" aria-expanded={showEmailChange} aria-controls={showEmailChange ? 'email-change' : undefined}
                  onClick={() => { setEmailChanged(false); setShowEmailChange((current) => !current) }}
                  className="text-sm font-medium text-blue-700 underline">更换邮箱</button>
                {emailChanged && <p role="status" className="text-sm text-emerald-700">邮箱已更换</p>}
              </div>

              <div className="space-y-2 lg:col-span-2">
                <label className="text-sm font-medium text-slate-700">个人简介</label>
                <textarea
                  name="bio"
                  value={formData.bio}
                  onChange={handleChange}
                  rows={5}
                  maxLength={200}
                  className={`${INPUT_CLASS} resize-none`}
                  placeholder="介绍一下你的方向、兴趣或最近在做什么"
                />
                <div className="text-right text-xs text-slate-400">{formData.bio.length} / 200</div>
              </div>
            </div>
          </ProfilePanel>

          <ProfilePanel
            title="补充信息"
            description="这些内容会出现在 sidebar 和概览面板里，帮助资料页更完整。"
          >
            <div className="grid gap-5 lg:grid-cols-2">
              <div className="space-y-2">
                <label className="text-sm font-medium text-slate-700">组织 / 学校</label>
                <input
                  type="text"
                  name="organization"
                  value={formData.organization}
                  onChange={handleChange}
                  className={INPUT_CLASS}
                  placeholder="Example University"
                />
              </div>

              <div className="space-y-2">
                <label className="text-sm font-medium text-slate-700">所在地区</label>
                <input
                  type="text"
                  name="country"
                  value={formData.country}
                  onChange={handleChange}
                  className={INPUT_CLASS}
                  placeholder="CN / US / Singapore"
                />
              </div>

              <div className="space-y-2">
                <label className="text-sm font-medium text-slate-700">个人网站</label>
                <input
                  type="url"
                  name="website_url"
                  value={formData.website_url}
                  onChange={handleChange}
                  className={INPUT_CLASS}
                  placeholder="https://..."
                />
              </div>

              <div className="space-y-2">
                <label className="text-sm font-medium text-slate-700">GitHub</label>
                <input
                  type="url"
                  name="github_url"
                  value={formData.github_url}
                  onChange={handleChange}
                  className={INPUT_CLASS}
                  placeholder="https://github.com/..."
                />
              </div>
            </div>
          </ProfilePanel>

          <ProfilePanel
            title="隐私设置"
          >
            <label className="flex cursor-pointer items-start gap-4 rounded-[24px] glass-soft px-4 py-4 transition hover:border-slate-300 hover:bg-white">
              <div className="relative mt-0.5">
                <input
                  type="checkbox"
                  name="email_public"
                  checked={formData.email_public}
                  onChange={handleToggle}
                  className="sr-only"
                />
                <div className={`h-6 w-11 rounded-full transition ${formData.email_public ? 'bg-slate-950' : 'bg-slate-300'}`}></div>
                <div
                  className={`absolute left-1 top-1 h-4 w-4 rounded-full bg-white transition ${
                    formData.email_public ? 'translate-x-5' : ''
                  }`}
                ></div>
              </div>
              <div>
                <div className="text-sm font-medium text-slate-950">公开邮箱地址</div>
                <div className="mt-1 text-sm leading-6 text-slate-500">
                  开启后，其他用户可以在你的资料侧栏中看到邮箱信息。
                </div>
              </div>
            </label>
            <label className="mt-3 flex items-center gap-3 rounded-2xl glass-soft px-4 py-3 text-sm">
              <input type="checkbox" name="activity_public" checked={formData.activity_public} onChange={handleToggle} />
              公开提交热力图
            </label>
            <label className="mt-3 flex items-center gap-3 rounded-2xl glass-soft px-4 py-3 text-sm">
              <input type="checkbox" name="hide_online_status" checked={formData.hide_online_status} onChange={handleToggle} />
              隐藏在线状态和最近活跃时间
            </label>
          </ProfilePanel>

          <div className="sticky bottom-4 z-10 flex justify-end">
            <div className="flex w-full items-center justify-between gap-4 rounded-[24px] glass-card px-5 py-4 sm:w-auto">
              <button
                type="button"
                onClick={() => navigate(profilePath, { replace: true })}
                disabled={saving}
                className="btn-secondary rounded-full disabled:opacity-60"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={saving}
                className="btn-primary rounded-full disabled:cursor-not-allowed disabled:opacity-70"
              >
                {saving ? '保存中...' : '保存更改'}
              </button>
            </div>
          </div>
        </form>
        {showEmailChange && (
          <EmailChangeForm onCancel={() => setShowEmailChange(false)} onSaved={(email) => {
            setFormData((current) => ({ ...current, email }))
            setProfile((current) => current && { ...current, email })
            setShowEmailChange(false)
            setEmailChanged(true)
          }} />
        )}
    </>
  )
}

export default EditProfile
