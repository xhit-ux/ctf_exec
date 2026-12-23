import React, { useCallback, useEffect, useRef, useState } from 'react'
import { useParams, useSearchParams, Link } from 'react-router-dom'
import { Submission } from '../types'
import { apiUrl } from '../utils/api'
import { apiFetch } from '../utils/authClient'
import { fromUnknownError, readSafeErrorMessage } from '../utils/error'
import { useAuth } from '../context/AuthContext'
import ProblemMarkdown from '../components/problem/ProblemMarkdown'
import {
  categoryLabel,
  difficultyLabel,
  normalizeProblem,
} from '../utils/problemView'
import type { ProblemHint, ProblemPrerequisiteRef, ProblemView } from '../utils/problemView'
import {
  destroyProblemInstance,
  fetchProblemInstance,
  fetchTaskStatus,
  startProblemInstance,
} from '../utils/problemInstanceApi'
import { unlockProblemHint } from '../utils/problemHintsApi'
import { wsHeartbeat } from '../utils/wsHeartbeat'
import { fetchContestDetail } from '../utils/contestApi'

type ContestDeadline = {
  contestID: string
  roundID?: string
  requiresRound: boolean
  endsAt: number | null
  serverAt: number
  sampledAt: number
}

async function readContestDeadline(contestID: string): Promise<ContestDeadline> {
  const contest = await fetchContestDetail(contestID)
  const sampledAt = performance.now()
  const endsAt = contest.end_time ? Date.parse(contest.end_time) : null
  const serverAt = Date.parse(contest.server_time ?? '')
  if (contest.summary_only || (endsAt !== null && !Number.isFinite(endsAt)) || !Number.isFinite(serverAt)) {
    throw new Error('无法确认赛事结束时间')
  }
  return { contestID, roundID: contest.round_id, requiresRound: Boolean(contest.start_time && contest.end_time), endsAt, serverAt, sampledAt }
}

type SubmissionBody = {
  problem_id: string
  flag: string
  contest_id?: string
  request_id?: string
  round_id?: string
}

type ContestReceipt = {
  request_id: string
  status: 'pending' | 'completed' | 'rejected' | 'cancelled'
  reason?: string
  submission?: { id: string; problem_id: string; is_correct: boolean; created_at: string }
}

function remainingContestSeconds(deadline: ContestDeadline): number | null {
  if (deadline.endsAt === null) return null
  return Math.max(0, Math.ceil((deadline.endsAt - deadline.serverAt - performance.now() + deadline.sampledAt) / 1000))
}

type InstanceState = {
  status: 'idle' | 'running' | 'stopping' | 'failed' | 'task_pending'
  endpoint: string
  note: string
  taskID?: string
}

const TASK_STATUS_LABELS: Record<string, string> = {
  pending: '任务排队中...',
  queued: 'Worker 已认领，准备创建资源...',
  provisioning: '正在创建 Kubernetes 资源...',
  scheduling: '等待节点调度...',
  pulling: '正在拉取容器镜像...',
  starting: '容器启动中，等待就绪...',
  ready: '实例就绪',
  failed: '实例创建失败',
  timeout: '实例创建超时',
}

function formatAttachmentSize(size?: number): string {
  if (!Number.isFinite(size)) return ''
  if (!size || size <= 0) return ''
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  return `${(size / (1024 * 1024)).toFixed(1)} MB`
}

function formatRemaining(seconds?: number | null): string {
  if (seconds === undefined || seconds === null || !Number.isFinite(seconds)) return ''
  if (seconds <= 0) return '已过期'
  const m = Math.floor(seconds / 60)
  const s = Math.floor(seconds % 60)
  if (m === 0) return `${s}s`
  return `${m}m ${s.toString().padStart(2, '0')}s`
}

const REMAINING_SECONDS_DRIFT_TOLERANCE = 120

function remainingSecondsFromExpiredAt(expiredAt: string): number | null {
  const expires = new Date(expiredAt.replace(' ', 'T'))
  if (Number.isNaN(expires.getTime())) return null
  const sec = Math.floor((expires.getTime() - Date.now()) / 1000)
  return sec > 0 ? sec : null
}

function remainingSecondsFromInstance(
  instance?: { remaining_seconds?: number | null; expired_at?: string | null } | null,
): number | null {
  if (!instance) return null

  const fromExpired = instance.expired_at ? remainingSecondsFromExpiredAt(instance.expired_at) : null
  const fromRemaining =
    typeof instance.remaining_seconds === 'number' && instance.remaining_seconds > 0
      ? instance.remaining_seconds
      : null

  if (fromExpired !== null && fromRemaining !== null) {
    if (Math.abs(fromExpired - fromRemaining) > REMAINING_SECONDS_DRIFT_TOLERANCE) {
      return fromExpired
    }
    return fromRemaining
  }
  if (fromExpired !== null) return fromExpired
  if (fromRemaining !== null) return fromRemaining
  return null
}

function PrerequisitesSection({ items }: { items: ProblemPrerequisiteRef[] }) {
  if (!items || items.length === 0) return null
  const allSolved = items.every((it) => it.is_solved)
  return (
    <div
      className={`bg-white p-4 rounded-xl shadow-sm border ${
        allSolved ? 'border-emerald-100' : 'border-amber-200'
      }`}
    >
      <div className="flex items-center justify-between mb-2">
        <h4 className="font-medium">前置题目</h4>
        <span
          className={`text-xs px-2 py-0.5 rounded-full ${
            allSolved
              ? 'bg-emerald-50 text-emerald-700 border border-emerald-200'
              : 'bg-amber-50 text-amber-700 border border-amber-200'
          }`}
        >
          {allSolved ? '已全部解出' : '尚未全部解出'}
        </span>
      </div>
      <ul className="space-y-2 text-sm">
        {items.map((it) => (
          <li
            key={it.id}
            className="flex items-center justify-between gap-3 px-3 py-2 rounded-lg border border-gray-100 bg-gray-50"
          >
            <div className="min-w-0">
              <div className="truncate text-gray-900">{it.title || it.id}</div>
              <div className="text-xs text-gray-500">
                {it.is_solved ? '✓ 已解出' : '○ 未解出'}
              </div>
            </div>
            <Link
              to={`/problems/${it.id}`}
              className="text-xs px-3 py-1.5 rounded-md border border-gray-200 hover:bg-gray-100"
            >
              查看
            </Link>
          </li>
        ))}
      </ul>
    </div>
  )
}

function HintSection({
  hints,
  practiceSolved,
  onUnlock,
  pending,
}: {
  hints: ProblemHint[]
  practiceSolved: boolean
  onUnlock: (hintID: string) => void
  pending: string | null
}) {
  if (!hints || hints.length === 0) return null
  return (
    <div className="bg-white p-4 rounded-xl shadow-sm">
      <h4 className="font-medium mb-3">提示</h4>
      <ul className="space-y-2">
        {hints.map((hint, idx) => (
          <li
            key={hint.id || idx}
            className="rounded-lg border border-gray-200 bg-gray-50 px-3 py-2"
          >
            <div className="flex items-center justify-between gap-3">
              <div className="text-sm text-gray-700">
                提示 {idx + 1}
                {!hint.is_unlocked && (
                  <span className="ml-2 text-xs text-gray-500">
                    {practiceSolved || hint.cost === 0 ? '免费查看' : `成本 ${hint.cost} 分`}
                  </span>
                )}
              </div>
              {hint.is_unlocked ? (
                <span className="text-xs px-2 py-0.5 rounded-full bg-emerald-50 text-emerald-700 border border-emerald-200">
                  已解锁
                </span>
              ) : (
                <button
                  onClick={() => onUnlock(hint.id)}
                  disabled={pending === hint.id}
                  className="text-xs px-3 py-1.5 rounded-md bg-blue-600 text-white hover:bg-blue-700 disabled:opacity-60"
                >
                  {pending === hint.id ? '解锁中...' : '解锁'}
                </button>
              )}
            </div>
            {hint.is_unlocked && hint.content && (
              <p className="text-sm text-gray-700 mt-2 whitespace-pre-wrap">{hint.content}</p>
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}

export default function ProblemDetail() {
  const { user } = useAuth()
  const { id, problemId } = useParams()
  const problemID = String(problemId ?? id ?? '').trim()
  const [searchParams] = useSearchParams()
  const contestID = searchParams.get('contest_id') || undefined
  const submissionContext = useRef({ problemID, contestID, userID: user?.id })
  if (submissionContext.current.problemID !== problemID || submissionContext.current.contestID !== contestID || submissionContext.current.userID !== user?.id) {
    submissionContext.current = { problemID, contestID, userID: user?.id }
  }
  const mounted = useRef(false)

  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  const [problem, setProblem] = useState<ProblemView | null>(null)
  const [problemError, setProblemError] = useState('')
  const [hints, setHints] = useState<ProblemHint[]>([])
  const [pendingHint, setPendingHint] = useState<string | null>(null)
  const [flag, setFlag] = useState('')
  const [msg, setMsg] = useState<string | null>(null)
  const [submissions, setSubmissions] = useState<Submission[]>([])
  const [submissionsLoading, setSubmissionsLoading] = useState(false)
  const [contestDeadline, setContestDeadline] = useState<ContestDeadline | null>(null)
  const [deadlineError, setDeadlineError] = useState('')
  const [, setDeadlineTick] = useState(0)
  const [submitting, setSubmitting] = useState(false)
  const [awaitingSubmission, setAwaitingSubmission] = useState(false)
  const requestStorageKey = user?.id && contestID ? `contest-request:${user.id}:${contestID}:${problemID}` : null
  const [contestRequest, setContestRequest] = useState<{ key: string; id: string; status: 'pending' | 'unknown'; notFound?: boolean } | null>(null)
  const [unconfirmedRequestIDs, setUnconfirmedRequestIDs] = useState<string[]>([])
  const [sentContestRequest, setSentContestRequest] = useState<{ key: string; body: SubmissionBody } | null>(null)

  useEffect(() => {
    setSubmitting(false)
    setAwaitingSubmission(false)
    setSentContestRequest(null)
    const requestID = requestStorageKey ? window.sessionStorage.getItem(requestStorageKey) : null
    const unconfirmed = requestStorageKey ? window.sessionStorage.getItem(`${requestStorageKey}:unconfirmed`) : null
    setUnconfirmedRequestIDs(unconfirmed ? JSON.parse(unconfirmed) : [])
    setContestRequest(requestStorageKey && requestID ? { key: requestStorageKey, id: requestID, status: 'pending' } : null)
  }, [problemID, contestID, user?.id, requestStorageKey])

  const applyContestReceipt = useCallback((receipt: ContestReceipt) => {
    if (!requestStorageKey) return
    if (receipt.status === 'pending') {
      setContestRequest({ key: requestStorageKey, id: receipt.request_id, status: 'pending' })
      setMsg('提交已受理，正在等待处理结果。')
      return
    }
    window.sessionStorage.removeItem(requestStorageKey)
    setSentContestRequest(null)
    setContestRequest(null)
    if (receipt.status === 'rejected' || receipt.status === 'cancelled') {
      setMsg(receipt.status === 'cancelled' ? receipt.reason || '赛事已取消，本次已受理提交不计分。' : `提交未受理：${receipt.reason || '请查看提交记录。'}`)
      return
    }
    const result = receipt.submission
    if (!result) return
    const record: Submission = { id: result.id, problemId: result.problem_id, flag: '', correct: result.is_correct, time: result.created_at }
    setSubmissions((items) => items.some((item) => item.id === record.id) ? items : [record, ...items])
    if (result.is_correct) setProblem((current) => current && current.id === problemID ? { ...current, is_solved: true } : current)
    setMsg(result.is_correct ? '提交成功，Flag 正确！' : '提交已记录，Flag 错误')
  }, [problemID, requestStorageKey])

  useEffect(() => {
    if (!contestID || !contestRequest || contestRequest.key !== requestStorageKey || contestRequest.status !== 'pending') return
    let active = true
    let reading = false
    const read = async () => {
      if (reading) return
      reading = true
      try {
        const response = await apiFetch(apiUrl(`/api/submissions/requests/${encodeURIComponent(contestRequest.id)}?${new URLSearchParams({ contest_id: contestID })}`))
        if (response.status === 404) {
          const message = await readSafeErrorMessage(response, '未查到该提交请求')
          if (active) {
            setContestRequest({ ...contestRequest, status: 'unknown', notFound: true })
            setMsg(message)
          }
          return
        }
        if (!response.ok) throw new Error(await readSafeErrorMessage(response, '回执查询失败'))
        const receipt: ContestReceipt = await response.json()
        if (active) applyContestReceipt(receipt)
      } catch (error) {
        if (active) {
          setContestRequest({ ...contestRequest, status: 'unknown', notFound: false })
          setMsg(fromUnknownError(error, '提交结果未确认，请查询原请求。'))
        }
      } finally {
        reading = false
      }
    }
    void read()
    const timer = window.setInterval(() => { void read() }, 1000)
    return () => { active = false; window.clearInterval(timer) }
  }, [contestID, contestRequest?.id, contestRequest?.status, requestStorageKey, applyContestReceipt])
  const [instanceState, setInstanceState] = useState<InstanceState>({
    status: 'idle',
    endpoint: '',
    note: '',
  })
  const [sharedDismissed, setSharedDismissed] = useState(false)
  const startingInstance = useRef<AbortController | null>(null)
  const instanceProblemID = problem?.id === problemID && problem.type !== 'static' ? problemID : ''
  const currentUserID = user?.id
  const activeTaskID = instanceState.status === 'task_pending' ? instanceState.taskID : undefined
  const canEditProblem = user?.role === 'root' || user?.role === 'site_admin'

  useEffect(() => {
    setContestDeadline(null)
    setDeadlineError('')
    if (!contestID) return
    let active = true
    let latestRefresh = 0
    const refresh = async () => {
      const refreshID = ++latestRefresh
      try {
        const deadline = await readContestDeadline(contestID)
        if (active && refreshID === latestRefresh) {
          setContestDeadline(deadline)
          setDeadlineError('')
        }
      } catch (error) {
        if (active && refreshID === latestRefresh) {
          setContestDeadline(null)
          setDeadlineError(fromUnknownError(error, '赛事时间读取失败'))
        }
      }
    }
    const onVisible = () => {
      if (document.visibilityState === 'visible') {
        setContestDeadline(null)
        void refresh()
      }
    }
    void refresh()
    const poll = window.setInterval(() => { void refresh() }, 15000)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      active = false
      window.clearInterval(poll)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [contestID, currentUserID])

  useEffect(() => {
    if (!contestID) return
    const timer = window.setInterval(() => setDeadlineTick((tick) => tick + 1), 500)
    return () => window.clearInterval(timer)
  }, [contestID])
	const [countdown, setCountdown] = useState<number | null>(null)
	useEffect(() => { if (countdown !== null && countdown > 0) { const t = setInterval(() => setCountdown(p => (p && p > 0 ? p - 1 : 0)), 1000); return () => clearInterval(t) } }, [countdown !== null])
	useEffect(() => {
		const s = remainingSecondsFromInstance(problem?.instance ?? null)
		if (s && s > 0) setCountdown(s)
	}, [problem?.instance?.remaining_seconds, problem?.instance?.expires_at])

  useEffect(() => {
    setProblem(null)
    setProblemError('')
    setHints([])
    if (!problemID) {
      setProblemError('题目不存在')
      return
    }

    let active = true
    setSubmissions([])
    setMsg(null)
    setFlag('')

    const query = contestID ? `?${new URLSearchParams({ contest_id: contestID })}` : ''
    apiFetch(apiUrl(`/api/problems/${encodeURIComponent(problemID)}${query}`))
      .then(async (res) => {
        if (res.ok) return res.json()
        throw new Error(await readSafeErrorMessage(res, '读取题目失败'))
      })
      .then((data) => {
        if (!active) return
        const view = normalizeProblem(data)
        setProblem(view)
        setHints(view.hints ?? [])
      })
      .catch((err) => { if (active) setProblemError(fromUnknownError(err, '读取题目失败')) })
    return () => { active = false }
  }, [problemID, contestID, currentUserID])

  useEffect(() => {
    setInstanceState({ status: 'idle', endpoint: '', note: '' })
    setSharedDismissed(false)
    return () => {
      startingInstance.current?.abort()
      startingInstance.current = null
    }
  }, [problemID, currentUserID])

  useEffect(() => {
    if (!instanceProblemID || !currentUserID || sharedDismissed) return
    const controller = new AbortController()
    const setInitialState = (state: InstanceState) => {
      setInstanceState((current) => current.status === 'idle' ? state : current)
    }
    fetchProblemInstance(instanceProblemID, controller.signal)
      .then((resp) => {
        if (controller.signal.aborted) return
        const serverStatus = String(resp.status || '').toLowerCase()
        const endpoint = resp.instance?.access_url || ''
        const remaining = remainingSecondsFromInstance(resp.instance)
        if (remaining && remaining > 0) setCountdown(remaining)
        if (resp.task_id) {
          setInitialState({ status: 'task_pending', endpoint: '', note: '正在读取任务状态...', taskID: resp.task_id })
          return
        }
        if (serverStatus === 'running') {
          setInitialState({
            status: 'running',
            endpoint,
            note: endpoint ? '实例运行中，可直接访问。' : '实例运行中，访问地址暂未返回。',
          })
          return
        }
        if (serverStatus === 'failed') {
          setInitialState({ status: 'failed', endpoint: '', note: '实例创建失败，可重试启动。' })
        }
      })
      .catch((error) => {
        if (!controller.signal.aborted) console.error('读取实例状态失败', error)
      })

    return () => controller.abort()
  }, [instanceProblemID, currentUserID, sharedDismissed])

  useEffect(() => {
    if (!activeTaskID || !instanceProblemID || !currentUserID) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    let reading = false
    const readStatus = async () => {
      if (reading || controller.signal.aborted) return
      reading = true
      try {
        const task = await fetchTaskStatus(activeTaskID, controller.signal)
        if (controller.signal.aborted) return
        if (!task) {
          controller.abort()
          setInstanceState({ status: 'failed', endpoint: '', note: '任务已不存在，可重试启动。' })
          return
        }
        const label = TASK_STATUS_LABELS[task.status] ?? '正在处理任务...'
        if (task.status === 'ready') {
          controller.abort()
          setInstanceState({ status: 'running', endpoint: task.access_url ?? '', note: label })
          return
        }
        if (task.status === 'failed' || task.status === 'timeout') {
          controller.abort()
          setInstanceState({ status: 'failed', endpoint: '', note: task.error_message || label })
          return
        }
        setInstanceState({ status: 'task_pending', endpoint: '', note: label, taskID: activeTaskID })
      } catch {
        if (controller.signal.aborted) return
        setInstanceState({ status: 'task_pending', endpoint: '', note: '暂时无法读取任务状态，正在重试...', taskID: activeTaskID })
      } finally {
        reading = false
      }
      timer = setTimeout(readStatus, 2000)
    }
    const onTaskUpdate = (event: { task_id?: string } | null) => {
      if (event?.task_id !== activeTaskID) return
      clearTimeout(timer)
      void readStatus()
    }
    wsHeartbeat.addMessageListener(onTaskUpdate)
    void readStatus()
    return () => {
      controller.abort()
      clearTimeout(timer)
      wsHeartbeat.removeMessageListener(onTaskUpdate)
    }
  }, [activeTaskID, instanceProblemID, currentUserID])

  useEffect(() => {
    if (!problemID) return

    let cancelled = false
    setSubmissionsLoading(true)

    apiFetch(apiUrl('/api/submissions/me'))
      .then(async (res) => {
        if (!res.ok) {
          throw new Error('Failed to fetch submissions')
        }
        return res.json()
      })
      .then((data) => {
        if (cancelled) return
        const source = Array.isArray(data) ? data : []
        const mapped: Submission[] = source.map((item: any) => ({
          id: item.id,
          problemId: item.problem_id,
          problemTitle: item.problem_title,
          flag: item.flag,
          correct: Boolean(item.is_correct),
          time: item.created_at,
        }))
        const currentProblemSubmissions = mapped.filter(
          (s) => String(s.problemId) === problemID,
        )
        setSubmissions(currentProblemSubmissions)
      })
      .catch((err) => {
        if (!cancelled) {
          console.error('Failed to fetch problem submissions', err)
          setSubmissions([])
        }
      })
      .finally(() => {
        if (!cancelled) {
          setSubmissionsLoading(false)
        }
      })

    return () => {
      cancelled = true
    }
  }, [problemID])

  if (!problem) return <div className="p-10 space-y-3 text-center">
    <p>{problemError || '正在加载题目…'}</p>
    {contestID && <>
      <p><strong>卡点提交不保证成功。</strong></p>
      <p>请在比赛倒计时结束前提交。倒计时结束后，页面不再接受新作答；已发送的请求可继续等待结果。遇到网络异常或回执丢失，以服务端受理记录为准。</p>
    </>}
    {contestRequest?.key === requestStorageKey && <>
      <p>请求编号：{contestRequest.id}</p>
      {contestRequest.status === 'pending' ? <p>正在查询已发送的提交</p> : <button className="text-blue-700 underline" onClick={() => setContestRequest({ ...contestRequest, status: 'pending' })}>查询提交结果</button>}
    </>}
    {unconfirmedRequestIDs.length > 0 && <p>未查到记录的请求编号：{unconfirmedRequestIDs.join('，')}</p>}
    {msg && <p>{msg}</p>}
  </div>

  const isContainerProblem = problem.type !== 'static'
  const isSharedDeployment = isContainerProblem && problem.deploy_mode === 'shared'
  const isLocked = Boolean(problem.is_locked)
  const activeDeadline = contestDeadline?.contestID === contestID ? contestDeadline : null
  const contestSeconds = activeDeadline ? remainingContestSeconds(activeDeadline) : null
  const contestEnded = contestSeconds === 0
  const currentRequest = contestRequest?.key === requestStorageKey ? contestRequest : null
  const waitingForContest = awaitingSubmission || currentRequest?.status === 'pending'
  const canEndMissingQuery = Boolean(currentRequest?.notFound && sentContestRequest?.key !== requestStorageKey && activeDeadline && remainingContestSeconds(activeDeadline) !== 0)

  const endMissingQuery = () => {
    if (!canEndMissingQuery || !currentRequest || !requestStorageKey || !activeDeadline || remainingContestSeconds(activeDeadline) === 0) return
    const retained = [...unconfirmedRequestIDs, currentRequest.id]
    window.sessionStorage.setItem(`${requestStorageKey}:unconfirmed`, JSON.stringify(retained))
    window.sessionStorage.removeItem(requestStorageKey)
    setUnconfirmedRequestIDs(retained)
    setContestRequest(null)
    setMsg('已结束此次查询并保留原请求编号，可继续作答。')
  }

  const sendSubmission = async (body: SubmissionBody) => {
    const context = submissionContext.current
    const sameContext = () => mounted.current && submissionContext.current === context
    if (submitting) return
    setSubmitting(true)
    try {
      if (body.request_id && requestStorageKey) {
        window.sessionStorage.setItem(requestStorageKey, body.request_id)
        setSentContestRequest({ key: requestStorageKey, body })
      }
      setAwaitingSubmission(true)
      const response = await apiFetch(apiUrl('/api/submissions'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      }, contestID ? { disableRetry401: true, disableNetworkRetry: true } : undefined)
      if (!sameContext()) return

      if (response.ok) {
        const result = await response.json()
        if (!sameContext()) return
        if (body.request_id) {
          applyContestReceipt(result)
          return
        }
        const isCorrect = result.is_correct
        const record: Submission = {
          id: result.id,
          problemId: problem.id,
          flag,
          correct: isCorrect,
          time:
            typeof result.created_at === 'string'
              ? result.created_at
              : new Date().toISOString(),
        }
        setSubmissions((s) => [record, ...s])
        if (isCorrect) setProblem((current) => current && { ...current, is_solved: true })
        setMsg(isCorrect ? '提交成功，Flag 正确！' : '提交已记录，Flag 错误')
      } else if (response.status === 401) {
        return
      } else {
        const userFriendlyMsg = await readSafeErrorMessage(response, '提交失败，请稍后重试')
        if (!sameContext()) return
        setMsg(`提交失败: ${userFriendlyMsg}`)
        if (body.request_id && requestStorageKey) setContestRequest({ key: requestStorageKey, id: body.request_id, status: 'pending' })
      }
    } catch (err) {
      console.error('网络错误', err)
      if (sameContext()) setMsg(contestID ? '提交结果未确认，请查看我的提交记录。' : '网络错误，请重试')
      if (sameContext() && body.request_id && requestStorageKey) setContestRequest({ key: requestStorageKey, id: body.request_id, status: 'unknown' })
    } finally {
      if (sameContext()) {
        setSubmitting(false)
        setAwaitingSubmission(false)
      }
    }
  }

  const submit = () => {
    if (submitting || currentRequest) return
    if (isLocked) {
      setMsg('前置题目尚未全部解出，无法提交。')
      return
    }
    if (contestID && (!activeDeadline || remainingContestSeconds(activeDeadline) === 0)) {
      setMsg(activeDeadline ? '比赛已结束，不能发送新的提交。' : '正在确认赛事结束时间，请稍后提交。')
      return
    }
    if (activeDeadline?.requiresRound && !activeDeadline.roundID) {
      setMsg('赛事尚未开放正式提交。')
      return
    }
    void sendSubmission({
      problem_id: problem.id, flag,
      ...(contestID ? { contest_id: contestID } : {}),
      ...(activeDeadline?.roundID ? { request_id: crypto.randomUUID(), round_id: activeDeadline.roundID } : {}),
    })
  }

  const startRealInstance = async () => {
    if (!isContainerProblem || startingInstance.current || instanceState.status === 'task_pending' || instanceState.status === 'stopping')
      return
    const controller = new AbortController()
    startingInstance.current = controller
    setSharedDismissed(false)
    setInstanceState({ status: 'task_pending', endpoint: '', note: '正在提交创建任务...' })

    try {
      const { task_id: taskID, status, message } = await startProblemInstance(problem.id, controller.signal)
      if (controller.signal.aborted) return
      if (!taskID) {
        setInstanceState({ status: 'failed', endpoint: '', note: '未收到任务 ID，请重试。' })
        return
      }
      setInstanceState({ status: 'task_pending', endpoint: '', note: message || TASK_STATUS_LABELS[status] || '已提交创建任务', taskID })
    } catch (err) {
      if (controller.signal.aborted) return
      const message = err instanceof Error ? err.message : '实例启动失败'
      setInstanceState({ status: 'failed', endpoint: '', note: message })
    } finally {
      if (startingInstance.current === controller) startingInstance.current = null
    }
  }

  const destroyRealInstance = async () => {
    if (!isContainerProblem || instanceState.status === 'stopping' || instanceState.status === 'task_pending')
      return
    if (isSharedDeployment) {
      setInstanceState((prev) => ({ ...prev, status: 'stopping', note: '正在退出共享实例视图...' }))
      try {
        await destroyProblemInstance(problem.id)
      } catch {
        // 共享模式下无租约时后端可能返回 404，这里按本地退出处理。
      }
      setSharedDismissed(true)
      setInstanceState({ status: 'idle', endpoint: '', note: '已退出共享实例视图，不会影响共享容器。' })
      return
    }
    setInstanceState((prev) => ({ ...prev, status: 'stopping', note: '正在销毁实例...' }))
    try {
      await destroyProblemInstance(problem.id)
      setInstanceState({ status: 'idle', endpoint: '', note: '' })
    } catch (err) {
      const message = err instanceof Error ? err.message : '实例销毁失败'
      setInstanceState((prev) => ({ ...prev, status: 'failed', note: message }))
    }
  }

  const handleUnlockHint = async (hintID: string) => {
    if (!hintID || pendingHint) return
    const hint = hints.find((item) => item.id === hintID)
    if (!hint) return
    if (hint.cost > 0 && (contestID || !problem?.is_solved)) {
      const message = contestID ? `该提示记入 ${hint.cost} 分的赛内提示成本。确认解锁？`
        : `该提示成本 ${hint.cost} 分，将从本题首次解题积分中扣除。确认解锁？`
      if (!window.confirm(message)) return
    }
    setPendingHint(hintID)
    try {
      const updated = await unlockProblemHint(hintID, contestID)
      setHints((prev) =>
        prev.map((h) =>
          h.id === hintID ? { ...h, ...updated, is_unlocked: true } : h,
        ),
      )
    } catch (err) {
      const message = err instanceof Error ? err.message : '解锁提示失败'
      window.alert(message)
    } finally {
      setPendingHint(null)
    }
  }

  return (
    <div className="w-full max-w-6xl mx-auto">
      {contestID && (
        <div className="mb-4 text-sm bg-blue-50 border border-blue-100 text-blue-700 rounded-lg px-4 py-3 flex items-center justify-between gap-3">
          <span>当前提交将按赛事上下文计分（Contest ID: {contestID}）。</span>
          <Link
            to={`/contest/${contestID}`}
            className="font-semibold hover:underline whitespace-nowrap"
          >
            返回赛事
          </Link>
        </div>
      )}

      {isLocked && (
        <div className="mb-4 text-sm bg-amber-50 border border-amber-100 text-amber-800 rounded-lg px-4 py-3">
          本题受前置题目锁定，请先解出所有前置题。
        </div>
      )}

      <div className="mb-4 flex items-center justify-between gap-3">
        <h2 className="text-xl font-medium">{problem.title}</h2>
        {canEditProblem && (
          <Link
            to={`/problems/${problem.id}/edit`}
            className="inline-flex items-center rounded-lg border border-blue-200 bg-blue-50 px-4 py-2 text-sm font-semibold text-blue-700 hover:bg-blue-100"
          >
            编辑题目
          </Link>
        )}
      </div>

      <div className="grid grid-cols-1 xl:grid-cols-[minmax(0,1fr)_320px] gap-5">
        <section className="space-y-5">
          <div className="min-w-0 space-y-3 rounded-xl bg-white p-5 text-gray-700 shadow-sm">
            <h3 className="font-semibold">题目描述</h3>
            <ProblemMarkdown source={problem.description} emptyText="暂无题目描述。" />
          </div>

          <div className="bg-white p-5 rounded-xl shadow-sm space-y-4">
            <div className="grid grid-cols-2 md:grid-cols-3 gap-4">
              <div>
                <div className="text-sm text-gray-500">分类</div>
                <div className="font-medium">{categoryLabel(problem.category)}</div>
              </div>
              <div>
                <div className="text-sm text-gray-500">题目类型</div>
                <div className="font-medium">
                  {problem.type === 'static' ? '静态题' : '容器题'}
                </div>
              </div>
              <div>
                <div className="text-sm text-gray-500">分值</div>
                <div className="font-medium">{problem.points}</div>
              </div>
              <div>
                <div className="text-sm text-gray-500">难度</div>
                <div className="font-medium">
                  {problem.difficulty} ({difficultyLabel(problem.difficulty)})
                </div>
              </div>
              <div>
                <div className="text-sm text-gray-500">状态</div>
                <div className="font-medium">{problem.is_solved ? '已解出' : '未解出'}</div>
              </div>
              <div>
                <div className="text-sm text-gray-500">解题人数</div>
                <div className="font-medium">{problem.solves_count ?? problem.solve_count ?? 0}</div>
              </div>
              <div className="col-span-2 md:col-span-1">
                <div className="text-sm text-gray-500 mb-1">标签</div>
                {problem.tags.length === 0 ? (
                  <div className="text-sm text-gray-400">暂无标签</div>
                ) : (
                  <div className="flex flex-wrap gap-2">
                    {problem.tags.map((tag) => (
                      <span
                        key={tag}
                        className="text-xs px-2 py-1 rounded-full bg-slate-100 text-slate-700 border border-slate-200 font-medium"
                      >
                        # {tag}
                      </span>
                    ))}
                  </div>
                )}
              </div>
            </div>

            {problem.flag_example && (
              <div className="pt-3 border-t border-gray-100">
                <span className="text-xs text-gray-400">Flag 格式</span>
                <code className="ml-2 px-2 py-0.5 bg-gray-100 rounded text-sm font-mono text-gray-600">
                  {problem.flag_example}
                </code>
              </div>
            )}

            <div className="pt-3 border-t border-gray-100">
              <label className="block text-sm font-medium text-gray-700">提交 Flag</label>
              <div className="mt-2 flex gap-2 items-center">
                <input
                  value={flag}
                  onChange={(e) => setFlag(e.target.value)}
                  className="flex-1 min-w-0 border rounded px-3 py-2 disabled:bg-gray-100"
                  placeholder="FLAG{...}"
                  disabled={isLocked || submitting || Boolean(currentRequest) || Boolean(contestID && (contestEnded || !activeDeadline))}
                />
                <button
                  onClick={submit}
                  disabled={isLocked || submitting || Boolean(currentRequest) || Boolean(contestID && (contestEnded || !activeDeadline))}
                  className="bg-blue-600 text-white px-4 py-2 rounded whitespace-nowrap flex-shrink-0 hover:bg-blue-700 disabled:opacity-60"
                >
                  提交
                </button>
              </div>
              {contestID && (
                <div className="mt-2 space-y-1 text-sm text-gray-700">
                  <p>比赛倒计时：{!activeDeadline ? '正在确认' : contestSeconds === null ? '暂无结束时间' : contestSeconds > 0 ? formatRemaining(contestSeconds) : '已结束'}</p>
                  <p><strong>卡点提交不保证成功。</strong></p>
                  <p>请在比赛倒计时结束前提交。倒计时结束后，页面不再接受新作答；已发送的请求可继续等待结果。遇到网络异常或回执丢失，以服务端受理记录为准。</p>
                  {contestEnded && waitingForContest && <p>比赛已结束，正在处理已发送的提交</p>}
                  {currentRequest && <p>请求编号：{currentRequest.id}</p>}
                  {unconfirmedRequestIDs.length > 0 && <p>未查到记录的请求编号：{unconfirmedRequestIDs.join('，')}</p>}
                  {currentRequest?.status === 'unknown' && <div className="flex gap-3">
                    <button disabled={submitting} className="text-blue-700 underline disabled:opacity-60" onClick={() => setContestRequest({ ...currentRequest, status: 'pending' })}>查询提交结果</button>
                    {sentContestRequest?.key === requestStorageKey && <button disabled={submitting} className="text-blue-700 underline disabled:opacity-60" onClick={() => { if (sentContestRequest?.key === requestStorageKey) void sendSubmission(sentContestRequest.body) }}>重试原提交</button>}
                    {canEndMissingQuery && <button disabled={submitting} className="text-blue-700 underline disabled:opacity-60" onClick={endMissingQuery}>结束此次查询，继续作答</button>}
                  </div>}
                  {deadlineError && <p role="alert">{deadlineError}</p>}
                </div>
              )}
              {msg && <div className="mt-2 text-sm text-gray-700">{msg}</div>}
            </div>
          </div>

          {problem.prerequisites && problem.prerequisites.length > 0 && (
            <PrerequisitesSection items={problem.prerequisites} />
          )}

          {hints.length > 0 && (
            <HintSection
              hints={hints}
              practiceSolved={!contestID && Boolean(problem.is_solved)}
              onUnlock={handleUnlockHint}
              pending={pendingHint}
            />
          )}

          {problem.attachment && (
            <div className="bg-white p-4 rounded-xl shadow-sm">
              <h4 className="font-medium mb-3">题目附件</h4>
              <div className="flex items-center justify-between gap-3 p-3 rounded-lg border border-gray-200 bg-gray-50">
                <div className="min-w-0">
                  <div className="text-sm font-medium text-gray-800 truncate">
                    {problem.attachment.name}
                  </div>
                  {formatAttachmentSize(problem.attachment.size) && (
                    <div className="text-xs text-gray-500 mt-0.5">
                      {formatAttachmentSize(problem.attachment.size)}
                    </div>
                  )}
                  {problem.attachment.sha256 && (
                    <div className="text-[11px] font-mono text-gray-400 mt-0.5 truncate">
                      SHA256: {problem.attachment.sha256.slice(0, 16)}…
                    </div>
                  )}
                </div>
                <a
                  href={problem.attachment.url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center px-3 py-1.5 rounded-md bg-blue-600 text-white text-sm hover:bg-blue-700 whitespace-nowrap"
                >
                  下载
                </a>
              </div>
            </div>
          )}

          {isContainerProblem && (
            <div className="bg-white p-4 rounded-xl shadow-sm border border-blue-100">
              <div className="mb-2 flex items-center justify-between">
                <h4 className="font-medium text-gray-900">容器实例</h4>
                <span className="text-xs px-2 py-0.5 rounded-full bg-blue-50 text-blue-700 border border-blue-200">
                  k3s
                </span>
              </div>

              {instanceState.status === 'idle' && (
                <p className="text-sm text-gray-500">
                  当前无实例，点击下方按钮启动容器实例。
                </p>
              )}
              {instanceState.status === 'task_pending' && (
                <p className="text-sm text-gray-500" role="status">{instanceState.note}</p>
              )}
              {instanceState.status === 'stopping' && (
                <p className="text-sm text-gray-500">
                  正在销毁容器实例（Ingress -&gt; Service -&gt; Pod）...
                </p>
              )}
              {instanceState.status === 'running' && (
                <div className="space-y-2">
                  <div className="text-xs text-gray-500">连接信息</div>
                  {problem.connection_info?.http && (
                    <a
                      href={problem.connection_info.http}
                      target="_blank"
                      rel="noreferrer"
                      className="block px-3 py-2 rounded-lg bg-blue-50 border border-blue-100 text-sm font-mono text-blue-700 hover:bg-blue-100 break-all"
                    >
                      HTTP: {problem.connection_info.http}
                    </a>
                  )}
                  {problem.connection_info?.tcp && (
                    <div className="px-3 py-2 rounded-lg bg-gray-50 border border-gray-200 text-sm font-mono break-all">
                      TCP: {problem.connection_info.tcp}
                    </div>
                  )}
                  {!problem.connection_info?.http && !problem.connection_info?.tcp && instanceState.endpoint && (
                    <div className="px-3 py-2 rounded-lg bg-gray-50 border border-gray-200 text-sm font-mono break-all">
                      {instanceState.endpoint}
                    </div>
                  )}
                  {                    (countdown !== null && countdown > 0) && (
                      <div className="text-xs text-gray-500">
                        剩余时间：{formatRemaining(countdown)}
                      </div>
                    )}
                  <div className="text-xs text-gray-500">{instanceState.note}</div>
                </div>
              )}
              {instanceState.status === 'failed' && (
                <div className="text-sm text-red-600 bg-red-50 border border-red-100 rounded-lg px-3 py-2">
                  {instanceState.note || '实例状态异常，请重试。'}
                </div>
              )}

              <div className="mt-3 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <button
                  onClick={startRealInstance}
                  disabled={
                    instanceState.status === 'task_pending' || instanceState.status === 'stopping'
                  }
                  className="w-full bg-blue-600 text-white px-4 py-2 rounded hover:bg-blue-700 disabled:opacity-60"
                >
                  {instanceState.status === 'task_pending'
                    ? '启动中...'
                    : instanceState.status === 'running'
                      ? '续期/重启实例'
                      : '启动容器实例'}
                </button>
                <button
                  onClick={destroyRealInstance}
                  disabled={
                    instanceState.status === 'idle' ||
                    instanceState.status === 'task_pending' ||
                    instanceState.status === 'stopping'
                  }
                  className="w-full bg-gray-700 text-white px-4 py-2 rounded hover:bg-gray-800 disabled:opacity-60"
                >
                  {instanceState.status === 'stopping' ? '销毁中...' : isSharedDeployment ? '退出共享视图' : '销毁实例'}
                </button>
              </div>
            </div>
          )}
        </section>

        <aside className="xl:sticky xl:top-24 self-start">
          <div className="bg-white p-4 rounded-xl shadow-sm">
            <h4 className="font-medium mb-2">历史提交（最近 20 条）</h4>
            {submissionsLoading ? (
              <div className="text-sm text-gray-500">加载提交记录中...</div>
            ) : submissions.length === 0 ? (
              <div className="text-sm text-gray-500">尚无提交记录</div>
            ) : (
              <ul className="space-y-2 text-sm">
                {submissions.slice(0, 20).map((s, idx) => (
                  <li
                    key={idx}
                    className={`px-3 py-2 rounded ${s.correct ? 'bg-green-50' : 'bg-red-50'}`}
                  >
                    <div className="flex justify-between gap-3">
                      <div className="truncate">{s.flag}</div>
                      <div className="text-xs text-gray-500 whitespace-nowrap">
                        {new Date(s.time).toLocaleString()}
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </aside>
      </div>
    </div>
  )
}
