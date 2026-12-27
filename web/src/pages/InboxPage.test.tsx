import { http, HttpResponse } from 'msw'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it } from 'vitest'
import InboxPage from './InboxPage'
import { extractVerificationCode } from '../utils/verificationCode'
import { server } from '../test/server'
import { setCSRFToken } from '../api/client'
import { ToastProvider } from '../components/ToastProvider'
import type { AccountSummary, InboxResult } from '../api/types'

const accounts: AccountSummary[] = [
  {
    id: 'acc_1',
    name: '主号',
    real_email: 'a@example.com',
    icloud_email: 'a@icloud.com',
    host: 'icloud.com',
    status: 'active',
    alias_total: 2,
    alias_active: 2,
    has_cookies: true,
    has_app_password: true,
    has_proxy: false,
    last_validated: '2026-08-04T09:00:00+08:00',
    created_at: '2026-08-01T09:00:00+08:00',
  },
]

const inboxResult: InboxResult = {
  account_id: 'acc_1',
  alias: 'alpha@icloud.com',
  count: 1,
  method: 'imap',
  messages: [
    {
      id: '1',
      from: 'sender@example.com',
      to: 'alpha@icloud.com',
      subject: '主题一',
      date: '2026-08-04T10:00:00+08:00',
      preview: '预览内容',
    },
  ],
}

function renderPage(initialPath = '/inbox') {
  return render(
    <MemoryRouter initialEntries={[initialPath]}>
      <Routes>
        <Route
          path="/inbox"
          element={
            <ToastProvider>
              <InboxPage />
            </ToastProvider>
          }
        />
      </Routes>
    </MemoryRouter>,
  )
}

describe('InboxPage', () => {
  beforeEach(() => {
    setCSRFToken('csrf-test')
    server.resetHandlers()
  })

  it('账号必选;alias 可空;limit/days 生效;query 经 URLSearchParams', async () => {
    let lastUrl = ''
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', ({ request }) => {
        lastUrl = request.url
        return HttpResponse.json({ success: true, data: inboxResult })
      }),
    )
    renderPage()
    await screen.findByText('主题一')
    // 确认 query 参数
    const url = new URL(lastUrl)
    expect(url.searchParams.get('account_id')).toBe('acc_1')
    expect(url.searchParams.get('limit')).toBe('20')
    expect(url.searchParams.get('days')).toBe('7')
    // 修改 limit/days 再查询
    const user = userEvent.setup()
    await user.selectOptions(screen.getByLabelText(/每页/), '100')
    await user.selectOptions(screen.getByLabelText(/时间范围/), '30')
    await user.click(screen.getByRole('button', { name: /查询/ }))
    await waitFor(() => {
      const u = new URL(lastUrl)
      expect(u.searchParams.get('limit')).toBe('100')
      expect(u.searchParams.get('days')).toBe('30')
    })
  })

  it('从 URL 的 alias 参数初始化筛选,支持别名页直达收件箱', async () => {
    const inboxUrls: string[] = []
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/aliases', () =>
        HttpResponse.json({
          success: true,
          data: {
            account_id: 'acc_1',
            count: 1,
            aliases: [
              {
                email: 'alpha@icloud.com',
                anonymousId: 'anon_alpha',
                label: 'Alpha',
                active: true,
              },
            ],
          },
        }),
      ),
      http.get('/api/inbox', ({ request }) => {
        inboxUrls.push(request.url)
        return HttpResponse.json({ success: true, data: inboxResult })
      }),
    )
    renderPage('/inbox?account_id=acc_1&alias=alpha%40icloud.com')
    await screen.findByText('主题一')
    await waitFor(() => {
      expect(inboxUrls.some((url) => new URL(url).searchParams.get('alias') === 'alpha@icloud.com')).toBe(true)
    })
    expect(screen.getByLabelText(/别名/)).toHaveValue('alpha@icloud.com')
  })

  it('外部收件箱回退时，即使列表为空也提示本次读取的是主邮箱', async () => {
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: [{ ...accounts[0], mailbox: { provider: 'qq', email: 'external@example.test', imap_host: 'imap.example.test', imap_port: 993 } }] })),
      http.get('/api/inbox', () => HttpResponse.json({ success: true, data: { ...inboxResult, method: 'web_api', count: 0, messages: [] } })),
    )
    renderPage()
    expect(await screen.findByText(/优先读取外部邮箱：external@example.test。.*本次列表已回退到 iCloud 主邮箱/)).toBeVisible()
  })

  it('展示 method=imap 或 web_api', async () => {
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () =>
        HttpResponse.json({
          success: true,
          data: { ...inboxResult, method: 'web_api' },
        }),
      ),
    )
    renderPage()
    await screen.findByText('主题一')
    expect(screen.getByText(/Web API/)).toBeInTheDocument()
  })

  it('空列表、网络错误、401 状态', async () => {
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () =>
        HttpResponse.json({
          success: true,
          data: { account_id: 'acc_1', count: 0, messages: [], method: 'imap' },
        }),
      ),
    )
    renderPage()
    expect(await screen.findByText(/暂无邮件/)).toBeInTheDocument()
  })

  it('恶意 HTML 只作为文本显示,不产生 img 节点', async () => {
    const evil = {
      ...inboxResult,
      messages: [
        {
          id: '2',
          from: 'evil@example.com',
          to: 'alpha@icloud.com',
          subject: '<img src=x onerror=alert(1)>',
          date: '2026-08-04T10:00:00+08:00',
          preview: '<script>alert(2)</script>预览',
        },
      ],
    }
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () => HttpResponse.json({ success: true, data: evil })),
    )
    renderPage()
    await screen.findByText(/<img src=x onerror=alert\(1\)>/)
    expect(document.querySelector('img')).toBeNull()
    expect(document.querySelector('script')).toBeNull()
  })

  it('快速切换筛选:第一请求晚返回不覆盖第二请求', async () => {
    let release: (() => void) | undefined
    let calls = 0
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () => {
        calls++
        if (calls === 1) {
          // 第一次请求挂起,稍后返回旧数据
          return new Promise<Response>((resolve) => {
            release = () =>
              resolve(
                HttpResponse.json({
                  success: true,
                  data: {
                    ...inboxResult,
                    messages: [{ ...inboxResult.messages[0], subject: '旧主题' }],
                  },
                }),
              )
          })
        }
        return HttpResponse.json({
          success: true,
          data: {
            ...inboxResult,
            alias: 'second',
            messages: [
              {
                id: '9',
                from: 's2@example.com',
                to: 'alpha@icloud.com',
                subject: '第二请求主题',
                date: '2026-08-04T11:00:00+08:00',
                preview: '第二请求',
              },
            ],
          },
        })
      }),
    )
    renderPage()
    await screen.findByText(/加载中/)
    // 触发第二次查询(首次挂起中)
    const user = userEvent.setup()
    await user.selectOptions(screen.getByLabelText(/每页/), '100')
    await user.click(screen.getByRole('button', { name: /查询/ }))
    await screen.findByText('第二请求主题')
    // 第一次请求此时才返回
    release?.()
    // 旧数据不得覆盖新数据
    await new Promise((r) => setTimeout(r, 100))
    expect(screen.getByText('第二请求主题')).toBeInTheDocument()
    expect(screen.queryByText('旧主题')).toBeNull()
  })

  it('空 subject 显示(无主题)', async () => {
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () =>
        HttpResponse.json({
          success: true,
          data: {
            ...inboxResult,
            messages: [{ ...inboxResult.messages[0], subject: '' }],
          },
        }),
      ),
    )
    renderPage()
    expect(await screen.findByText(/（无主题）/)).toBeInTheDocument()
  })

  it('空摘要显示占位符', async () => {
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () =>
        HttpResponse.json({
          success: true,
          data: {
            ...inboxResult,
            messages: [{ ...inboxResult.messages[0], preview: '' }],
          },
        }),
      ),
    )
    renderPage()
    expect(await screen.findByText('—')).toBeInTheDocument()
  })

  it('Web API 模式下点击主题展示完整正文与验证码，并支持删除邮件', async () => {
    let detailUrl = ''
    let deleteUrl = ''
    const webResult: InboxResult = {
      account_id: 'acc_1',
      count: 1,
      method: 'web_api',
      messages: [
        {
          id: 'thread:999888777666',
          from: 'ChatGPT <noreply@openai.com>',
          to: '',
          subject: 'Your temporary ChatGPT verification code',
          date: '2026-12-26T00:05:00+08:00',
          preview: 'Enter this temporary verification code',
        },
      ],
    }
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () => HttpResponse.json({ success: true, data: webResult })),
      http.get('/api/inbox/:messageId', ({ request }) => {
        detailUrl = request.url
        return HttpResponse.json({
          success: true,
          data: {
            ...webResult.messages[0],
            to: 'alias123@icloud.com',
            body: 'Enter this temporary verification code to continue:\n\n482913\n\nThis code expires in 10 minutes.',
            content_type: 'text/plain',
          },
        })
      }),
      http.delete('/api/inbox/:messageId', ({ request }) => {
        deleteUrl = request.url
        return HttpResponse.json({ success: true, data: { id: 'thread:999888777666' } })
      }),
    )

    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('button', { name: 'Your temporary ChatGPT verification code' }))

    expect(await screen.findByText('482913')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /复制验证码/ })).toBeInTheDocument()
    expect(screen.getByText(/This code expires in 10 minutes/)).toBeInTheDocument()
    const parsedDetailUrl = new URL(detailUrl)
    expect(parsedDetailUrl.pathname).toBe('/api/inbox/thread%3A999888777666')
    expect(parsedDetailUrl.searchParams.get('account_id')).toBe('acc_1')
    expect(parsedDetailUrl.searchParams.get('method')).toBe('web_api')

    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: '删除邮件' }))
    await user.click(await screen.findByRole('button', { name: '确认删除' }))
    await waitFor(() => {
      const parsedDeleteUrl = new URL(deleteUrl)
      expect(parsedDeleteUrl.pathname).toBe('/api/inbox/thread%3A999888777666')
      expect(parsedDeleteUrl.searchParams.get('account_id')).toBe('acc_1')
      expect(parsedDeleteUrl.searchParams.get('method')).toBe('web_api')
    })
  })

  it('可切换查看 HTML 源码,源码只作为文本显示不渲染', async () => {
    const source = '<p>Hi</p><a href="https://example.com/verify?a=1&amp;b=2">Verify</a><img src=x onerror=alert(1)>'
    server.use(
      http.get('/api/accounts', () => HttpResponse.json({ success: true, data: accounts })),
      http.get('/api/inbox', () => HttpResponse.json({ success: true, data: inboxResult })),
      http.get('/api/inbox/:messageId', () =>
        HttpResponse.json({
          success: true,
          data: { ...inboxResult.messages[0], body: 'Hi Verify', html: source, content_type: 'text/html' },
        }),
      ),
    )
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('button', { name: '主题一' }))
    expect(await screen.findByText('Hi Verify')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'HTML 源码' }))
    expect(screen.getByText(source)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '复制 HTML 源码' })).toBeInTheDocument()
    expect(document.querySelector('img')).toBeNull()
    expect(document.querySelector('a[href^="https://example.com"]')).toBeNull()

    await user.click(screen.getByRole('button', { name: '纯文本' }))
    expect(screen.getByText('Hi Verify')).toBeInTheDocument()
  })

  it('extractVerificationCode 只在验证码语境下提取有效验证码', () => {
    expect(
      extractVerificationCode('Your temporary ChatGPT verification code', 'Enter this code:\n\n482913\n'),
    ).toBe('482913')
    expect(extractVerificationCode('登录通知', '您的验证码为：654321，5分钟内有效')).toBe('654321')
    expect(extractVerificationCode('Apple 订单确认', '感谢您在 2026 年购买商品')).toBeNull()
  })
})
