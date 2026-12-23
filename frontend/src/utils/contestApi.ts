import { apiUrl } from './api'
import { apiFetch } from './authClient'
import { readSafeErrorMessage } from './error'

export type Contest = {
  id: string
  title: string
  description: string
  cover_image?: string
  visibility: 'public' | 'invite_only' | 'private'
  start_time?: string | null
  end_time?: string | null
  cancelled_at?: string | null
  cancellation_reason?: string
  scoring_type?: string
  created_at?: string
  updated_at?: string
  server_time?: string
  round_id?: string
  schedule_version?: number
  is_participant: boolean
  admin_role?: 'admin' | 'observer'
  summary_only?: boolean
}

export type ContestStatus = 'upcoming' | 'running' | 'ended' | 'cancelled'

export type ContestEnrollment = {
  status: '' | 'pending' | 'approved' | 'rejected'
  team_id?: string
}

export type ContestInvitation = {
  id: string
  expires_at: string
  uses_remaining: number
  revoked_at?: string
}

// v3.0：赛事题目实例（contest_challenges 行）。current_score 由后端按多项式实时计算。
export type ContestChallenge = {
  id: string
  problem_id: string
  title: string
  category?: string
  difficulty?: string
  contest_score: number
  current_score: number
  is_dynamic_score: boolean
  initial_score?: number | null
  min_score?: number | null
  decay_constant?: number | null
  solve_count?: number
  is_solved?: boolean
  is_locked?: boolean
  sort_order?: number
}

export type ContestPublicationPlan = {
  problem_id: string
  public_at: string | null
}

export type ContestPlatformProblem = {
  id: string
  title: string
  category: string
}

// v3.0：管理端绑定/更新所用 5 字段计分配置。
export type ContestChallengeBindPayload = {
  challenge_id: string
  contest_score?: number | null
  is_dynamic_score?: boolean
  initial_score?: number | null
  min_score?: number | null
  decay_constant?: number | null
  sort_order?: number | null
}

export type ContestChallengeUpdatePayload = {
  contest_score?: number | null
  is_dynamic_score?: boolean
  initial_score?: number | null
  min_score?: number | null
  decay_constant?: number | null
  sort_order?: number | null
}

export type ContestScoreboardEntry = {
  rank: number
  user_id?: string
  team_id?: string
  username?: string
  display_name?: string
  name?: string
  score: number
  solved_count: number
  last_solve_time?: string | null
}

export type ContestParticipantItem = {
  id: string
  contest_id: string
  user_id?: string
  team_id?: string
  username?: string
  display_name?: string
  team_name?: string
  status: string
  registered_at: string
}

export type ContestSubmissionItem = {
  id: string
  user_id?: string
  team_id?: string
  problem_id: number
  contest_id?: string
  is_correct: boolean
  score_awarded: number
  ip_address?: string
  created_at: string
  username?: string
  display_name?: string
  team_name?: string
  problem_title?: string
}

export type CreateAdminProblemPayload = {
  title: string
  category: string
  type?: 'static' | 'dynamic'
  points: number
  difficulty: string
  description: string
  tags: string[]
  flag: string
  flag_rule?: string
  flag_example?: string
  docker_image?: string
  run_command?: string
  scope?: 'platform' | 'contest'
  contest_id?: string
  status?: 'draft' | 'review' | 'published' | 'archived'
  visible_from?: string | null
  visible_to?: string | null
}

export type AdminProblem = {
  id: number
  title: string
  category: string
  type: 'static' | 'dynamic'
  points: number
  difficulty: string
  description: string
  tags: string[]
  scope: 'platform' | 'contest'
  contest_id?: string
  status: 'draft' | 'review' | 'published' | 'archived'
  flag_rule?: string
  flag_example?: string
  docker_image?: string
  run_command?: string
  visible_from?: string | null
  visible_to?: string | null
}

export type ContestAdmin = {
  id: string
  contest_id: string
  user_id: string
  username: string
  role: 'admin' | 'observer'
  granted_by?: string
  granted_at: string
}

export type PagedResult<T> = {
  items: T[]
  page: number
  page_size: number
  total: number
  total_pages: number
}

function asArray<T>(payload: unknown): T[] {
  if (Array.isArray(payload)) return payload as T[]
  if (payload && typeof payload === 'object') {
    const dict = payload as Record<string, unknown>
    if (Array.isArray(dict.items)) return dict.items as T[]
    if (Array.isArray(dict.data)) return dict.data as T[]
    if (Array.isArray(dict.list)) return dict.list as T[]
  }
  return []
}

async function mustOK(response: Response, fallback: string): Promise<void> {
  if (response.ok) return
  const message = await readSafeErrorMessage(response.clone(), fallback)
  throw new Error(message)
}

export async function fetchContests(page: number, keyword: string, status: ContestStatus | '') {
  const params = new URLSearchParams({ page: String(page), keyword: keyword.trim(), status })
  const response = await apiFetch(apiUrl(`/api/contests?${params}`))
  await mustOK(response, '获取赛事列表失败')
  return { items: await response.json() as Contest[], hasMore: response.headers.get('X-Has-More') === 'true' }
}

export async function fetchContestDetail(contestID: string): Promise<Contest> {
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}`))
  await mustOK(response, '获取赛事详情失败')
  return await response.json() as Contest
}

export async function cancelContest(contestID: string, reason: string): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/cancel`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ reason }),
  })
  await mustOK(response, '取消赛事失败')
}

export async function fetchContestChallenges(contestID: string): Promise<ContestChallenge[]> {
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}/challenges`))
  await mustOK(response, '获取赛事题目失败')
  return asArray<ContestChallenge>(await response.json())
}

export async function fetchContestPlatformProblems(keyword: string, category: string, page: number, pageSize: number, signal: AbortSignal): Promise<{ items: ContestPlatformProblem[]; total: number; page: number }> {
  const params = new URLSearchParams({ q: keyword.trim(), category, page: String(page), page_size: String(pageSize) })
  const response = await apiFetch(apiUrl(`/api/problems?${params}`), { signal }, { disableGlobalError: true })
  await mustOK(response, '获取平台题目失败')
  return await response.json()
}

export async function fetchContestScoreboard(contestID: string, type: 'user' | 'team'): Promise<ContestScoreboardEntry[]> {
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}/scoreboard?type=${type}&limit=50`))
  await mustOK(response, '获取赛事榜单失败')
  return asArray<ContestScoreboardEntry>(await response.json())
}

export async function joinContest(contestID: string, payload?: { team_id?: string; invite_code?: string }): Promise<{ status: ContestEnrollment['status']; message: string }> {
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}/join`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload || {}),
  })
  await mustOK(response, '报名失败')
  return response.json()
}

export async function fetchContestEnrollment(contestID: string): Promise<ContestEnrollment> {
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}/enrollment`))
  await mustOK(response, '获取报名状态失败')
  return response.json()
}

export async function leaveContest(contestID: string, payload?: { team_id?: string }): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}/leave`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload || {}),
  })
  await mustOK(response, '退赛失败')
}

export async function fetchContestParticipants(contestID: string, page = 1, pageSize = 20): Promise<PagedResult<ContestParticipantItem>> {
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}/participants?page=${page}&page_size=${pageSize}`))
  await mustOK(response, '获取参赛者失败')
  return await response.json() as PagedResult<ContestParticipantItem>
}

export type ContestEnrollmentPolicy = { review_required: boolean; max_entries: number }

export async function fetchContestReviewPolicy(contestID: string): Promise<ContestEnrollmentPolicy> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/enrollment-policy`))
  await mustOK(response, '读取审核设置失败')
  return response.json()
}

export async function updateContestReviewPolicy(contestID: string, policy: ContestEnrollmentPolicy): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/enrollment-policy`), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(policy),
  })
  await mustOK(response, '保存审核设置失败')
}

export async function reviewContestEnrollment(contestID: string, participantID: string, status: 'approved' | 'rejected', reason: string): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/enrollments/${participantID}`), {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ status, reason }),
  })
  await mustOK(response, '审核报名失败')
}

export async function fetchContestInvitations(contestID: string, page: number): Promise<{ items: ContestInvitation[]; total: number }> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/invitations?page=${page}&page_size=20`))
  await mustOK(response, '获取邀请失败')
  return response.json()
}

export async function createContestInvitation(contestID: string, uses: number, expiresAt: string): Promise<{ invitation: ContestInvitation; code: string }> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/invitations`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ uses, expires_at: expiresAt }),
  })
  await mustOK(response, '创建邀请失败')
  return response.json()
}

export async function revokeContestInvitation(contestID: string, invitationID: string): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/invitations/${invitationID}`), { method: 'DELETE' })
  await mustOK(response, '撤销邀请失败')
}

export async function fetchContestMySubmissions(contestID: string, page = 1, pageSize = 20, result: '' | 'correct' | 'wrong' = ''): Promise<PagedResult<ContestSubmissionItem>> {
  const query = new URLSearchParams({ page: String(page), page_size: String(pageSize), result })
  const response = await apiFetch(apiUrl(`/api/contests/${contestID}/my-submissions?${query}`))
  await mustOK(response, '获取我的提交失败')
  return await response.json() as PagedResult<ContestSubmissionItem>
}

export async function fetchContestAdmins(contestID: string): Promise<ContestAdmin[]> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/admins`))
  await mustOK(response, '获取赛事管理员失败')
  return asArray<ContestAdmin>(await response.json())
}

export async function updateContest(contestID: string, payload: {
  title: string
  description: string
  cover_image: string
  visibility: 'public' | 'invite_only' | 'private'
  start_time: string | null
  end_time: string | null
  scoring_type: string
}): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}`), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  await mustOK(response, '更新赛事失败')
}

export async function addContestChallenge(
  contestID: string,
  payload: ContestChallengeBindPayload,
): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/challenges`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  await mustOK(response, '添加赛事题目失败')
}

export async function updateContestChallenge(
  contestID: string,
  contestChallengeID: string,
  payload: ContestChallengeUpdatePayload,
): Promise<void> {
  const response = await apiFetch(
    apiUrl(`/api/admin/contests/${contestID}/challenges/${encodeURIComponent(contestChallengeID)}`),
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    },
  )
  await mustOK(response, '更新赛事题目计分失败')
}

export async function fetchContestPublicationPlans(contestID: string): Promise<ContestPublicationPlan[]> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/challenges/publication-plans`))
  await mustOK(response, '获取赛事题目公开时间失败')
  return await response.json() as ContestPublicationPlan[]
}

export async function saveContestPublicationPlans(contestID: string, items: ContestPublicationPlan[]): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/challenges/publication-plans`), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items }),
  })
  await mustOK(response, '保存赛事题目公开时间失败')
}

export async function createAdminProblem(payload: CreateAdminProblemPayload): Promise<void> {
  const response = await apiFetch(apiUrl('/api/admin/problems'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  await mustOK(response, '发布题目失败')
}

export async function updateAdminProblem(problemID: number, payload: CreateAdminProblemPayload): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/problems/${problemID}`), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  await mustOK(response, '更新题目失败')
}

export async function fetchAdminProblem(problemID: number): Promise<AdminProblem> {
  const response = await apiFetch(apiUrl(`/api/admin/problems/${problemID}`))
  await mustOK(response, '获取题目详情失败')
  return await response.json() as AdminProblem
}

export async function fetchAdminProblems(params?: {
  keyword?: string
  scope?: 'platform' | 'contest' | ''
  status?: 'draft' | 'review' | 'published' | 'archived' | ''
}): Promise<AdminProblem[]> {
  const search = new URLSearchParams()
  if (params?.keyword) search.set('keyword', params.keyword)
  if (params?.scope) search.set('scope', params.scope)
  if (params?.status) search.set('status', params.status)

  const suffix = search.toString() ? `?${search.toString()}` : ''
  const response = await apiFetch(apiUrl(`/api/admin/problems${suffix}`))
  await mustOK(response, '获取管理端题目列表失败')
  const body = await response.json() as { items?: AdminProblem[] }
  return Array.isArray(body?.items) ? body.items : []
}

export async function removeContestChallenge(
  contestID: string,
  contestChallengeID: string,
): Promise<void> {
  const response = await apiFetch(
    apiUrl(`/api/admin/contests/${contestID}/challenges/${encodeURIComponent(contestChallengeID)}`),
    { method: 'DELETE' },
  )
  await mustOK(response, '移除赛事题目失败')
}

export async function addContestAdmin(contestID: string, payload: { username: string; role: 'admin' | 'observer' }): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/admins`), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  await mustOK(response, '添加赛事管理员失败')
}

export async function removeContestAdmin(contestID: string, username: string): Promise<void> {
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/admins/${encodeURIComponent(username)}`), {
    method: 'DELETE',
  })
  await mustOK(response, '移除赛事管理员失败')
}

export async function fetchAdminContests(params?: {
  page?: number
  page_size?: number
  keyword?: string
  visibility?: 'public' | 'invite_only' | 'private' | ''
}): Promise<PagedResult<Contest>> {
  const search = new URLSearchParams()
  if (params?.page) search.set('page', String(params.page))
  if (params?.page_size) search.set('page_size', String(params.page_size))
  if (params?.keyword) search.set('keyword', params.keyword)
  if (params?.visibility) search.set('visibility', params.visibility)

  const suffix = search.toString() ? `?${search.toString()}` : ''
  const response = await apiFetch(apiUrl(`/api/admin/contests${suffix}`))
  await mustOK(response, '获取赛事管理列表失败')
  return await response.json() as PagedResult<Contest>
}

export async function createContest(payload: {
  title: string
  description: string
  cover_image: string
  visibility: 'public' | 'invite_only' | 'private'
  start_time: string | null
  end_time: string | null
  scoring_type: string
}): Promise<Contest> {
  const response = await apiFetch(apiUrl('/api/admin/contests'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  })
  await mustOK(response, '创建赛事失败')
  return await response.json() as Contest
}

export async function fetchContestSubmissions(contestID: string, params?: {
  page?: number
  page_size?: number
  user_id?: string
  team_id?: string
  problem_id?: string
  result?: 'correct' | 'wrong' | ''
}): Promise<PagedResult<ContestSubmissionItem>> {
  const search = new URLSearchParams()
  if (params?.page) search.set('page', String(params.page))
  if (params?.page_size) search.set('page_size', String(params.page_size))
  if (params?.user_id) search.set('user_id', params.user_id)
  if (params?.team_id) search.set('team_id', params.team_id)
  if (params?.problem_id) search.set('problem_id', params.problem_id)
  if (params?.result) search.set('result', params.result)

  const suffix = search.toString() ? `?${search.toString()}` : ''
  const response = await apiFetch(apiUrl(`/api/admin/contests/${contestID}/submissions${suffix}`))
  await mustOK(response, '获取赛事提交审计失败')
  return await response.json() as PagedResult<ContestSubmissionItem>
}
