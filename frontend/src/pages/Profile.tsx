import React, { useEffect, useMemo, useState } from 'react'
import { Link, Navigate, Outlet, useLocation, useMatch, useOutletContext, useParams } from 'react-router-dom'
import { useAuth } from '../context/AuthContext'
import ProfileChrome from '../components/profile/ProfileChrome'
import ProfilePanel from '../components/profile/ProfilePanel'
import SubmissionHeatmap from '../components/profile/SubmissionHeatmap'
import ContestHistory from '../components/profile/ContestHistory'
import AvatarUpload from '../components/upload/AvatarUpload'
import { UserProfile } from '../types/profile'
import { fetchUserProfile } from '../utils/profileApi'
import { formatRelativeTime, normalizeLink, parseProfilePreferences } from '../components/profile/profileUtils'

export function useProfilePage() {
  return useOutletContext<{ profile: UserProfile; setProfile: React.Dispatch<React.SetStateAction<UserProfile | null>> }>()
}

export function ProfileLayout() {
  const { username } = useParams<{ username?: string }>()
  const { user, isLoading, refreshUser } = useAuth()
  const location = useLocation()
  const isEditing = Boolean(useMatch('/profile/:username/edit'))
  const viewer = user?.username

  const [profile, setProfile] = useState<UserProfile | null>(null)
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  const [showAvatarModal, setShowAvatarModal] = useState(false)

  useEffect(() => {
    if (!username || isLoading) return
    let isActive = true
    setError('')
    setProfile(null)

    void fetchUserProfile(username).then(
      (data) => { if (isActive) setProfile(data) },
      (err: Error) => { if (isActive) setError(err.message || '加载资料失败') },
    )
    return () => { isActive = false }
  }, [username, viewer, isLoading, reload])

  useEffect(() => {
    if (!isEditing) setShowAvatarModal(false)
    if (!isEditing || !showAvatarModal) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setShowAvatarModal(false)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [isEditing, showAvatarModal])

  const handleFollowChange = (isFollowing: boolean, newCount?: number) => {
    setProfile((current) => {
      if (!current) return current
      return {
        ...current,
        is_following: isFollowing,
        is_followed_by: isFollowing ? true : current.is_followed_by,
        stats: {
          ...current.stats,
          followers_count:
            newCount !== undefined
              ? newCount
              : Math.max(current.stats.followers_count + (isFollowing ? 1 : -1), 0),
        },
      }
    })
  }

  if (isEditing && !isLoading && viewer?.toLowerCase() !== username?.toLowerCase()) {
    return viewer
      ? <Navigate to={`/profile/${viewer}/edit`} replace />
      : <Navigate to="/login" state={{ from: location }} replace />
  }

  const currentProfile = profile?.username.toLowerCase() === username?.toLowerCase() ? profile : null

  return (
    <ProfileChrome
      profile={currentProfile}
      currentView={isEditing ? 'edit' : 'profile'}
      onFollowChange={handleFollowChange}
      onAvatarEdit={isEditing ? () => setShowAvatarModal(true) : undefined}
    >
      {error ? (
        <ProfilePanel title="资料加载失败">
          <div className="space-y-3 rounded-[24px] border border-rose-100 bg-rose-50 px-5 py-4 text-sm text-rose-600">
            <p role="alert">{error}</p>
            <button type="button" className="btn-secondary" onClick={() => setReload((current) => current + 1)}>重试</button>
          </div>
        </ProfilePanel>
      ) : !currentProfile ? (
        <div className="space-y-6">
          <div className="h-[26rem] animate-pulse rounded-[28px] glass-card" />
          <div className="grid gap-6 lg:grid-cols-2">
            <div className="h-64 animate-pulse rounded-[28px] glass-card" />
            <div className="h-64 animate-pulse rounded-[28px] glass-card" />
          </div>
        </div>
      ) : (
        <div key={isEditing ? 'edit' : 'profile'} className="profile-view">
          <Outlet context={{ profile: currentProfile, setProfile }} />
        </div>
      )}

      {isEditing && showAvatarModal && currentProfile && (
        <div className="fixed inset-0 z-[140] flex items-center justify-center p-4">
          <button
            type="button"
            className="absolute inset-0 bg-slate-900/45 backdrop-blur-[2px]"
            onClick={() => setShowAvatarModal(false)}
            aria-label="关闭头像编辑弹窗"
          />
          <div className="relative w-full max-w-xl rounded-2xl border border-amber-100/80 bg-white/95 p-4 shadow-2xl">
            <div className="mb-3 flex items-center justify-between">
              <h3 className="text-base font-semibold text-slate-900">修改头像</h3>
              <button type="button" onClick={() => setShowAvatarModal(false)} className="btn-secondary !px-3 !py-2 text-xs">关闭</button>
            </div>
            <AvatarUpload
              currentAvatarUrl={currentProfile.avatar_url || user?.avatar_url}
              onUploadSuccess={(avatar_url) => {
                setProfile((current) => current && { ...current, avatar_url })
                setShowAvatarModal(false)
                void refreshUser?.()
              }}
            />
          </div>
        </div>
      )}
    </ProfileChrome>
  )
}

export const Profile: React.FC = () => {
  const { profile } = useProfilePage()
  const preferences = useMemo(() => parseProfilePreferences(profile?.preferences), [profile?.preferences])

  const publicLinks = useMemo(() => {
    if (!profile) return []

    return [
      profile.website_url
        ? { label: '个人网站', value: profile.website_url, href: normalizeLink(profile.website_url) }
        : null,
      preferences.github_url
        ? { label: 'GitHub', value: preferences.github_url, href: normalizeLink(preferences.github_url) }
        : null,
      ...(preferences.social_links || [])
        .filter((item) => item?.label && item?.url)
        .map((item) => ({
          label: item.label,
          value: item.url,
          href: normalizeLink(item.url),
        })),
    ].filter((item): item is { label: string; value: string; href: string } => Boolean(item))
  }, [preferences.github_url, preferences.social_links, profile])

  return (
        <div className="space-y-6">
          <ProfilePanel title="资料总览">
            <div className="space-y-6">
              <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
                <div className="rounded-2xl glass-soft px-4 py-4">
                  <div className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">总积分</div>
                  <div className="mt-2 text-3xl font-semibold text-slate-950">{profile?.score ?? 0}</div>
                </div>
                <div className="rounded-2xl glass-soft px-4 py-4">
                  <div className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">全站排名</div>
                  <div className="mt-2 text-3xl font-semibold text-sky-700">{profile?.rank_num ? `#${profile.rank_num}` : '-'}</div>
                </div>
                <div className="rounded-2xl glass-soft px-4 py-4">
                  <div className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">总解题</div>
                  <div className="mt-2 text-3xl font-semibold text-slate-950">{profile?.solved_count ?? 0}</div>
                </div>
                <div className="rounded-2xl glass-soft px-4 py-4">
                  <div className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">赛事参与</div>
                  <div className="mt-2 text-3xl font-semibold text-orange-600">{profile?.stats.contests_participated ?? 0}</div>
                </div>
              </div>

              <div className="grid gap-6 xl:grid-cols-[minmax(0,1.2fr),minmax(0,0.8fr)]">
                <section className="space-y-4">
                  <h3 className="text-sm font-semibold uppercase tracking-[0.22em] text-slate-400">资料摘要</h3>
                  {profile?.bio ? (
                    <div className="rounded-2xl glass-soft px-4 py-4 text-sm leading-7 text-slate-600">{profile.bio}</div>
                  ) : (
                    <div className="rounded-2xl border border-dashed border-slate-200/90 glass-soft px-4 py-6 text-sm text-slate-500">暂无个人简介</div>
                  )}

                  <div className="grid gap-3 sm:grid-cols-2">
                    <div className="rounded-2xl glass-soft px-4 py-4">
                      <div className="text-xs uppercase tracking-[0.22em] text-slate-400">注册时间</div>
                      <div className="mt-2 text-base font-semibold text-slate-950">{profile?.created_at ? new Date(profile.created_at).toLocaleDateString('zh-CN') : '暂无记录'}</div>
                    </div>
                    <div className="rounded-2xl glass-soft px-4 py-4">
                      <div className="text-xs uppercase tracking-[0.22em] text-slate-400">最近活跃</div>
                      <div className="mt-2 text-base font-semibold text-slate-950">{profile.online_status_hidden ? '未公开' : formatRelativeTime(profile.last_active_at)}</div>
                    </div>
                  </div>
                </section>

                <section className="space-y-4">
                  <h3 className="text-sm font-semibold uppercase tracking-[0.22em] text-slate-400">公开资料</h3>
                  {publicLinks.length > 0 ? (
                    <div className="space-y-3">
                      {publicLinks.map((item) => (
                        <a
                          key={`${item.label}-${item.href}`}
                          href={item.href}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="flex items-center justify-between gap-3 rounded-2xl glass-soft px-4 py-4 text-sm transition hover:border-slate-300 hover:bg-white"
                        >
                          <div className="min-w-0">
                            <div className="font-medium text-slate-950">{item.label}</div>
                            <div className="truncate text-slate-500">{item.value}</div>
                          </div>
                          <svg className="h-4 w-4 shrink-0 text-slate-400" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                            <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M14 5h5m0 0v5m0-5L10 14m-1 5H5a2 2 0 01-2-2v-4" />
                          </svg>
                        </a>
                      ))}
                    </div>
                  ) : (
                    <div className="rounded-[24px] border border-dashed border-slate-200/90 glass-soft px-4 py-8 text-center text-sm text-slate-500">
                      暂无公开链接
                    </div>
                  )}
                </section>
              </div>
            </div>
          </ProfilePanel>

          {profile.submission_activity ? (
            <SubmissionHeatmap activity={profile.submission_activity} />
          ) : (
            <ProfilePanel title="提交热力图">
              <p className="text-sm text-slate-500">提交活动未公开。</p>
            </ProfilePanel>
          )}

          {profile.team_memberships && profile.team_memberships.length > 0 && (
            <ProfilePanel title="队伍履历">
              <ul className="divide-y divide-gray-100">
                {profile.team_memberships.map(membership => (
                  <li key={membership.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm">
                    <Link to={`/team/${membership.team_id}`} className="font-semibold text-blue-700">{membership.team_name}</Link>
                    <span>{membership.role_in_team === 'leader' ? '队长' : '成员'}</span>
                    <span className="text-gray-600">
                      {new Date(membership.started_at).toLocaleString('zh-CN')} 至 {membership.ended_at ? new Date(membership.ended_at).toLocaleString('zh-CN') : '现在'}
                    </span>
                  </li>
                ))}
              </ul>
            </ProfilePanel>
          )}
          <ProfilePanel title="赛事履历">
            <ContestHistory key={profile.id} subject={{ username: profile.username }} embedded />
          </ProfilePanel>
        </div>
  )
}

export default Profile
