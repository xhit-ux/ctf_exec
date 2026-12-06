import React, { useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { useAuth } from '../context/AuthContext'
import { apiUrl } from '../utils/api'
import { apiFetch, setAuthTokens } from '../utils/authClient'
import { fromUnknownError, readSafeErrorMessage } from '../utils/error'
import AuthShell from '../components/auth/AuthShell'

export default function Login() {
    const [identifier, setIdentifier] = useState('')
    const [password, setPassword] = useState('')
    const [rememberMe, setRememberMe] = useState(false)
    const [loading, setLoading] = useState(false)
    const [error, setError] = useState('')
    const navigate = useNavigate()
    const location = useLocation()
    const { login } = useAuth()

    const handleLogin = async (e: React.FormEvent) => {
        e.preventDefault()
        setError('')
        setLoading(true)

        const trimmedIdentifier = identifier.trim()
        if (!trimmedIdentifier) {
            setError('请输入用户名或邮箱')
            setLoading(false)
            return
        }

        try {
            const response = await apiFetch(apiUrl('/api/auth/login'), {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                },
                body: JSON.stringify({ identifier: trimmedIdentifier, password, remember_me: rememberMe }),
            }, {
                disableAuth: true,
                disableRetry401: true,
            })

            if (!response.ok) {
                setError(await readSafeErrorMessage(response, '登录失败，请重试'))
                return
            }

            const data = await response.json()

            setAuthTokens(data.access_expires_in_secs)
            // 使用 context 的 login 方法更新全局状态
            login(data.user)

            const from = location.state?.from
            const path = from?.pathname
            const canReturn = typeof path === 'string' && path.startsWith('/') && !path.startsWith('//') && !path.includes('\\')
            navigate(canReturn ? { pathname: path, search: from.search, hash: from.hash } : '/', { replace: true })
        } catch (err) {
            setError(fromUnknownError(err, '登录失败，请重试'))
        } finally {
            setLoading(false)
        }
    }

    return (
        <AuthShell
            heading="进入你的训练空间"
            title="欢迎回来"
            description="登录后即可查看题目进度、历史提交和队伍状态，继续你的实战节奏。"
            switchText="还没有账号？"
            switchLabel="立即注册"
            switchTo="/register"
        >
            {error && <div className="mb-4 soft-card p-3 text-sm text-red-700 border-red-200">{error}</div>}

            <form onSubmit={handleLogin} className="space-y-4">
                <div className="space-y-2">
                    <label className="text-sm font-medium text-slate-700">用户名或邮箱</label>
                    <input
                        type="text"
                        className="field-input"
                        value={identifier}
                        onChange={(e) => setIdentifier(e.target.value)}
                        disabled={loading}
                        required
                        placeholder="请输入用户名或邮箱"
                    />
                </div>
                <div className="space-y-2">
                    <div className="flex items-center justify-between gap-2">
                        <label className="text-sm font-medium text-slate-700">密码</label>
                        <Link
                            to="/forgot-password"
                            className="text-sm text-slate-600 hover:text-slate-900 underline decoration-slate-300 hover:decoration-slate-600"
                        >
                            忘记密码？
                        </Link>
                    </div>
                    <input
                        type="password"
                        className="field-input"
                        value={password}
                        onChange={(e) => setPassword(e.target.value)}
                        disabled={loading}
                        required
                        placeholder="请输入密码"
                    />
                </div>
                <label className="flex items-center gap-2 text-sm text-slate-600 select-none">
                    <input
                        type="checkbox"
                        className="h-4 w-4 rounded border-slate-300 text-slate-700 focus:ring-slate-500"
                        checked={rememberMe}
                        onChange={(e) => setRememberMe(e.target.checked)}
                        disabled={loading}
                    />
                    <span>记住我（30 天内自动保持登录）</span>
                </label>
                <button
                    type="submit"
                    className="btn-primary w-full !py-3"
                    disabled={loading}
                >
                    {loading ? '登录中...' : '登录'}
                </button>
            </form>
        </AuthShell>
    )
}
