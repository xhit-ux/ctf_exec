import { useEffect, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import PageHeader from '../components/common/PageHeader'
import Pagination from '../components/common/Pagination'
import ProblemCard from '../components/problem/ProblemCard'
import { useAuth } from '../context/AuthContext'
import { apiUrl } from '../utils/api'
import { apiFetch } from '../utils/authClient'
import { fromUnknownError, readSafeErrorMessage } from '../utils/error'
import { normalizeProblemList } from '../utils/problemView'
import type { ProblemView } from '../utils/problemView'

const initialFilters = { q: '', category: '', difficulty: '', type: '', tag: '', solved: '', locked: '', sort: 'newest' }
const initialPage = { items: [] as ProblemView[], total: 0, page: 1 }

export default function Problems() {
  const { user, isAuthenticated, isLoading: authLoading } = useAuth()
  const [searchParams] = useSearchParams()
  const initialQuery = (searchParams.get('q') ?? searchParams.get('keyword') ?? '').slice(0, 128)
  const [filters, setFilters] = useState(() => ({ ...initialFilters, q: initialQuery }))
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [catalog, setCatalog] = useState(initialPage)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  const isPublisher = user?.role === 'root' || user?.role === 'site_admin' || user?.role === 'contest_admin'

  useEffect(() => {
    setFilters(previous => previous.q === initialQuery ? previous : { ...previous, q: initialQuery })
    setPage(1)
  }, [initialQuery])

  useEffect(() => {
    if (authLoading) return
    const controller = new AbortController()
    const params = new URLSearchParams({ page: String(page), page_size: String(pageSize) })
    for (const [key, value] of Object.entries(filters)) {
      if (!isAuthenticated && (key === 'solved' || key === 'locked')) continue
      if (value.trim()) params.set(key, value.trim())
    }
    setLoading(true)
    setError('')
    const timer = window.setTimeout(async () => {
      try {
        const response = await apiFetch(apiUrl(`/api/problems?${params}`), { signal: controller.signal }, {
          disableGlobalError: true,
        })
        if (!response.ok) throw new Error(await readSafeErrorMessage(response, '加载题目失败'))
        const data = await response.json() as { items: unknown; total: number; page: number }
        if (!controller.signal.aborted) {
          setCatalog({ items: normalizeProblemList(data.items), total: data.total, page: data.page })
        }
      } catch (err) {
        if (!controller.signal.aborted) setError(fromUnknownError(err, '加载题目失败'))
      } finally {
        if (!controller.signal.aborted) setLoading(false)
      }
    }, 200)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [authLoading, filters, isAuthenticated, page, pageSize, reload])

  const changeFilter = (name: keyof typeof initialFilters, value: string) => {
    setFilters(previous => ({ ...previous, [name]: value }))
    setPage(1)
  }

  return (
    <div className="grid w-full max-w-7xl grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_18rem]">
      <div className="lg:col-span-2">
        <PageHeader
          title="题目大厅"
          subtitle={authLoading || loading || error ? undefined : `共 ${catalog.total} 题`}
          actions={isAuthenticated && isPublisher && (
            <Link className="btn-secondary" to={user?.role === 'contest_admin' ? '/contests' : '/problems/new'}>
              {user?.role === 'contest_admin' ? '进入赛事发布空间' : '发布题目'}
            </Link>
          )}
        />

      </div>
      <div className="row-start-3 min-w-0 lg:col-start-1 lg:row-start-2">
        {authLoading || loading ? (
          <p role="status" className="py-10 text-center text-gray-600">正在加载题目</p>
        ) : error ? (
          <div role="alert" className="rounded-xl border border-gray-200 bg-white p-6 text-center">
            <p>{error}</p>
            <button type="button" className="btn-secondary mt-3" onClick={() => setReload(reload + 1)}>重试</button>
          </div>
        ) : catalog.items.length === 0 ? (
          <p className="rounded-xl border border-gray-200 bg-white p-8 text-center text-gray-600">没有符合条件的题目</p>
        ) : (
          <div className="space-y-5">
            {!isAuthenticated && <p className="text-sm text-gray-600">登录后可查看题面和个人进度。</p>}
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
              {catalog.items.map(problem => (
                <Link key={problem.id} to={`/problems/${problem.id}`} className="block h-full rounded-xl">
                  <ProblemCard p={problem} showProgress={isAuthenticated} />
                </Link>
              ))}
            </div>
            <Pagination
              page={catalog.page}
              pageSize={pageSize}
              total={catalog.total}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
            />
          </div>
        )}
      </div>

      <aside aria-label="题目筛选" className="row-start-2 lg:col-start-2">
        <div className="grid grid-cols-2 gap-3 rounded-xl border border-amber-100 bg-white p-4 shadow-sm lg:sticky lg:top-24 lg:grid-cols-1">
          <label className="col-span-2 text-sm font-medium lg:col-span-1">
            搜索题目
            <input
              className="field-input mt-1"
              placeholder="名称、描述或标签"
              maxLength={128}
              value={filters.q}
              onChange={event => changeFilter('q', event.target.value)}
            />
          </label>
          <label className="min-w-0 text-sm font-medium">
            分类
            <select className="field-select mt-1 w-full" value={filters.category} onChange={event => changeFilter('category', event.target.value)}>
              <option value="">全部分类</option>
              <option value="web">Web</option>
              <option value="pwn">Pwn</option>
              <option value="crypto">Crypto</option>
              <option value="reverse">Reverse</option>
              <option value="misc">Misc</option>
            </select>
          </label>
          <label className="min-w-0 text-sm font-medium">
            难度
            <select className="field-select mt-1 w-full" value={filters.difficulty} onChange={event => changeFilter('difficulty', event.target.value)}>
              <option value="">全部难度</option>
              <option value="easy">简单</option>
              <option value="medium">中等</option>
              <option value="hard">困难</option>
              <option value="expert">专家</option>
            </select>
          </label>
          <label className="min-w-0 text-sm font-medium">
            题目类型
            <select className="field-select mt-1 w-full" value={filters.type} onChange={event => changeFilter('type', event.target.value)}>
              <option value="">全部类型</option>
              <option value="static">静态题</option>
              <option value="container_web">Web 容器题</option>
              <option value="container_tcp">TCP 容器题</option>
            </select>
          </label>
          <label className="min-w-0 text-sm font-medium">
            标签
            <input className="field-input mt-1" placeholder="完整标签" maxLength={64} value={filters.tag}
              onChange={event => changeFilter('tag', event.target.value)} />
          </label>
          {isAuthenticated && (
            <>
              <label className="min-w-0 text-sm font-medium">
                解题
                <select className="field-select mt-1 w-full" value={filters.solved} onChange={event => changeFilter('solved', event.target.value)}>
                  <option value="">全部状态</option>
                  <option value="true">已解</option>
                  <option value="false">未解</option>
                </select>
              </label>
              <label className="min-w-0 text-sm font-medium">
                前置题
                <select className="field-select mt-1 w-full" value={filters.locked} onChange={event => changeFilter('locked', event.target.value)}>
                  <option value="">全部状态</option>
                  <option value="false">可作答</option>
                  <option value="true">待完成前置题</option>
                </select>
              </label>
            </>
          )}
          <label className="min-w-0 text-sm font-medium">
            排序
            <select className="field-select mt-1 w-full" value={filters.sort} onChange={event => changeFilter('sort', event.target.value)}>
              <option value="newest">最近发布</option>
              <option value="score">分值优先</option>
              <option value="solves">解题人数优先</option>
            </select>
          </label>
          <button type="button" className="btn-secondary self-end" onClick={() => {
            setFilters(initialFilters)
            setPage(1)
          }}>
            清空筛选
          </button>
        </div>
      </aside>
    </div>
  )
}
