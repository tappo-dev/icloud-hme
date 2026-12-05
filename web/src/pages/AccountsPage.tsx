import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { request, ApiError } from '../api/client'
import type { AccountSummary } from '../api/types'
import AsyncState from '../components/AsyncState'
import AccountFormDialog from '../components/AccountFormDialog'
import CookieDialog from '../components/CookieDialog'
import ICloudLoginDialog from '../components/ICloudLoginDialog'
import AppPasswordDialog from '../components/AppPasswordDialog'
import ProxyDialog from '../components/ProxyDialog'
import MailboxDialog from '../components/MailboxDialog'
import ConfirmDialog from '../components/ConfirmDialog'
import { useToast } from '../components/ToastProvider'
import {
  IconCheck,
  IconClock,
  IconAlert,
  IconPlus,
  IconEdit,
  IconTrash,
  IconKey,
  IconMail,
} from '../components/icons'

const statusMeta: Record<string, { text: string; badge: string; icon: typeof IconCheck }> = {
  active: { text: '正常', badge: 'badge badge-active', icon: IconCheck },
  pending: { text: '待配置', badge: 'badge badge-pending', icon: IconClock },
  error: { text: '异常', badge: 'badge badge-error', icon: IconAlert },
}

function StatusBadge({ status }: { status: string }) {
  const meta = statusMeta[status] ?? {
    text: status,
    badge: 'badge badge-neutral',
    icon: IconClock,
  }
  const Icon = meta.icon
  return (
    <span className={meta.badge}>
      <Icon />
      {meta.text}
    </span>
  )
}

function credText(acc: AccountSummary): string {
  const parts: string[] = []
  if (acc.has_cookies) parts.push('Cookie')
  if (acc.has_app_password) parts.push('App密码')
  if (acc.mailbox) parts.push('外部 IMAP')
  if (acc.has_proxy) parts.push('代理')
  return parts.length > 0 ? `已配置（${parts.join('·')}）` : '未配置'
}

function webStatus(acc: AccountSummary): string {
  switch (acc.web_session?.state) {
    case 'valid': return '验证有效'
    case 'retry': return '暂时无法验证'
    case 'reauth': return '需更新 Cookie 或重新登录'
    default: return acc.has_cookies ? '尚未检查' : '未配置 Cookie'
  }
}

export default function AccountsPage() {
  const [accounts, setAccounts] = useState<AccountSummary[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [retryKey, setRetryKey] = useState(0)

  // dialog 状态
  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<AccountSummary | null>(null)
  const [cookieFor, setCookieFor] = useState<AccountSummary | null>(null)
  const [loginFor, setLoginFor] = useState<AccountSummary | null>(null)
  const [appPwdFor, setAppPwdFor] = useState<AccountSummary | null>(null)
  const [proxyFor, setProxyFor] = useState<AccountSummary | null>(null)
  const [mailboxFor, setMailboxFor] = useState<AccountSummary | null>(null)
  const [detachFor, setDetachFor] = useState<AccountSummary | null>(null)
  const [detaching, setDetaching] = useState(false)
  const [deleteFor, setDeleteFor] = useState<AccountSummary | null>(null)
  const [syncingAliases, setSyncingAliases] = useState<Set<string>>(() => new Set())
  const [checking, setChecking] = useState<Set<string>>(() => new Set())
  const [deleting, setDeleting] = useState(false)

  const { show } = useToast()

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const data = await request<AccountSummary[]>('/api/accounts')
      setAccounts(data)
      setError('')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '网络连接失败，请检查服务状态')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    let cancelled = false
    request<AccountSummary[]>('/api/accounts')
      .then((data) => {
        if (cancelled) return
        setAccounts(data)
        setError('')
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
  }, [retryKey])

  function handleRetry() {
    setLoading(true)
    setRetryKey((k) => k + 1)
  }

  async function checkSession(id: string) {
    setChecking((old) => new Set(old).add(id))
    try {
      const updated = await request<AccountSummary>(`/api/accounts/${id}/session/check`, { method: 'POST' })
      setAccounts((old) => old.map((a) => a.id === id ? updated : a))
      show(`iCloud Web 会话：${webStatus(updated)}`)
    } catch (err) {
      show(err instanceof ApiError ? err.message : '会话检查失败')
    } finally {
      setChecking((old) => { const next = new Set(old); next.delete(id); return next })
    }
  }

  async function syncAliasCounts(id: string) {
    setSyncingAliases((old) => new Set(old).add(id))
    try {
      // Listing aliases also persists the authoritative counts. Reload the local summary.
      await request(`/api/aliases?account_id=${encodeURIComponent(id)}`)
      await load()
    } catch (err) {
      show(err instanceof ApiError ? err.message : '同步别名数量失败')
    } finally {
      setSyncingAliases((old) => { const next = new Set(old); next.delete(id); return next })
    }
  }

  async function handleDetach() {
    if (!detachFor || detaching) return
    setDetaching(true)
    try {
      const updated = await request<AccountSummary>(`/api/accounts/${detachFor.id}/mailbox`, { method: 'DELETE' })
      setAccounts((old) => old.map((a) => a.id === updated.id ? updated : a))
      setDetachFor(null)
      show('已解除接入，读信来源已恢复为 iCloud 主邮箱')
    } catch (err) {
      show(err instanceof ApiError ? err.message : '解除接入失败，请重试')
    } finally {
      setDetaching(false)
    }
  }

  async function handleDelete() {
    if (!deleteFor) return
    setDeleting(true)
    try {
      await request(`/api/accounts/${deleteFor.id}`, { method: 'DELETE' })
      setDeleteFor(null)
      show('账号已删除')
      void load()
    } catch (err) {
      show(err instanceof ApiError ? err.message : '删除失败')
    } finally {
      setDeleting(false)
    }
  }

  return (
    <section>
      <div className="page-header">
        <div className="page-title">
          <h2>账号管理</h2>
          <p>管理 iCloud 账号、Cookie 与登录凭据</p>
        </div>
        <button disabled={loading || checking.size > 0} onClick={() => void load()}>刷新状态</button>
        <button
          className="primary"
          onClick={() => {
            setEditing(null)
            setFormOpen(true)
          }}
        >
          <IconPlus size={16} />
          添加账号
        </button>
      </div>

      <AsyncState
        loading={loading}
        error={error}
        empty={accounts.length === 0}
        emptyText="暂无账号，点击“添加账号”开始"
        onRetry={handleRetry}
      >
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>名称</th>
                <th>邮箱</th>
                <th>状态</th>
                <th>别名（启用 / 总数）</th>
                <th>凭据</th>
                <th>iCloud Web 会话</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {accounts.map((acc) => (
                <tr key={acc.id}>
                  <td>
                    {acc.name}
                    {acc.status_message && (
                      <span className="hint" style={{ display: 'block' }}>
                        {acc.status_message}
                      </span>
                    )}
                  </td>
                  <td>
                    {acc.icloud_email || acc.real_email || '—'}
                    <span className="cell-secondary">{acc.id}</span>
                  </td>
                  <td>
                    <StatusBadge status={acc.status} />
                  </td>
                  <td className="alias-counts">
                    <span className="cell-strong" title={acc.aliases_synced_at ? `上次同步：${acc.aliases_synced_at}` : undefined}>
                      {acc.aliases_synced_at ? `${acc.alias_active} / ${acc.alias_total}` : '待同步'}
                    </span>
                    <button className="link-button" disabled={!acc.has_cookies || syncingAliases.has(acc.id)} onClick={() => void syncAliasCounts(acc.id)}>
                      {syncingAliases.has(acc.id) ? '同步中…' : '同步数量'}
                    </button>
                  </td>
                  <td>
                    {credText(acc)}
                    <span className="cell-secondary">优先读取：{acc.mailbox?.email || 'iCloud 主邮箱'}</span>
                  </td>
                  <td>
                    {webStatus(acc)}
                    {acc.web_session?.last_check && <span className="cell-secondary">最近检查：{acc.web_session.last_check}</span>}
                    {(acc.web_session?.last_success || acc.last_validated) && <span className="cell-secondary">验证成功：{acc.web_session?.last_success || acc.last_validated}</span>}
                    {acc.web_session?.last_rotation && <span className="cell-secondary">凭据更新：{acc.web_session.last_rotation}</span>}
                  </td>
                  <td>
                    <div className="row-actions">
                      <button onClick={() => { setEditing(acc); setFormOpen(true) }}>
                        <IconEdit size={14} />
                        编辑
                      </button>
                      <button disabled={!acc.has_cookies || checking.has(acc.id)} onClick={() => void checkSession(acc.id)}>
                        {checking.has(acc.id) ? '检查中…' : '立即检查'}
                      </button>
                      <button onClick={() => setCookieFor(acc)}>更新 Cookie</button>
                      <button onClick={() => setLoginFor(acc)}>
                        <IconKey size={14} />
                        iCloud 登录
                      </button>
                      <button onClick={() => setAppPwdFor(acc)}>设置 App 密码</button>
                      <button onClick={() => setMailboxFor(acc)}>{acc.mailbox ? '更换收件邮箱' : '接入收件邮箱'}</button>
                      {acc.mailbox && <button onClick={() => setDetachFor(acc)}>解除接入</button>}
                      <button onClick={() => setProxyFor(acc)}>设置代理</button>
                      <Link to={`/aliases?account_id=${acc.id}`}>别名</Link>
                      <Link to={`/inbox?account_id=${acc.id}`}>
                        <IconMail size={14} />
                        收件箱
                      </Link>
                      <button className="danger" onClick={() => setDeleteFor(acc)}>
                        <IconTrash size={14} />
                        删除
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </AsyncState>

      <AccountFormDialog
        open={formOpen}
        onClose={() => setFormOpen(false)}
        onSaved={() => {
          setFormOpen(false)
          show('账号已保存')
          void load()
        }}
        editing={editing ? { id: editing.id, name: editing.name, icloudEmail: editing.icloud_email, host: editing.host } : null}
      />
      {cookieFor && (
        <CookieDialog
          accountId={cookieFor.id}
          open
          onClose={() => setCookieFor(null)}
          onSaved={() => {
            show('Cookie 已更新')
            void load()
          }}
        />
      )}
      {loginFor && (
        <ICloudLoginDialog
          accountId={loginFor.id}
          open
          onClose={() => setLoginFor(null)}
          onSaved={() => {
            show('登录成功')
            void load()
          }}
        />
      )}
      {appPwdFor && (
        <AppPasswordDialog
          accountId={appPwdFor.id}
          open
          onClose={() => setAppPwdFor(null)}
          onSaved={() => {
            show('App 专用密码已设置')
            void load()
          }}
        />
      )}
      {proxyFor && (
        <ProxyDialog
          accountId={proxyFor.id}
          open
          onClose={() => setProxyFor(null)}
          onSaved={() => {
            show('代理已更新')
            void load()
          }}
        />
      )}
      {mailboxFor && (
        <MailboxDialog
          key={mailboxFor.id}
          accountId={mailboxFor.id}
          current={mailboxFor.mailbox}
          open
          onClose={() => setMailboxFor(null)}
          onSaved={() => { setMailboxFor(null); show('收件邮箱已接入'); void load() }}
        />
      )}
      {detachFor?.mailbox && (
        <ConfirmDialog
          title="解除外部邮箱接入？"
          message={`将移除「${detachFor.name}」保存的 ${detachFor.mailbox.email} 及其 IMAP 授权码，恢复读取 iCloud 主邮箱。不会删除邮件或别名，也不会修改 Apple 的转发地址。${!detachFor.has_cookies && !detachFor.has_app_password ? '此账号尚未配置 iCloud 读信凭据，解除后需先配置 App 专用密码或有效 Cookie 才能查看主邮箱列表。' : ''}`}
          confirmLabel="确认解除"
          open
          busy={detaching}
          onClose={() => { if (!detaching) setDetachFor(null) }}
          onConfirm={() => void handleDetach()}
        />
      )}
      {deleteFor && (
        <ConfirmDialog
          title="删除账号"
          message={`将移除本地账号配置「${deleteFor.name}」，不会删除 Apple 账号本身。`}
          requireText={deleteFor.name}
          open
          busy={deleting}
          onClose={() => setDeleteFor(null)}
          onConfirm={() => void handleDelete()}
        />
      )}
    </section>
  )
}
