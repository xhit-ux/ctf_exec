import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { createServer } from 'vite'

test('题面与预览共用 Markdown 渲染', async () => {
  const server = await createServer({
    configFile: false,
    server: { middlewareMode: true, hmr: false, watch: null },
    appType: 'custom',
    esbuild: { jsx: 'automatic' },
  })
  try {
    const { default: ProblemMarkdown } = await server.ssrLoadModule('/src/components/problem/ProblemMarkdown.tsx')
    const render = source => renderToStaticMarkup(createElement(ProblemMarkdown, { source, emptyText: '暂无题面' }))
    const html = render([
      '# 题目说明',
      '- 阅读输入格式',
      '| 参数 | 含义 |\n| --- | --- |\n| name | 名称 |',
      '```python\nif True:\n    print("name")\n```',
      '![示意图](/img.png) [参考](https://example.invalid/docs)',
      '<strong>普通 HTML 文本</strong>',
    ].join('\n\n'))

    assert.match(html, /<h1>题目说明<\/h1>/)
    assert.match(html, /<li>阅读输入格式<\/li>/)
    assert.match(html, /<table>[\s\S]*?<td>name<\/td>/)
    assert.match(html, /<pre><code class="language-python">if True:\n {4}print\(&quot;name&quot;\)\n<\/code><\/pre>/)
    assert.match(html, /<img[^>]*src="\/img\.png"[^>]*alt="示意图"/)
    assert.match(html, /<a href="https:\/\/example\.invalid\/docs">参考<\/a>/)
    assert.match(html, /&lt;strong&gt;普通 HTML 文本&lt;\/strong&gt;/)
    assert.match(render('  \n '), />暂无题面<\/p>/)
  } finally {
    await server.close()
  }
})
