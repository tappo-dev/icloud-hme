import { useState } from 'react'
import Dialog from './Dialog'
import type { Alias } from '../api/types'
import { request, ApiError } from '../api/client'

interface AliasLabelDialogProps {
  accountId: string
  alias?: Alias
  onRenamed: () => void
  onClose: () => void
  onCreated: (email: string) => void
}

/** 用 Apple 的标签字段创建或更新，不修改已有地址。 */
export default function AliasLabelDialog({
  accountId,
  alias,
  onRenamed,
  onClose,
  onCreated,
}: AliasLabelDialogProps) {
  const [label, setLabel] = useState(alias?.label ?? '')
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)

  async function handleSubmit() {
    if (submitting) return
    if (!label.trim()) {
      setError('请输入标签')
      return
    }
    setSubmitting(true)
    setError('')
    try {
      if (alias) {
        await request(`/api/aliases/${encodeURIComponent(alias.anonymousId)}/label`, {
          method: 'PATCH', body: JSON.stringify({ account_id: accountId, label: label.trim() }),
        })
        onRenamed()
        return
      }
      const data = await request<{ email: string }>('/api/create', {
        method: 'POST',
        body: JSON.stringify({ account_id: accountId, label: label.trim() }),
      })
      setLabel('')
      onCreated(data.email)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '网络连接失败，请检查服务状态')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog
      title={alias ? '修改别名标签' : '创建别名'}
      open
      onClose={() => { if (!submitting) onClose() }}
    >
      {error && (
        <div className="alert-error" role="alert">
          {error}
        </div>
      )}
      {alias && <p>{alias.email}</p>}
      <div className="form-field">
        <label htmlFor="alias-label">标签</label>
        <input
          id="alias-label"
          value={label}
          onChange={(e) => setLabel(e.target.value)}
          maxLength={200}
          placeholder="例如：购物、订阅"
        />
        <p className="hint">{alias ? '只修改标签，邮箱地址和转发设置不变。' : '标签最长 200 字符；创建后会自动生成新的隐私邮箱。'}</p>
      </div>
      <div className="form-actions">
        <button disabled={submitting} onClick={onClose}>取消</button>
        <button className="primary" onClick={() => void handleSubmit()} disabled={submitting || (!!alias && label.trim() === alias.label)}>
          {alias ? (submitting ? '保存中…' : '保存') : (submitting ? '创建中…' : '创建')}
        </button>
      </div>
    </Dialog>
  )
}
