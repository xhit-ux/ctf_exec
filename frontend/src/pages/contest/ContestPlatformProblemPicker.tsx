import { useEffect, useState } from 'react'
import Pagination from '../../components/common/Pagination'
import { addContestChallenge, ContestPlatformProblem, fetchContestPlatformProblems } from '../../utils/contestApi'
import { fromUnknownError } from '../../utils/error'

type Props = {
  contestID: string
  onBound: () => void
  onClose: () => void
}

export default function ContestPlatformProblemPicker({ contestID, onBound, onClose }: Props) {
  const [keyword, setKeyword] = useState('')
  const [category, setCategory] = useState('')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(10)
  const [result, setResult] = useState({ items: [] as ContestPlatformProblem[], total: 0, page: 1 })
  const [selected, setSelected] = useState<ContestPlatformProblem | null>(null)
  const [score, setScore] = useState('')
  const [busy, setBusy] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError('')
    fetchContestPlatformProblems(keyword, category, page, pageSize, controller.signal)
      .then((catalog) => {
        if (!controller.signal.aborted) setResult(catalog)
      })
      .catch((err) => {
        if (!controller.signal.aborted) setError(fromUnknownError(err, '获取平台题目失败'))
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [keyword, category, page, pageSize])

  const contestScore = Number(score)
  const bind = async () => {
    if (!selected || !Number.isInteger(contestScore) || contestScore <= 0) return
    setBusy(true)
    setError('')
    try {
      await addContestChallenge(contestID, { challenge_id: selected.id, contest_score: contestScore })
      onBound()
    } catch (err) {
      setError(fromUnknownError(err, '选用平台题目失败'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="glass-soft space-y-3 p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold text-gray-900">选择平台题目</h3>
        <button type="button" className="btn-secondary" disabled={busy} onClick={onClose}>取消</button>
      </div>
      <div className="flex flex-wrap gap-2">
        <input className="glass-input w-auto" aria-label="按题名搜索" placeholder="按题名搜索" maxLength={128} value={keyword} onChange={(event) => { setKeyword(event.target.value); setPage(1) }} />
        <select className="glass-input w-auto" aria-label="平台题目分类" value={category} onChange={(event) => { setCategory(event.target.value); setPage(1) }}>
          <option value="">全部分类</option>
          {['web', 'pwn', 'crypto', 'reverse', 'misc'].map((item) => <option key={item} value={item}>{item}</option>)}
        </select>
      </div>
      {error && <p role="alert" className="text-sm text-red-600">{error}</p>}
      {loading ? <p className="text-sm text-gray-500">题目加载中</p> : result.items.length === 0 ? <p className="text-sm text-gray-500">没有可选题目</p> : (
        <>
          <div className="divide-y divide-gray-100">
            {result.items.map((item) => (
              <label key={item.id} className="flex items-center gap-2 py-2 text-sm">
                <input type="radio" name="platform-problem" disabled={busy} checked={selected?.id === item.id} onChange={() => setSelected(item)} />
                <span className="font-medium">{item.title}</span>
                <span className="text-gray-500">{item.category}</span>
              </label>
            ))}
          </div>
          <Pagination total={result.total} page={result.page} pageSize={pageSize} onPageChange={setPage} onPageSizeChange={setPageSize} />
        </>
      )}
      {selected && (
        <div className="space-y-2">
          <p className="text-sm text-gray-700">已选「{selected.title}」。选入成功后将暂停该题的平台练习。</p>
          <div className="flex flex-wrap gap-2">
            <input className="glass-input w-auto" aria-label="赛事固定分" placeholder="赛事固定分" type="number" min={1} step={1} value={score} onChange={(event) => setScore(event.target.value)} />
            <button type="button" className="btn-primary" disabled={busy || !Number.isInteger(contestScore) || contestScore <= 0} onClick={bind}>选入赛事</button>
          </div>
        </div>
      )}
    </section>
  )
}
