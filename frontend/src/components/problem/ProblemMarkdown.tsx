import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'

export default function ProblemMarkdown({ source, emptyText, skipHtml = false }: { source: string; emptyText: string; skipHtml?: boolean }) {
  if (!source.trim()) return <p className="text-gray-500">{emptyText}</p>

  return (
    <div className="max-w-full space-y-3 break-words leading-relaxed
      [&_a]:text-blue-700 [&_a]:underline [&_blockquote]:border-l-4 [&_blockquote]:pl-3
      [&_code]:rounded [&_code]:bg-gray-100 [&_code]:px-1 [&_h1]:text-xl [&_h1]:font-semibold
      [&_h2]:text-lg [&_h2]:font-semibold [&_h3]:font-semibold [&_img]:max-w-full
      [&_ol]:list-decimal [&_ol]:pl-6 [&_pre]:overflow-x-auto [&_pre]:rounded-lg
      [&_pre]:bg-gray-100 [&_pre]:p-3 [&_pre_code]:p-0
      [&_table]:block [&_table]:overflow-x-auto [&_td]:border [&_td]:px-2 [&_td]:py-1
      [&_th]:border [&_th]:bg-gray-100 [&_th]:px-2 [&_th]:py-1 [&_ul]:list-disc [&_ul]:pl-6">
      <ReactMarkdown remarkPlugins={[remarkGfm]} skipHtml={skipHtml}>{source}</ReactMarkdown>
    </div>
  )
}
