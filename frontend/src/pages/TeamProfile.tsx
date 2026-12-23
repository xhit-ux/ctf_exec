import React, { useState, useEffect } from 'react'
import { useParams, Link, useNavigate } from 'react-router-dom'
import { useAuth } from '../context/AuthContext'
import ContestHistory from '../components/profile/ContestHistory'
import TeamCaptainTransferButton from '../components/TeamCaptainTransferButton'
import ProblemMarkdown from '../components/problem/ProblemMarkdown'
import { apiUrl, staticUrl } from '../utils/api'
import { apiFetch } from '../utils/authClient'
import { fromUnknownError, readSafeErrorMessage } from '../utils/error'

interface TeamMember {
    id: string
    username: string
    display_name: string
    avatar_url: string
    score: number
    solved_count: number
    role_in_team: string
}

interface Team {
    id: string
    name: string
    leader_id: string
    score: number
    solved_count: number
    created_at: string
    dissolved_at?: string
    can_reactivate?: boolean
    introduction: string
    introduction_revision: number
    can_edit_introduction?: boolean
    profile_locked_until?: string
    members?: TeamMember[]
    membership_history?: TeamMemberPeriod[]
}

interface TeamMemberPeriod {
    id: string
    username?: string
    display_name: string
    role_in_team: string
    started_at: string
    ended_at: string | null
}

export default function TeamProfile() {
    const { id: teamId } = useParams<{ id: string }>()
    const { user } = useAuth()
    const navigate = useNavigate()

    const [team, setTeam] = useState<Team | null>(null)
    const [loading, setLoading] = useState(true)
    const [isEditing, setIsEditing] = useState(false)
    const [editName, setEditName] = useState('')
    const [activationOpen, setActivationOpen] = useState(false)
    const [activationName, setActivationName] = useState('')
    const [introductionDraft, setIntroductionDraft] = useState<{ teamID: string; revision: number; text: string } | null>(null)
    const [isProcessing, setIsProcessing] = useState(false)
    const [message, setMessage] = useState({ type: '', text: '' })

    const fetchTeam = async () => {
        setLoading(true)
        try {
            const response = await apiFetch(apiUrl(`/api/teams/public?id=${teamId}`), undefined, {
                disableRetry401: true,
            })
            if (response.ok) {
                const data = await response.json()
                setTeam(data)
                setEditName(data.name)
            } else {
                setTeam(null)
            }
        } catch (err) {
            console.error('Failed to fetch team profile:', err)
        } finally {
            setLoading(false)
        }
    }

    useEffect(() => {
        fetchTeam()
    }, [teamId, user?.id])

    const handleUpdateIntroduction = async (event: React.FormEvent) => {
        event.preventDefault()
        if (!team || introductionDraft?.teamID !== team.id) return
        setIsProcessing(true)
        setMessage({ type: '', text: '' })
        try {
            const response = await apiFetch(apiUrl(`/api/teams/${team.id}/introduction`), {
                method: 'PUT',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ introduction: introductionDraft.text, revision: introductionDraft.revision }),
            })
            if (response.ok) {
                setIntroductionDraft(null)
                setMessage({ type: 'success', text: '队伍介绍已更新' })
                await fetchTeam()
            } else {
                setMessage({ type: 'error', text: await readSafeErrorMessage(response, '保存队伍介绍失败') })
            }
        } catch (error) {
            setMessage({ type: 'error', text: fromUnknownError(error, '保存队伍介绍失败') })
        } finally {
            setIsProcessing(false)
        }
    }

    const handleReactivateTeam = async (event: React.FormEvent) => {
        event.preventDefault()
        if (!team) return
        setIsProcessing(true)
        setMessage({ type: '', text: '' })
        try {
            const response = await apiFetch(apiUrl(`/api/teams/${team.id}/reactivate`), {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ name: activationName.trim() }),
            })
            if (response.ok) {
                navigate('/team')
            } else {
                setMessage({ type: 'error', text: await readSafeErrorMessage(response, '重新激活队伍失败') })
            }
        } catch (error) {
            setMessage({ type: 'error', text: fromUnknownError(error, '重新激活队伍失败') })
        } finally {
            setIsProcessing(false)
        }
    }

    const handleUpdateName = async (e: React.FormEvent) => {
        e.preventDefault()
        if (!editName || editName === team?.name) {
            setIsEditing(false)
            return
        }
        setIsProcessing(true)
        setMessage({ type: '', text: '' })

        try {
            const response = await apiFetch(apiUrl('/api/teams/update'), {
                method: 'PUT',
                headers: {
                    'Content-Type': 'application/json',
                },
                body: JSON.stringify({ name: editName })
            })

            if (response.ok) {
                setMessage({ type: 'success', text: '团队名称已更新' })
                if (team) setTeam({ ...team, name: editName })
                setIsEditing(false)
            } else {
                setMessage({ type: 'error', text: await readSafeErrorMessage(response, '更新失败，请稍后重试') })
            }
        } catch (err) {
            setMessage({ type: 'error', text: fromUnknownError(err, '网络异常，请稍后重试') })
        } finally {
            setIsProcessing(false)
        }
    }

    const handleKickMember = async (memberId: string, memberName: string) => {
        if (!window.confirm(`确定要将成员 "${memberName}" 移出队伍吗？`)) return
        setIsProcessing(true)

        try {
            const response = await apiFetch(apiUrl('/api/teams/kick'), {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                },
                body: JSON.stringify({ user_id: memberId })
            })

            if (response.ok) {
                setMessage({ type: 'success', text: `已移除成员 ${memberName}` })
                fetchTeam() // 重新获取成员列表
            } else {
                alert(await readSafeErrorMessage(response, '移除失败，请稍后重试'))
            }
        } catch (err) {
            alert(fromUnknownError(err, '网络异常，请稍后重试'))
        } finally {
            setIsProcessing(false)
        }
    }

    if (loading) return <div className="p-10 text-center text-gray-500 italic">正在加载团队资料...</div>

    if (!team) {
        return (
            <div className="p-10 text-center text-gray-500">
                <p className="mb-4">未找到该团队信息</p>
                <Link to="/scoreboard" className="text-blue-600 hover:underline">返回排行榜</Link>
            </div>
        )
    }

    const isLeader = !team.dissolved_at && user?.id === team.leader_id
    const canChangeLeader = !team.dissolved_at && (isLeader || user?.role === 'site_admin' || user?.role === 'root')
    const members = team.members ?? []
    const currentDraft = introductionDraft?.teamID === team.id ? introductionDraft : null

    return (
        <div className="max-w-6xl mx-auto space-y-8 p-4 lg:p-8">
            <div className="glass-card rounded-2xl overflow-hidden">
                <div className="h-auto sm:h-48 bg-white/30 p-6 sm:p-8 relative border-b border-amber-100/70">
                    <div className="flex flex-col sm:flex-row justify-between sm:items-start items-center text-rose-950 gap-6 sm:gap-0">
                        <div className="space-y-3 w-full sm:w-auto flex flex-col items-center sm:items-start text-center sm:text-left">
                            {isEditing ? (
                                <form onSubmit={handleUpdateName} className="flex flex-wrap items-center justify-center sm:justify-start gap-2">
                                    <input
                                        type="text"
                                        value={editName}
                                        onChange={(e) => setEditName(e.target.value)}
                                        className="text-2xl sm:text-3xl font-black glass-input rounded px-2 py-1 transition text-rose-950 placeholder-rose-950/50 w-[200px] sm:w-auto text-center sm:text-left"
                                        autoFocus
                                    />
                                    <button
                                        type="submit"
                                        disabled={isProcessing}
                                        className="btn-primary"
                                    >
                                        保存
                                    </button>
                                    <button
                                        type="button"
                                        onClick={() => setIsEditing(false)}
                                        className="text-rose-900/80 hover:text-rose-950 text-sm font-bold px-2"
                                    >
                                        取消
                                    </button>
                                </form>
                            ) : (
                                <div className="flex flex-col sm:flex-row items-center gap-3">
                                    <h1 className="text-3xl sm:text-4xl font-black tracking-tight">{team.name}</h1>
                                    {team.dissolved_at && <span className="glass-soft px-3 py-1 text-sm font-semibold">已解散</span>}
                                    {isLeader && !team.profile_locked_until && (
                                        <button
                                            onClick={() => setIsEditing(true)}
                                            className="px-2 py-1 glass-soft rounded text-xs font-bold transition flex items-center gap-1 mt-2 sm:mt-0"
                                        >
                                            <svg className="w-3 h-3" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                                                <path strokeLinecap="round" strokeLinejoin="round" strokeWidth="2" d="M11 5H6a2 2 0 00-2 2v11a2 2 0 002 2h11a2 2 0 002-2v-5m-1.414-9.414a2 2 0 112.828 2.828L11.828 15H9v-2.828l8.586-8.586z" />
                                            </svg>
                                            修改名称
                                        </button>
                                    )}
                                </div>
                            )}
                            <div className="flex flex-wrap justify-center sm:justify-start items-center gap-4 text-rose-900/80">
                                <div className="text-sm font-bold glass-soft px-3 py-1 rounded-full">
                                    成员数: {members.length} / 5
                                </div>
                            </div>
                        </div>

                        <div className="w-full sm:w-auto text-center sm:text-right mt-2 sm:mt-0">
                            <div className="glass-soft rounded-2xl p-4 inline-block w-full sm:w-auto">
                                <p className="text-4xl font-black leading-none mb-1 text-rose-950">{team.score}</p>
                                <p className="text-[10px] font-black uppercase tracking-widest opacity-60 text-rose-900">团队总积分</p>
                            </div>
                        </div>
                    </div>
                </div>

                <div className="p-8">
                    {message.text && (
                        <div className={`mb-8 p-4 rounded-xl flex items-center gap-3 border ${message.type === 'success' ? 'bg-green-50 text-green-700 border-green-100' : 'bg-red-50 text-red-700 border-red-100'
                            }`}>
                            <span>{message.text}</span>
                        </div>
                    )}

                    {team.can_reactivate && (activationOpen ? (
                        <form onSubmit={handleReactivateTeam} className="mb-8 flex flex-wrap items-end gap-3">
                            <label className="text-sm">
                                队伍名称（原名被占用时填写）
                                <input value={activationName} onChange={event => setActivationName(event.target.value)} placeholder={team.name} className="glass-input" />
                            </label>
                            <button type="submit" disabled={isProcessing} className="btn-primary">确认重新激活</button>
                            <button type="button" disabled={isProcessing} onClick={() => setActivationOpen(false)} className="btn-secondary">取消</button>
                        </form>
                    ) : (
                        <button type="button" onClick={() => setActivationOpen(true)} className="btn-primary mb-8">重新激活队伍</button>
                    ))}

                    {team.profile_locked_until && (
                        <p className="mb-6 text-sm text-gray-600">
                            参赛资料锁定至 {new Date(team.profile_locked_until).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai' })}（北京时间）。
                        </p>
                    )}

                    <section className="mb-8 space-y-4">
                        <div className="flex items-center justify-between gap-3">
                            <h2 className="font-bold text-gray-900">队伍介绍</h2>
                            {team.can_edit_introduction && !currentDraft && (
                                <button type="button" className="btn-secondary" disabled={isProcessing} onClick={() => {
                                    setIntroductionDraft({ teamID: team.id, revision: team.introduction_revision, text: team.introduction })
                                }}>编辑介绍</button>
                            )}
                        </div>
                        {team.can_edit_introduction && currentDraft ? (
                            <form onSubmit={handleUpdateIntroduction} className="space-y-3">
                                <label className="block text-sm">
                                    队伍介绍（Markdown）
                                    <textarea rows={6} className="glass-input mt-1 w-full" value={currentDraft.text} onChange={event => setIntroductionDraft({ ...currentDraft, text: event.target.value })} />
                                </label>
                                <div className="flex gap-2">
                                    <button type="submit" className="btn-primary" disabled={isProcessing || currentDraft.text === team.introduction}>保存</button>
                                    <button type="button" className="btn-secondary" disabled={isProcessing} onClick={() => setIntroductionDraft(null)}>取消</button>
                                </div>
                            </form>
                        ) : (
                            <ProblemMarkdown source={team.introduction ?? ''} emptyText="暂无队伍介绍" skipHtml />
                        )}
                    </section>

                    <div className="grid grid-cols-1 md:grid-cols-3 gap-8">
                        <div className="md:col-span-2">
                            <h3 className="text-xs font-black text-gray-400 uppercase tracking-widest mb-6">团队成员</h3>
                            <div className="grid grid-cols-1 gap-4">
                                {members.map((member) => (
                                    <div key={member.id} className="flex items-center gap-4 p-5 glass-soft rounded-2xl hover:border-amber-200 transition-colors group">
                                        <div className="relative">
                                            <div className="w-14 h-14 rounded-2xl overflow-hidden bg-white border border-gray-200 shadow-sm">
                                                {member.avatar_url ? (
                                                    <img src={staticUrl(member.avatar_url)} alt={member.username} className="w-full h-full object-cover" />
                                                ) : (
                                                    <div className="w-full h-full flex items-center justify-center font-bold text-blue-500 bg-blue-50 text-xl">
                                                        {member.username[0].toUpperCase()}
                                                    </div>
                                                )}
                                            </div>
                                            {member.id === team.leader_id && (
                                                <div className="absolute -top-1 -right-1 w-5 h-5 bg-yellow-400 text-yellow-900 rounded-full flex items-center justify-center border-2 border-white" title="队长">
                                                    <svg className="w-3 h-3" fill="currentColor" viewBox="0 0 20 20">
                                                        <path d="M9.049 2.927c.3-.921 1.603-.921 1.902 0l1.07 3.292a1 1 0 00.95.69h3.462c.969 0 1.371 1.24.588 1.81l-2.8 2.034a1 1 0 00-.364 1.118l1.07 3.292c.3.921-.755 1.688-1.54 1.118l-2.8-2.034a1 1 0 00-1.175 0l-2.8 2.034c-.784.57-1.838-.197-1.539-1.118l1.07-3.292a1 1 0 00-.364-1.118L2.98 8.72c-.783-.57-.38-1.81.588-1.81h3.461a1 1 0 00.951-.69l1.07-3.292z" />
                                                    </svg>
                                                </div>
                                            )}
                                        </div>
                                        <div className="flex-1 min-w-0">
                                            <div className="flex items-center gap-2">
                                                <Link to={`/profile/${member.username}`} className="font-bold text-gray-900 truncate hover:text-blue-600 transition">
                                                    {member.display_name || member.username}
                                                </Link>
                                                {member.role_in_team === 'leader' && (
                                                    <span className="px-1.5 py-0.5 bg-yellow-100 text-yellow-700 text-[10px] font-black uppercase rounded">队长</span>
                                                )}
                                            </div>
                                            <p className="text-xs text-gray-500 font-medium">@{member.username}</p>
                                        </div>
                                        <div className="text-right flex items-center gap-6">
                                            <div>
                                                <p className="text-lg font-black text-blue-600">{member.score}</p>
                                                <p className="text-[10px] font-bold text-gray-400 uppercase">贡献积分</p>
                                            </div>

                                            {canChangeLeader && member.id !== team.leader_id && (
                                                <TeamCaptainTransferButton
                                                    teamID={team.id}
                                                    memberID={member.id}
                                                    memberName={member.display_name || member.username}
                                                    isCaptain={isLeader}
                                                    isProcessing={isProcessing}
                                                    setIsProcessing={setIsProcessing}
                                                    setMessage={setMessage}
                                                    onChanged={fetchTeam}
                                                />
                                            )}
                                            {isLeader && member.id !== user?.id && (
                                                <button
                                                    onClick={() => handleKickMember(member.id, member.display_name || member.username)}
                                                    disabled={isProcessing}
                                                    className="flex items-center gap-1 px-2 py-1 bg-red-50 text-red-500 hover:bg-red-100 rounded text-[10px] font-black uppercase transition-all"
                                                    title="移出队伍"
                                                >
                                                    <svg className="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                                                        <path strokeLinecap="round" strokeLinejoin="round" strokeWidth="2" d="M13 7a4 4 0 11-8 0 4 4 0 018 0zM9 14a6 6 0 00-6 6v1h12v-1a6 6 0 00-6-6zM21 12h-6" />
                                                    </svg>
                                                    踢出
                                                </button>
                                            )}
                                        </div>
                                    </div>
                                ))}
                            </div>
                        </div>

                        <div className="space-y-6">
                            <div className="glass-soft rounded-2xl p-6">
                                <h3 className="text-xs font-black text-gray-400 uppercase tracking-widest mb-4">解题战报</h3>
                                <div className="space-y-4">
                                    <div className="flex justify-between items-center glass-soft p-3 rounded-xl">
                                        <span className="text-sm font-medium text-gray-500">累计解题</span>
                                        <span className="text-lg font-black text-gray-900">{team.solved_count}</span>
                                    </div>
                                    <div className="flex justify-between items-center glass-soft p-3 rounded-xl">
                                        <span className="text-sm font-medium text-gray-500">人均贡献</span>
                                        <span className="text-lg font-black text-blue-600">
                                            {(team.score / (members.length || 1)).toFixed(1)}
                                        </span>
                                    </div>
                                </div>
                            </div>

                            <div className="flex items-center gap-3 p-4 glass-soft rounded-2xl border-amber-100/50">
                                <div className="p-2 bg-blue-100 text-blue-600 rounded-xl">
                                    <svg className="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                                        <path strokeLinecap="round" strokeLinejoin="round" strokeWidth="2" d="M8 7V3m8 4V3m-9 8h10M5 21h14a2 2 0 002-2V7a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z" />
                                    </svg>
                                </div>
                                <div>
                                    <p className="text-[10px] text-gray-400 font-black uppercase">创建于</p>
                                    <p className="text-sm font-bold text-gray-900">
                                        {new Date(team.created_at).toLocaleDateString('zh-CN', {
                                            year: 'numeric',
                                            month: '2-digit',
                                            day: '2-digit'
                                        })}
                                    </p>
                                </div>
                            </div>
                        </div>
                    </div>
                </div>
            </div>

            {team.membership_history && team.membership_history.length > 0 && (
                <section className="glass-card p-6">
                    <h2 className="mb-4 font-bold text-gray-900">成员履历</h2>
                    <ul className="divide-y divide-gray-100">
                        {team.membership_history.map(period => (
                            <li key={period.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-sm">
                                {period.username
                                    ? <Link to={`/profile/${period.username}`} className="font-semibold text-blue-700">{period.display_name}</Link>
                                    : <span className="font-semibold">{period.display_name}</span>}
                                <span>{period.role_in_team === 'leader' ? '队长' : '成员'}</span>
                                <span className="text-gray-600">
                                    {new Date(period.started_at).toLocaleString('zh-CN')} 至 {period.ended_at ? new Date(period.ended_at).toLocaleString('zh-CN') : '现在'}
                                </span>
                            </li>
                        ))}
                    </ul>
                </section>
            )}
            <ContestHistory key={team.id} subject={{ teamID: team.id }} />

            <div className="flex justify-between items-center text-gray-400 text-sm italic px-4">
                <p>{team.dissolved_at ? '解散前的成员履历和赛事记录仍可查看。' : '队长可在「我的队伍」中邀请队友。'}</p>
                <Link to="/scoreboard" className="font-bold hover:text-amber-700 transition">← 返回排行榜</Link>
            </div>
        </div>
    )
}
