import React, { useState, useEffect, useRef } from 'react'
import { Link } from 'react-router-dom'
import { useAuth } from '../context/AuthContext'
import ContestHistory from '../components/profile/ContestHistory'
import TeamCaptainTransferButton from '../components/TeamCaptainTransferButton'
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
    role_in_team?: string
}

interface Team {
    id: string
    name: string
    invite_code?: string
    invite_member_joined?: boolean
    profile_locked_until?: string
    leader_id: string
    score: number
    solved_count: number
    members: TeamMember[]
}

interface TeamCreationEligibility {
    platform_score: number
    minimum_platform_score: number
    remaining_creations: number | null
    first_membership_status: 'available' | 'used' | 'review_required'
    creation_history_verified: boolean
    can_create: boolean
}

export default function MyTeam() {
    const { user } = useAuth()
    const [team, setTeam] = useState<Team | null>(null)
    const [dissolvedTeamID, setDissolvedTeamID] = useState('')
    const [loading, setLoading] = useState(true)
    const [createName, setCreateName] = useState('')
    const [inviteCode, setInviteCode] = useState('')
    const [message, setMessage] = useState({ type: '', text: '' })
    const [isProcessing, setIsProcessing] = useState(false)
    const [isEditing, setIsEditing] = useState(false)
    const [editName, setEditName] = useState('')
    const [eligibility, setEligibility] = useState<TeamCreationEligibility | null>(null)
    const teamRequest = useRef(0)

    const fetchEligibility = async () => {
        try {
            const response = await apiFetch(apiUrl('/api/teams/creation-eligibility'))
            setEligibility(response.ok ? await response.json() : null)
        } catch {
            setEligibility(null)
        }
    }

    const fetchTeam = async () => {
        const request = ++teamRequest.current
        let keepLoading = false

        try {
            const response = await apiFetch(apiUrl('/api/teams/my'), { cache: 'no-store' })
            if (response.status === 401) {
                keepLoading = true
                return
            }
            if (response.ok) {
                const data: Team = await response.json()
                if (request === teamRequest.current) {
                    setTeam(data)
                    return data
                }
            } else if (response.status === 404 && request === teamRequest.current) {
                setTeam(null)
            }
        } catch (err) {
            console.error('Failed to fetch team:', err)
        } finally {
            if (!keepLoading && request === teamRequest.current) {
                setLoading(false)
            }
        }
    }

    useEffect(() => {
        fetchTeam()
        fetchEligibility()
    }, [])

    useEffect(() => {
        if (!team?.id || isProcessing) return
        const timer = window.setInterval(() => {
            if (document.visibilityState === 'visible') fetchTeam()
        }, 5000)
        return () => window.clearInterval(timer)
    }, [team?.id, isProcessing])

    const handleCreateTeam = async (e: React.FormEvent) => {
        e.preventDefault()
        if (!createName) return
        setIsProcessing(true)
        setMessage({ type: '', text: '' })

        try {
            const response = await apiFetch(apiUrl('/api/teams'), {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                },
                body: JSON.stringify({ name: createName })
            })

            if (response.ok) {
                fetchTeam()
                fetchEligibility()
                setMessage({ type: 'success', text: '队伍创建成功！' })
            } else {
                setMessage({ type: 'error', text: await readSafeErrorMessage(response, '创建失败，请稍后重试') })
            }
        } catch (err) {
            setMessage({ type: 'error', text: fromUnknownError(err, '网络异常，请稍后重试') })
        } finally {
            setIsProcessing(false)
        }
    }

    const handleJoinTeam = async (e: React.FormEvent) => {
        e.preventDefault()
        if (!inviteCode) return
        setIsProcessing(true)
        setMessage({ type: '', text: '' })

        try {
            const response = await apiFetch(apiUrl('/api/teams/join'), {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                },
                body: JSON.stringify({ invite_code: inviteCode })
            })

            if (response.ok) {
                const joined: Team = await response.json()
                const current = await fetchTeam()
                fetchEligibility()
                setMessage({
                    type: 'success',
                    text: current?.id === joined.id ? '已加入团队！' : '此邀请之前已使用。当前队伍请查看成员状态。',
                })
            } else {
                setMessage({ type: 'error', text: await readSafeErrorMessage(response, '加入失败，请稍后重试') })
            }
        } catch (err) {
            setMessage({ type: 'error', text: fromUnknownError(err, '网络异常，请稍后重试') })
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
                setIsEditing(false)
                fetchTeam()
            } else {
                setMessage({ type: 'error', text: await readSafeErrorMessage(response, '更新失败，请稍后重试') })
            }
        } catch (err) {
            setMessage({ type: 'error', text: fromUnknownError(err, '网络异常，请稍后重试') })
        } finally {
            setIsProcessing(false)
        }
    }

    const handleResetInvite = async () => {
        if (!window.confirm('生成新邀请后，当前邀请码将失效。继续生成吗？')) return
        setIsProcessing(true)
        try {
            const response = await apiFetch(apiUrl('/api/teams/invite'), { method: 'POST' })
            if (!response.ok) throw new Error(await readSafeErrorMessage(response, '生成邀请失败'))
            await fetchTeam()
            setMessage({ type: 'success', text: '已生成新邀请，原邀请码已失效。' })
        } catch (error) {
            setMessage({ type: 'error', text: fromUnknownError(error, '生成邀请失败') })
        } finally {
            setIsProcessing(false)
        }
    }

    const handleCopyInvite = async () => {
        setIsProcessing(true)
        try {
            const current = await fetchTeam()
            if (!current?.invite_code || current.id !== team?.id) {
                throw new Error('无法读取当前邀请码，请重新查看队伍')
            }
            await navigator.clipboard.writeText(current.invite_code)
            setMessage({ type: 'success', text: '已复制当前邀请码。' })
        } catch (error) {
            setMessage({ type: 'error', text: fromUnknownError(error, '复制邀请失败') })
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
                fetchTeam()
            } else {
                alert(await readSafeErrorMessage(response, '移除失败，请稍后重试'))
            }
        } catch (err) {
            alert(fromUnknownError(err, '网络异常，请稍后重试'))
        } finally {
            setIsProcessing(false)
        }
    }

    const handleLeaveTeam = async () => {
        if (!window.confirm('确定要退出队伍吗？')) return
        setIsProcessing(true)

        try {
            const response = await apiFetch(apiUrl('/api/teams/leave'), {
                method: 'DELETE',
            })

            if (response.ok) {
                teamRequest.current++
                setTeam(null)
                fetchEligibility()
                setMessage({ type: 'success', text: '已退出队伍' })
            } else {
                alert(await readSafeErrorMessage(response, '退出失败，请稍后重试'))
            }
        } catch (err) {
            alert(fromUnknownError(err, '网络异常，请稍后重试'))
        } finally {
            setIsProcessing(false)
        }
    }

    const handleDissolveTeam = async () => {
        if (!window.confirm('确定要解散队伍吗？这将注销所有成员的队伍状态。')) return
        setIsProcessing(true)

        try {
            const response = await apiFetch(apiUrl('/api/teams/dissolve'), {
                method: 'DELETE',
            })

            if (response.ok) {
                teamRequest.current++
                setDissolvedTeamID(team?.id || '')
                setTeam(null)
                fetchEligibility()
                setMessage({ type: 'success', text: '队伍已解散' })
            } else {
                alert(await readSafeErrorMessage(response, '解散失败，请稍后重试'))
            }
        } catch (err) {
            alert(fromUnknownError(err, '网络异常，请稍后重试'))
        } finally {
            setIsProcessing(false)
        }
    }

    if (loading) return <div className="p-8 text-center text-gray-500">正在获取队伍信息...</div>

    return (
        <div className="max-w-6xl mx-auto space-y-8 p-4 lg:p-8">
            <div>
                <h1 className="text-3xl font-extrabold text-gray-900 tracking-tight">我的队伍</h1>
                <p className="text-gray-500 font-medium mt-2">
                    在这里管理你的 CTF 团队，邀请成员共同征战。
                </p>
            </div>

            {message.text && (
                <div className={`p-4 rounded-xl flex items-center gap-3 shadow-sm glass-soft ${message.type === 'success' ? 'text-green-700 border-green-100' : 'text-red-700 border-red-100'
                    }`}>
                    <span>{message.text}</span>
                </div>
            )}

            {!team && dissolvedTeamID && (
                <Link to={`/team/${dissolvedTeamID}`} className="font-semibold text-blue-700">查看已解散队伍</Link>
            )}

            {!team ? (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-8">
                    {/* 创建队伍 */}
                    <div className="glass-card p-8">
                        <h2 className="text-xl font-semibold mb-4 text-gray-900">创建新队伍</h2>
                        {eligibility && (
                            <p className="mb-4 text-sm text-gray-600">
                                普通建队需要 {eligibility.minimum_platform_score} 平台积分，当前 {eligibility.platform_score} 分。
                                {eligibility.remaining_creations !== null && ` 还可创建 ${eligibility.remaining_creations} 支队伍。`}
                                {eligibility.first_membership_status === 'available' && ' 首次组队可提前建队。'}
                                {!eligibility.creation_history_verified && ' 历史建队次数待站点管理员核对。'}
                                {eligibility.first_membership_status === 'review_required' && ' 首次组队记录待核对。'}
                            </p>
                        )}
                        <form onSubmit={handleCreateTeam} className="space-y-4">
                            <div>
                                <label className="block text-sm font-medium text-gray-700 mb-1">团队名称</label>
                                <input
                                    type="text"
                                    value={createName}
                                    onChange={(e) => setCreateName(e.target.value)}
                                    className="glass-input"
                                    placeholder="给你的队伍起个响亮的名字"
                                />
                            </div>
                            <button
                                type="submit"
                                disabled={isProcessing || !createName || (eligibility !== null && !eligibility.can_create)}
                                className="btn-primary w-full"
                            >
                                {isProcessing ? '处理中...' : '立即创建'}
                            </button>
                        </form>
                    </div>

                    {/* 加入队伍 */}
                    <div className="glass-card p-8">
                        <h2 className="text-xl font-semibold mb-4 text-gray-900">加入已有队伍</h2>
                        <form onSubmit={handleJoinTeam} className="space-y-4">
                            <div>
                                <label className="block text-sm font-medium text-gray-700 mb-1">邀请码</label>
                                <input
                                    type="text"
                                    value={inviteCode}
                                    onChange={(e) => setInviteCode(e.target.value.toUpperCase())}
                                    className="glass-input"
                                    placeholder="输入邀请码"
                                />
                            </div>
                            <button
                                type="submit"
                                disabled={isProcessing || !inviteCode}
                                className="btn-secondary w-full"
                            >
                                {isProcessing ? '处理中...' : '加入队伍'}
                            </button>
                        </form>
                    </div>
                </div>
            ) : (
                <div className="glass-card overflow-hidden">
                        <div className="p-8 bg-white/30 text-rose-950 relative border-b border-amber-100/70">
                        <div className="flex justify-between items-start">
                            <div>
                                <h2 className="text-3xl font-black mb-1"><Link to={`/team/${team.id}`} className="hover:underline">{team.name}</Link></h2>
                                {team.profile_locked_until && (
                                    <p className="mt-2 text-sm text-rose-900">
                                        战队公开资料已锁定，预计于 {new Date(team.profile_locked_until).toLocaleString('zh-CN')} 解锁。
                                    </p>
                                )}
                                <div className="flex items-center gap-4 mt-2">
                                    <div className="text-sm font-medium opacity-80 text-rose-900">
                                        成员: {team.members?.length || 0} / 5
                                    </div>
                                </div>
                            </div>
                            <div className="text-right">
                                <p className="text-3xl font-black">{team.score}</p>
                                <p className="text-xs font-bold uppercase opacity-60">团队总积分</p>
                            </div>
                        </div>
                    </div>

                    <div className="p-8">
                        {team.leader_id === user?.id && (
                            <section className="mb-8 space-y-3">
                                <p className="text-sm text-gray-600">请发给一位队友。成员或角色变更后，此码失效。</p>
                                {team.invite_member_joined && <p role="status" className="text-sm text-emerald-700">成员已加入</p>}
                                <div className="flex flex-wrap gap-2">
                                    <button type="button" disabled={isProcessing} onClick={handleResetInvite} className="btn-secondary">
                                        生成一次性邀请
                                    </button>
                                    {team.invite_code && (
                                        <button type="button" disabled={isProcessing} onClick={handleCopyInvite} className="btn-primary">
                                            {team.invite_member_joined ? '复制下一位队友的邀请码' : '复制邀请码'}
                                        </button>
                                    )}
                                </div>
                            </section>
                        )}
                        <div className="flex justify-between items-center mb-6">
                            <h3 className="text-sm font-bold text-gray-400 uppercase tracking-wider">团队成员</h3>
                            {team.leader_id === user?.id && !isEditing && (
                                <button
                                    onClick={() => {
                                        setEditName(team.name)
                                        setIsEditing(true)
                                    }}
                                    className="text-xs font-bold text-blue-600 hover:text-blue-700 flex items-center gap-1"
                                >
                                    <svg className="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                                        <path strokeLinecap="round" strokeLinejoin="round" strokeWidth="2" d="M11 5H6a2 2 0 00-2 2v11a2 2 0 002 2h11a2 2 0 002-2v-5m-1.414-9.414a2 2 0 112.828 2.828L11.828 15H9v-2.828l8.586-8.586z" />
                                    </svg>
                                    修改队名
                                </button>
                            )}
                        </div>

                        {isEditing && (
                            <form onSubmit={handleUpdateName} className="mb-8 p-6 glass-soft animate-in fade-in slide-in-from-top-2">
                                <label className="block text-sm font-bold text-blue-700 mb-2">更新团队名称</label>
                                <div className="flex gap-2">
                                    <input
                                        type="text"
                                        value={editName}
                                        onChange={(e) => setEditName(e.target.value)}
                                        className="flex-1 glass-input"
                                        placeholder="输入新的队名"
                                        autoFocus
                                    />
                                    <button
                                        type="submit"
                                        disabled={isProcessing || !editName || editName === team.name}
                                        className="btn-primary"
                                    >
                                        保存
                                    </button>
                                    <button
                                        type="button"
                                        onClick={() => setIsEditing(false)}
                                        className="px-4 py-2 text-gray-500 font-bold hover:text-gray-700"
                                    >
                                        取消
                                    </button>
                                </div>
                            </form>
                        )}

                        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-6">
                            {team.members?.map((member) => (
                                <div key={member.id} className="flex items-center gap-4 p-4 glass-soft rounded-xl hover:border-amber-200 transition-colors group">
                                    <div className="relative">
                                        <div className="w-12 h-12 rounded-full overflow-hidden bg-white border border-gray-200">
                                            {member.avatar_url ? (
                                                <img src={staticUrl(member.avatar_url)} alt={member.username} className="w-full h-full object-cover" />
                                            ) : (
                                                <div className="w-full h-full flex items-center justify-center font-bold text-blue-500 bg-blue-50">
                                                    {member.username[0].toUpperCase()}
                                                </div>
                                            )}
                                        </div>
                                        {member.id === team.leader_id && (
                                            <div className="absolute -top-1 -right-1 w-4 h-4 bg-yellow-400 text-yellow-900 rounded-full flex items-center justify-center border border-white" title="队长">
                                                <svg className="w-2.5 h-2.5" fill="currentColor" viewBox="0 0 20 20">
                                                    <path d="M9.049 2.927c.3-.921 1.603-.921 1.902 0l1.07 3.292a1 1 0 00.95.69h3.462c.969 0 1.371 1.24.588 1.81l-2.8 2.034a1 1 0 00-.364 1.118l1.07 3.292c.3.921-.755 1.688-1.54 1.118l-2.8-2.034a1 1 0 00-1.175 0l-2.8 2.034c-.784.57-1.838-.197-1.539-1.118l1.07-3.292a1 1 0 00-.364-1.118L2.98 8.72c-.783-.57-.38-1.81.588-1.81h3.461a1 1 0 00.951-.69l1.07-3.292z" />
                                                </svg>
                                            </div>
                                        )}
                                    </div>
                                    <div className="flex-1 min-w-0">
                                        <div className="flex items-center gap-2">
                                            <p className="font-bold text-gray-900 truncate">{member.display_name || member.username}</p>
                                            {member.role_in_team === 'leader' && (
                                                <span className="px-1.5 py-0.5 bg-yellow-100 text-yellow-700 text-[10px] font-black uppercase rounded">队长</span>
                                            )}
                                        </div>
                                        <p className="text-xs text-gray-500 font-medium">@{member.username}</p>
                                    </div>
                                    <div className="text-right flex items-center gap-3">
                                        <div className="flex flex-col items-end">
                                            <p className="text-sm font-bold text-blue-600">{member.score}</p>
                                            {team.leader_id === user?.id && member.id !== user?.id && (
                                                <TeamCaptainTransferButton
                                                    teamID={team.id}
                                                    memberID={member.id}
                                                    memberName={member.display_name || member.username}
                                                    isCaptain
                                                    isProcessing={isProcessing}
                                                    setIsProcessing={setIsProcessing}
                                                    setMessage={setMessage}
                                                    onChanged={fetchTeam}
                                                />
                                            )}
                                            {team.leader_id === user?.id && member.id !== user?.id && (
                                                <button
                                                    onClick={() => handleKickMember(member.id, member.display_name || member.username)}
                                                    disabled={isProcessing}
                                                    className="text-[10px] font-black text-red-400 hover:text-red-600 uppercase tracking-tighter mt-1"
                                                >
                                                    移出
                                                </button>
                                            )}
                                        </div>
                                    </div>
                                </div>
                            ))}
                        </div>

                        <div className="mt-8">
                             <ContestHistory key={team.id} subject={{ teamID: team.id }} />
                        </div>

                        <div className="mt-12 flex justify-between items-center border-t pt-8">
                            <p className="text-sm text-gray-400 italic">只有队长可以解散队伍。队伍在赛事进行期间冻结成员名单。</p>
                            {team.leader_id === user?.id ? (
                                <button
                                    onClick={handleDissolveTeam}
                                    disabled={isProcessing}
                                    className="btn-danger"
                                >
                                    解散队伍
                                </button>
                            ) : (
                                <button
                                    onClick={handleLeaveTeam}
                                    disabled={isProcessing}
                                    className="btn-secondary"
                                >
                                    退出队伍
                                </button>
                            )}
                        </div>
                    </div>
                </div>
            )}
        </div>
    )
}
