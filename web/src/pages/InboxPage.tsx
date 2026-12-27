import { useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { request, ApiError } from '../api/client'
import type { AccountSummary, Alias, FullMessage, InboxResult, InboxMessage } from '../api/types'
import AsyncState from '../components/AsyncState'
import Dialog from '../components/Dialog'
import ConfirmDialog from '../components/ConfirmDialog'
import { useToast } from '../components/ToastProvider'
import { IconCopy, IconKey, IconMail, IconTrash } from '../components/icons'
import { copyText } from '../utils/clipboard'
import { extractVerificationCode } from '../utils/verificationCode'

function formatDate(raw: string): string {
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return raw
  return new Intl.DateTimeFormat('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  }).format(d)
}

export default function InboxPage() {
  const [accounts, setAccounts] = useState<AccountSummary[]>([])
  const [aliases, setAliases] = useState<Alias[]>([])
  const [accountId, setAccountId] = useState('')
  const [alias, setAlias] = useState('')
  const [limit, setLimit] = useState(20)
  const [days, setDays] = useState(7)

  const [result, setResult] = useState<InboxResult | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [retryKey, setRetryKey] = useState(0)
  const [detailTarget, setDetailTarget] = useState<InboxMessage | null>(null)
  const [detail, setDetail] = useState<FullMessage | null>(null)
  const [showSource, setShowSource] = useState(false)
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState('')
  const [deleteFor, setDeleteFor] = useState<InboxMessage | null>(null)
  const [deleting, setDeleting] = useState(false)

  const [searchParams, setSearchParams] = useSearchParams()
  const abortRef = useRef<AbortController | null>(null)
  const detailSeqRef = useRef(0)
  const { show } = useToast()

  function buildMessageURL(messageId: string, method?: 'imap' | 'web_api'): string {
    const params = new URLSearchParams({ account_id: accountId })
    if (method) params.set('method', method)
    return `/api/inbox/${encodeURIComponent(messageId)}?${params.toString()}`
  }

  function closeDetail() {
    detailSeqRef.current += 1
    setDetailTarget(null)
    setDetail(null)
    setDetailError('')
    setDetailLoading(false)
  }

  async function openMessage(message: InboxMessage) {
    const seq = ++detailSeqRef.current
    setDetailTarget(message)
    setDetail(null)
    setShowSource(false)
    setDetailError('')
    setDetailLoading(true)
    try {
      const data = await request<FullMessage>(buildMessageURL(message.id, result?.method))
      if (detailSeqRef.current !== seq) return
      setDetail(data)
    } catch (err) {
      if (detailSeqRef.current !== seq) return
      const msg = err instanceof ApiError ? err.message : '读取邮件详情失败'
      setDetailError(msg)
      show(msg)
    } finally {
      if (detailSeqRef.current === seq) {
        setDetailLoading(false)
      }
    }
  }

  async function deleteMessage() {
    if (!deleteFor) return
    setDeleting(true)
    try {
      await request(buildMessageURL(deleteFor.id, result?.method), { method: 'DELETE' })
      setDeleteFor(null)
      closeDetail()
      show('邮件已删除')
      setRetryKey((key) => key + 1)
    } catch (err) {
      show(err instanceof ApiError ? err.message : '删除邮件失败')
    } finally {
      setDeleting(false)
    }
  }

  async function handleCopy(value: string, successText: string) {
    if (!value) return
    if (await copyText(value)) {
      show(successText)
    } else {
      show('复制失败，请手动选中复制')
    }
  }

  // 加载账号列表并初始化筛选状态(只保存 account_id/alias/limit/days)
  useEffect(() => {
    let cancelled = false
    request<AccountSummary[]>('/api/accounts')
      .then((data) => {
        if (cancelled) return
        setAccounts(data)
        const queryId = searchParams.get('account_id')
        const valid = data.find((a) => a.id === queryId)
        const target = valid ? valid.id : data[0]?.id ?? ''
        setAccountId(target)
        if (target) {
          const next: Record<string, string> = { account_id: target }
          const qAlias = searchParams.get('alias')
          if (qAlias) {
            setAlias(qAlias)
            next.alias = qAlias
          }
          const qLimit = searchParams.get('limit')
          if (qLimit) next.limit = qLimit
          const qDays = searchParams.get('days')
          if (qDays) next.days = qDays
          setSearchParams(next, { replace: true })
        }
      })
      .catch((err) => {
        if (cancelled) return
        setError(err instanceof ApiError ? err.message : '网络连接失败，请检查服务状态')
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // 账号变化时加载别名列表(供筛选)
  useEffect(() => {
    if (!accountId) return
    let cancelled = false
    request<{ account_id: string; count: number; aliases: Alias[] }>(
      `/api/aliases?account_id=${encodeURIComponent(accountId)}`,
    )
      .then((data) => {
        if (cancelled) return
        setAliases(data.aliases ?? [])
      })
      .catch(() => {
        if (cancelled) return
        setAliases([])
      })
    return () => {
      cancelled = true
    }
  }, [accountId])

  // 查询收件箱;账号变化时清空旧邮件并中止旧请求
  useEffect(() => {
    if (!accountId) return
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    let cancelled = false
    const params = new URLSearchParams({ account_id: accountId })
    if (alias) params.set('alias', alias)
    params.set('limit', String(limit))
    params.set('days', String(days))
    request<InboxResult>(`/api/inbox?${params.toString()}`, {
      signal: controller.signal,
    })
      .then((data) => {
        if (cancelled) return
        setResult(data)
        setError('')
      })
      .catch((err) => {
        if (cancelled || err instanceof ApiError && err.status === 0) return
        setError(err instanceof ApiError ? err.message : '网络连接失败，请检查服务状态')
        setResult(null)
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
      controller.abort()
    }
  }, [accountId, alias, limit, days, retryKey])

  const qAlias = useMemo(() => alias, [alias])

  function handleSearch() {
    const next: Record<string, string> = { account_id: accountId }
    if (qAlias) next.alias = qAlias
    next.limit = String(limit)
    next.days = String(days)
    setSearchParams(next, { replace: true })
    setRetryKey((k) => k + 1)
  }

  function handleAccountChange(id: string) {
    setAccountId(id)
    setAlias('')
    setResult(null)
    setSearchParams({ account_id: id }, { replace: true })
  }

  const selectedAccount = accounts.find((a) => a.id === accountId)
  const externalMailbox = selectedAccount?.mailbox?.email
  const methodText = result?.method === 'imap' ? 'IMAP' : 'Web API'

  const activeMessage = detail ?? detailTarget
  const displayBody = detail ? (detail.body || detail.preview || '') : ''
  const htmlSource = detail?.html ?? ''
  const viewingSource = showSource && htmlSource !== ''
  const shownContent = viewingSource ? htmlSource : displayBody
  const detectedCode = useMemo(
    () => (detail ? extractVerificationCode(detail.subject || '', displayBody) : null),
    [detail, displayBody],
  )

  return (
    <section>
      <div className="page-header">
        <div className="page-title">
          <h2>收件箱</h2>
          <p>查看发往隐私别名的邮件，点击主题或「查看」可阅读完整正文与验证码</p>
        </div>
      </div>

      <div className="card" style={{ marginBottom: 16 }}>
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(160px, 1fr))', gap: 12 }}>
          <div className="form-field" style={{ marginBottom: 0 }}>
            <label htmlFor="inbox-account">账号</label>
            <select
              id="inbox-account"
              value={accountId}
              onChange={(e) => handleAccountChange(e.target.value)}
            >
              {accounts.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name}
                </option>
              ))}
            </select>
          </div>
          <div className="form-field" style={{ marginBottom: 0 }}>
            <label htmlFor="inbox-alias">别名</label>
            <select
              id="inbox-alias"
              value={alias}
              onChange={(e) => setAlias(e.target.value)}
            >
              <option value="">全部</option>
              {aliases.map((a) => (
                <option key={a.anonymousId} value={a.email}>
                  {a.email}
                </option>
              ))}
            </select>
          </div>
          <div className="form-field" style={{ marginBottom: 0 }}>
            <label htmlFor="inbox-limit">每页</label>
            <select
              id="inbox-limit"
              value={limit}
              onChange={(e) => setLimit(Number(e.target.value))}
            >
              <option value={1}>1</option>
              <option value={20}>20</option>
              <option value={100}>100</option>
            </select>
          </div>
          <div className="form-field" style={{ marginBottom: 0 }}>
            <label htmlFor="inbox-days">时间范围</label>
            <select
              id="inbox-days"
              value={days}
              onChange={(e) => setDays(Number(e.target.value))}
            >
              <option value={1}>1 天</option>
              <option value={7}>7 天</option>
              <option value={30}>30 天</option>
              <option value={90}>90 天</option>
            </select>
          </div>
          <div style={{ display: 'flex', alignItems: 'flex-end' }}>
            <button className="primary" onClick={handleSearch}>
              查询
            </button>
          </div>
        </div>
      </div>

      {selectedAccount && (
        <p className="hint">
          {externalMailbox ? `优先读取外部邮箱：${externalMailbox}。` : '读信来源：iCloud 主邮箱。'}
          {externalMailbox && (result?.method === 'web_api'
            ? '本次列表已回退到 iCloud 主邮箱。'
            : '可在账号页解除接入，恢复读取主邮箱。')}
          {' 读信来源不会改变 Apple 的邮件转发地址。'}
        </p>
      )}
      <AsyncState
        loading={loading}
        error={error}
        empty={!result || result.messages.length === 0}
        emptyText="暂无邮件"
        onRetry={() => {
          setLoading(true)
          setRetryKey((k) => k + 1)
        }}
      >
        {result && result.messages.length > 0 && (
          <>
            <p className="hint" style={{ marginBottom: 8, display: 'flex', alignItems: 'center', gap: 8 }}>
              <span>共 {result.count} 封</span>
              <span className={result.method === 'imap' ? 'badge badge-info' : 'badge badge-neutral'}>
                {result.method === 'imap' ? <IconKey size={12} /> : <IconMail size={12} />}
                读取方式：{methodText}
              </span>
            </p>
            <div className="table-wrap">
              <table className="inbox-table">
                <thead>
                  <tr>
                    <th className="col-subject">主题</th>
                    <th className="col-address">发件人</th>
                    <th className="col-address">收件人</th>
                    <th className="col-date">日期</th>
                    <th className="col-preview">摘要</th>
                    <th className="col-actions">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {result.messages.map((m) => (
                    <tr key={m.id}>
                      <td className="col-subject">
                        <button type="button" className="link-button" onClick={() => void openMessage(m)}>
                          {m.subject || '（无主题）'}
                        </button>
                      </td>
                      <td className="col-address">{m.from || '—'}</td>
                      <td className="col-address">{m.to || '—'}</td>
                      <td className="col-date">{formatDate(m.date)}</td>
                      <td className="col-preview">
                        <div className="inbox-preview">{m.preview || '—'}</div>
                      </td>
                      <td className="col-actions">
                        <div className="inbox-row-actions">
                          <button type="button" className="inbox-view-button" onClick={() => void openMessage(m)}>
                            查看
                          </button>
                          <button
                            type="button"
                            className="icon-button danger"
                            aria-label="删除邮件"
                            title="删除邮件"
                            onClick={() => setDeleteFor(m)}
                          >
                            <IconTrash size={15} />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
      </AsyncState>
      <Dialog
        title={activeMessage?.subject || '邮件详情'}
        open={detailTarget !== null || detail !== null || detailLoading}
        onClose={closeDetail}
        className="dialog-wide"
      >
        {activeMessage && (
          <div className="mail-meta">
            <p className="hint">发件人：{activeMessage.from || '—'}</p>
            <p className="hint">收件人：{activeMessage.to || '—'}</p>
            <p className="hint">日期：{formatDate(activeMessage.date)}</p>
          </div>
        )}
        {detailLoading && <p className="hint">正在读取邮件正文…</p>}
        {!detailLoading && detailError && (
          <div className="alert-error">
            <div>{detailError}</div>
            {detailTarget?.preview && (
              <p className="hint" style={{ marginTop: 8, color: 'inherit' }}>
                摘要：{detailTarget.preview}
              </p>
            )}
          </div>
        )}
        {detail && (
          <>
            {detectedCode && (
              <div className="verification-code-bar">
                <div>
                  <span className="verification-code-label">识别到验证码</span>
                  <code className="verification-code-value">{detectedCode}</code>
                </div>
                <button
                  type="button"
                  className="primary"
                  onClick={() => void handleCopy(detectedCode, `已复制验证码：${detectedCode}`)}
                >
                  <IconCopy size={14} />
                  复制验证码
                </button>
              </div>
            )}
            {htmlSource && (
              <div className="mail-view-switch" role="group" aria-label="正文显示方式">
                <button type="button" aria-pressed={!viewingSource} onClick={() => setShowSource(false)}>
                  纯文本
                </button>
                <button type="button" aria-pressed={viewingSource} onClick={() => setShowSource(true)}>
                  HTML 源码
                </button>
              </div>
            )}
            {/* 源码来自不可信邮件:只作为文本节点输出,不得改为 HTML 渲染 */}
            <pre className={viewingSource ? 'mail-body mail-source' : 'mail-body'}>{shownContent || '无正文'}</pre>
          </>
        )}
        <div className="form-actions">
          {detailError && detailTarget && (
            <button type="button" onClick={() => void openMessage(detailTarget)}>
              重试
            </button>
          )}
          {shownContent && (
            <button
              type="button"
              onClick={() =>
                void handleCopy(shownContent, viewingSource ? '已复制 HTML 源码' : '已复制邮件正文')
              }
            >
              {viewingSource ? '复制 HTML 源码' : '复制正文'}
            </button>
          )}
          {activeMessage && (
            <button type="button" className="danger" onClick={() => setDeleteFor(activeMessage)}>
              删除邮件
            </button>
          )}
          <button type="button" onClick={closeDetail}>
            关闭
          </button>
        </div>
      </Dialog>
      {deleteFor && (
        <ConfirmDialog
          title="删除邮件"
          message="邮件将从收件箱中永久删除。"
          open
          busy={deleting}
          onClose={() => setDeleteFor(null)}
          onConfirm={() => void deleteMessage()}
        />
      )}
    </section>
  )
}
