import React, { useEffect, useState } from 'react'


import { apiUrl } from '../utils/api'
import { apiFetch } from '../utils/authClient'
import { fromUnknownError, readSafeErrorMessage } from '../utils/error'

type SubmissionRecord = {
  id: string
  problem_id?: string
  problem_title?: string
  contest_id?: string
  flag?: string
  is_correct: boolean
  score_awarded: number
  created_at: string
}

export default function MySubmissions() {
  const [subs, setSubs] = useState<SubmissionRecord[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let active = true
    const fetchSubmissions = async () => {
      try {
        const res = await apiFetch(apiUrl('/api/submissions/me'))
        if (!res.ok) throw new Error(await readSafeErrorMessage(res, '获取提交记录失败'))
        const data: SubmissionRecord[] | null = await res.json()
        if (active) setSubs(data ?? [])
      } catch (err) {
        if (active) setError(fromUnknownError(err, '获取提交记录失败'))
      } finally {
        if (active) setLoading(false)
      }
    }
    void fetchSubmissions()
    return () => {
      active = false
    }
  }, [attempt])

  if (loading) return <div className="p-10 text-center font-medium text-gray-600">加载中...</div>
  if (error) {
    return (
      <div className="glass-card p-6">
        <p role="alert" className="mb-3 text-red-700">{error}</p>
        <button type="button" className="btn-secondary" onClick={() => {
          setLoading(true)
          setError('')
          setAttempt((previous) => previous + 1)
        }}>重试</button>
      </div>
    )
  }

  return (
    <div className="max-w-6xl mx-auto w-full">
      <div className="mb-6 flex items-baseline gap-4">
        <h2 className="text-3xl font-extrabold text-gray-900 tracking-tight">我的提交</h2>
        <p className="text-gray-500 text-sm font-medium">共 {subs.length} 条记录</p>
      </div>

      {subs.length === 0 ? (
        <div className="text-center py-20 bg-white rounded-2xl border border-gray-100 shadow-sm">
          <div className="text-gray-300 mb-3">
            <svg className="w-16 h-16 mx-auto" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={1} d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z" />
            </svg>
          </div>
          <p className="text-gray-500 text-lg font-medium">尚无提交记录，快去刷题吧！</p>
        </div>
      ) : (
        <div className="bg-white rounded-xl shadow-sm border border-gray-100 overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full text-left min-w-[600px]">
            <thead className="bg-gray-50/50 text-xs font-semibold text-gray-500 uppercase tracking-wider">
              <tr>
                <th className="px-6 py-4 border-b border-gray-100">题目</th>
                <th className="px-6 py-4 border-b border-gray-100">提交详情 (Flag)</th>
                <th className="px-6 py-4 border-b border-gray-100">判题结果</th>
                <th className="px-6 py-4 border-b border-gray-100">范围</th>
                <th className="px-6 py-4 border-b border-gray-100">得分</th>
                <th className="px-6 py-4 border-b border-gray-100">提交时间</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-gray-100">
              {subs.map((s) => {
                return (
                  <tr key={s.id} className={`hover:bg-gray-50 transition-colors ${s.is_correct ? 'bg-green-50/20' : 'bg-red-50/10'}`}>
                    <td className="px-6 py-4 whitespace-nowrap font-medium text-gray-900">{s.problem_title || (s.problem_id ? `#${s.problem_id}` : '已删除题目')}</td>
                    <td className="px-6 py-4 max-w-xs truncate text-gray-600 font-mono text-sm">{s.flag}</td>
                    <td className="px-6 py-4 whitespace-nowrap">
                      {s.is_correct ? (
                        <span className="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium bg-green-100 text-green-800">
                          <svg className="w-3 h-3 mr-1" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                           <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M5 13l4 4L19 7" />
                          </svg>
                          Correct
                        </span>
                      ) : (
                        <span className="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium bg-red-100 text-red-800">
                          <svg className="w-3 h-3 mr-1" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                           <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M6 18L18 6M6 6l12 12" />
                          </svg>
                          Incorrect
                        </span>
                      )}
                    </td>
                    <td className="px-6 py-4 whitespace-nowrap">{s.contest_id ? '赛事' : '练习'}</td>
                    <td className="px-6 py-4">{s.score_awarded}</td>
                    <td className="px-6 py-4 whitespace-nowrap text-sm text-gray-500">{new Date(s.created_at).toLocaleString()}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
          </div>
        </div>
      )}
    </div>
  )
}
