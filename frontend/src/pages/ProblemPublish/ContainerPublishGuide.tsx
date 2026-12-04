import { useId, useRef } from 'react'

export default function ContainerPublishGuide() {
  const dialog = useRef<HTMLDialogElement>(null)
  const titleId = useId()

  return (
    <>
      <button type="button" className="btn-secondary" aria-haspopup="dialog" onClick={() => dialog.current?.showModal()}>
        容器题目发布规范
      </button>
      <dialog
        ref={dialog}
        aria-labelledby={titleId}
        className="fixed inset-0 m-auto max-h-[85dvh] w-[calc(100%-2rem)] max-w-2xl overflow-y-auto rounded-2xl border border-slate-200 bg-white p-0 text-slate-900 shadow-xl backdrop:bg-slate-950/50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100"
      >
        <header className="sticky top-0 flex items-center justify-between gap-4 border-b border-slate-200 bg-white px-5 py-4 dark:border-slate-700 dark:bg-slate-900 sm:px-6">
          <h2 id={titleId} className="text-lg font-semibold">容器题目发布规范</h2>
          <button type="button" className="btn-secondary shrink-0" autoFocus onClick={() => dialog.current?.close()}>
            关闭
          </button>
        </header>
        <div className="space-y-6 px-5 py-5 text-sm leading-relaxed sm:px-6">
          <section>
            <h3 className="mb-2 font-semibold">题面与附件</h3>
            <ul className="list-disc space-y-2 pl-5">
              <li>写清题目的目标、连接方式和提交格式。按难度设置分值，题面中的示例使用占位值。</li>
              <li>仅上传选手解题所需的附件。发布前核对压缩包，移除正式 Flag、凭据、构建缓存和内部文件。</li>
            </ul>
          </section>
          <section>
            <h3 className="mb-2 font-semibold">镜像与运行环境</h3>
            <ul className="list-disc space-y-2 pl-5">
              <li>Web 服务选择 Ingress，原生 TCP 服务选择 NodePort。容器内监听 <code>0.0.0.0</code>，填写服务实际监听的内部端口。</li>
              <li>上传 Docker 导出的单镜像归档或 Compose 项目包，等待平台构建完成。声明必要的 CPU 和内存，确认服务能以非特权模式启动。</li>
              <li>独立部署为每位选手启动单独实例。共享部署适用于可以多人共用的服务，并使用固定 Flag。</li>
            </ul>
          </section>
          <section>
            <h3 className="mb-2 font-semibold">Flag 格式、判定与注入</h3>
            <ul className="list-disc space-y-2 pl-5">
              <li>题面建议统一写成 <code>{'flag{...}'}</code>。正式 Flag 仅在发布配置或平台注入中使用，镜像、公开附件和日志中避免包含答案。</li>
              <li>固定 Flag 通常使用精确匹配。按题意也可选忽略大小写、正则或包含匹配。正则应约束完整输入，包含匹配的子串应足以唯一识别正确答案。</li>
              <li>动态 Flag 由平台为独立实例生成。建议使用精确匹配，支持忽略大小写，不能与正则、包含匹配或共享部署组合。</li>
              <li>环境变量注入默认使用 <code>EXEC_FLAG</code>，容器读取的变量名须与配置一致。服务需要从文件读取时，由容器启动脚本把注入的值写到服务读取的位置。</li>
            </ul>
          </section>
          <section>
            <h3 className="mb-2 font-semibold">发布前检查</h3>
            <p>启动实例并检查连接、附件下载和提交结果。用一个正确值和一个相近的错误值验证判定规则。使用动态 Flag 时，核对不同实例的答案各自有效。</p>
          </section>
        </div>
      </dialog>
    </>
  )
}
