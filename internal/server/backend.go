// Package server - 可替换业务接口与 Manager 适配器。
//
// Backend 边界固定为高层业务动作,不把具体 *hme.Client 或 *mail.Client 暴露给 handler。
package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"icloud-hme/internal/account"
	"icloud-hme/internal/hme"
	"icloud-hme/internal/mail"
	"icloud-hme/internal/websession"
)

// BackendError 是后端返回的稳定错误,携带 HTTP 状态码与稳定错误码。
type BackendError struct {
	Status  int
	Code    string
	Message string
}

func (e *BackendError) Error() string { return e.Message }

// InboxQuery 是收件箱查询参数。
type InboxQuery struct {
	AccountID string
	Alias     string
	Limit     int
	Days      int
}

// InboxResult 是收件箱查询结果。
type InboxResult struct {
	AccountID string         `json:"account_id"`
	Alias     string         `json:"alias,omitempty"`
	Count     int            `json:"count"`
	Messages  []mail.Message `json:"messages"`
	Method    string         `json:"method"`
}

// Backend 是可替换的业务接口;handler 只依赖本接口,测试使用内存 fake。
type Backend interface {
	ListAccounts() []account.Summary
	CheckWebSession(context.Context, string) (account.Summary, error)
	AddAccount(account.AddAccountInput) (account.Summary, error)
	UpdateAccount(string, account.UpdateAccountInput) (account.Summary, error)
	UpdateProxy(string, string) (account.Summary, error)
	UpdateCookies(string, string) (account.Summary, error)
	SetAppPassword(string, string, string) (account.Summary, error)
	SetMailbox(string, account.MailboxConfig) (account.Summary, error)
	ClearMailbox(string) (account.Summary, error)
	LoginAccount(string, string, string) (account.Summary, error)
	RemoveAccount(string) bool
	CreateAlias(string, string) (*hme.CreateResult, error)
	ListAliases(string) ([]hme.Alias, error)
	SetAliasActive(string, string, bool) (bool, error)
	UpdateAliasLabel(string, string, string) error
	DeleteAlias(string, string) error
	ListInbox(InboxQuery) (InboxResult, error)
	GetMessage(accountID, messageID, method string) (*mail.FullMessage, error)
	DeleteMessage(accountID, messageID, method string) error
	Reload() error
}

// managerBackend 是生产 Backend,包装 *account.Manager。
type managerBackend struct {
	mgr *account.Manager
}

// ListAccounts 返回账号安全摘要列表。
func (b *managerBackend) ListAccounts() []account.Summary {
	return b.mgr.ListSummaries()
}

func (b *managerBackend) CheckWebSession(ctx context.Context, id string) (account.Summary, error) {
	sum, err := b.mgr.CheckWebSession(ctx, id)
	if err != nil {
		return account.Summary{}, mapAccountErr(err)
	}
	return sum, nil
}

// AddAccount 添加账号。
func (b *managerBackend) AddAccount(in account.AddAccountInput) (account.Summary, error) {
	sum, err := b.mgr.AddAccountWithInput(in)
	if err != nil {
		return account.Summary{}, &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: err.Error()}
	}
	return sum, nil
}

// UpdateAccount 编辑账号基本信息。
func (b *managerBackend) UpdateAccount(id string, in account.UpdateAccountInput) (account.Summary, error) {
	sum, err := b.mgr.UpdateMetadata(id, in)
	if err != nil {
		return account.Summary{}, mapAccountErr(err)
	}
	return sum, nil
}

// UpdateProxy 更新或清除账号代理。
func (b *managerBackend) UpdateProxy(id, proxy string) (account.Summary, error) {
	sum, err := b.mgr.UpdateProxy(id, proxy)
	if err != nil {
		return account.Summary{}, mapAccountErr(err)
	}
	return sum, nil
}

// UpdateCookies 更新账号 Cookie。cookies 为原始文本(Header String 或 JSON)。
func (b *managerBackend) UpdateCookies(id, cookies string) (account.Summary, error) {
	parsed, err := account.ParseCookieInput(cookies)
	if err != nil {
		return account.Summary{}, &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: err.Error()}
	}
	if err := b.mgr.UpdateCookies(id, parsed); err != nil {
		return account.Summary{}, mapAccountErr(err)
	}
	sum, ok := b.mgr.GetAccount(id)
	if !ok {
		return account.Summary{}, &BackendError{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Message: "账号不存在"}
	}
	return sum.Summary(), nil
}

// SetAppPassword 设置 iCloud 邮箱与 App 专用密码并测试 IMAP 连接。
func (b *managerBackend) SetAppPassword(id, icloudEmail, appPassword string) (account.Summary, error) {
	if err := b.mgr.SetAppPassword(id, icloudEmail, appPassword); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "账号不存在") {
			return account.Summary{}, &BackendError{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Message: "账号不存在"}
		}
		if strings.Contains(msg, "不能为空") {
			return account.Summary{}, &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: msg}
		}
		// IMAP 连接失败属于上游错误,不拼接详细错误
		return account.Summary{}, &BackendError{Status: http.StatusBadGateway, Code: "UPSTREAM_FAILURE", Message: "IMAP 验证失败,请检查邮箱与 App 专用密码"}
	}
	sum, ok := b.mgr.GetAccount(id)
	if !ok {
		return account.Summary{}, &BackendError{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Message: "账号不存在"}
	}
	return sum.Summary(), nil
}

// SetMailbox configures and verifies an external IMAP mailbox.
func (b *managerBackend) SetMailbox(id string, config account.MailboxConfig) (account.Summary, error) {
	sum, err := b.mgr.SetMailbox(id, config)
	if err != nil {
		return account.Summary{}, mailboxError(err)
	}
	return sum, nil
}

func (b *managerBackend) ClearMailbox(id string) (account.Summary, error) {
	sum, err := b.mgr.ClearMailbox(id)
	if err != nil {
		return account.Summary{}, mailboxError(err)
	}
	return sum, nil
}

func mailboxError(err error) *BackendError {
	switch {
	case errors.Is(err, account.ErrAccountMissing):
		return &BackendError{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Message: "账号不存在"}
	case errors.Is(err, account.ErrMailboxChanged):
		return &BackendError{Status: http.StatusConflict, Code: "MAILBOX_CHANGED", Message: account.ErrMailboxChanged.Error()}
	case errors.Is(err, account.ErrMailboxSave):
		return &BackendError{Status: http.StatusInternalServerError, Code: "MAILBOX_SAVE_FAILED", Message: account.ErrMailboxSave.Error()}
	default:
		return &BackendError{Status: http.StatusBadGateway, Code: "UPSTREAM_FAILURE", Message: "收件邮箱验证失败，请检查邮箱、授权码和 IMAP 配置"}
	}
}

// LoginAccount 使用 iCloud 密码登录账号,成功只返回 Summary,绝不返回 Cookies。
func (b *managerBackend) LoginAccount(id, password, otpCode string) (account.Summary, error) {
	var otpProvider hme.OTPProvider
	if otpCode != "" {
		otp := otpCode
		otpProvider = func() (string, error) { return otp, nil }
	}

	sum, err := b.mgr.LoginAccount(id, password, otpProvider)
	if err != nil {
		return account.Summary{}, classifyLoginErr(err)
	}
	return sum, nil
}

// classifyLoginErr 把 iCloud 登录错误映射为稳定错误。
func classifyLoginErr(err error) *BackendError {
	if special := sessionErr(err); special != nil {
		return special
	}
	msg := err.Error()
	if strings.Contains(msg, "需要提供 OTP") {
		return &BackendError{Status: http.StatusConflict, Code: "OTP_REQUIRED", Message: "需要提供 OTP 验证码"}
	}
	if strings.Contains(msg, "2FA 验证失败") {
		return &BackendError{Status: http.StatusUnauthorized, Code: "OTP_INVALID", Message: "OTP 验证码错误"}
	}
	if strings.Contains(msg, "账号不存在") {
		return &BackendError{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Message: "账号不存在"}
	}
	if errors.Is(err, websession.ErrExpired) {
		return &BackendError{Status: http.StatusUnauthorized, Code: "UPSTREAM_UNAUTHORIZED", Message: "iCloud 会话失效,请更新 Cookie"}
	}
	return &BackendError{Status: http.StatusBadGateway, Code: "UPSTREAM_FAILURE", Message: "iCloud 登录失败,请稍后重试"}
}

// RemoveAccount 删除账号。
func (b *managerBackend) RemoveAccount(id string) bool {
	return b.mgr.RemoveAccount(id)
}

// Run business requests and commit their session updates even when a later operation fails.
func (b *managerBackend) CreateAlias(id, label string) (result *hme.CreateResult, err error) {
	err = b.mgr.MutateAliases(id, func(c *hme.Client) error { var e error; result, e = c.CreateAlias(label, 5); return e })
	return result, businessErr("创建邮箱失败", err)
}
func (b *managerBackend) ListAliases(id string) (result []hme.Alias, err error) {
	result, err = b.mgr.ListAliases(id)
	return result, businessErr("获取别名列表失败", err)
}
func (b *managerBackend) SetAliasActive(id, alias string, active bool) (success bool, err error) {
	err = b.mgr.MutateAliases(id, func(c *hme.Client) error {
		var e error
		if active {
			success, e = c.ReactivateHME(alias)
		} else {
			success, e = c.DeactivateHME(alias)
		}
		if e == nil && !success {
			return errors.New("iCloud 未确认别名状态变更")
		}
		return e
	})
	return success, businessErr("更新别名状态失败", err)
}
func (b *managerBackend) UpdateAliasLabel(id, alias, label string) error {
	return businessErr("修改标签失败", b.mgr.WithHME(id, func(c *hme.Client) error { return c.UpdateLabel(alias, label) }))
}

func (b *managerBackend) DeleteAlias(id, alias string) error {
	return businessErr("删除失败", b.mgr.MutateAliases(id, func(c *hme.Client) error { return c.Delete(alias) }))
}

// ListInbox 读取收件箱摘要:IMAP (App Password) 优先,Web API (Cookie) 回退。
func (b *managerBackend) ListInbox(q InboxQuery) (InboxResult, error) {
	// 优先使用 IMAP 连接池 (App Password 认证,复用长连接)
	var imapMessages []mail.Message
	poolErr := b.mgr.WithMailClient(q.AccountID, func(mc *mail.Client) error {
		var e error
		if q.Alias != "" {
			imapMessages, e = mc.FindByRecipient(q.Alias, q.Limit, q.Days)
		} else {
			imapMessages, e = mc.ListInbox(q.Limit, q.Days)
		}
		return e
	})
	if poolErr == nil {
		return InboxResult{
			AccountID: q.AccountID,
			Alias:     q.Alias,
			Count:     len(imapMessages),
			Messages:  imapMessages,
			Method:    "imap",
		}, nil
	}
	// IMAP 失败,继续尝试 Web API

	// 回退到 Web API (Cookie 认证,无需 App Password)
	var messages []mail.Message
	err := b.mgr.WithWebMail(q.AccountID, func(c *mail.WebClient) error {
		var e error
		if q.Alias != "" {
			messages, e = c.FindByAlias(q.Alias, q.Limit)
		} else {
			messages, e = c.ListInbox(q.Limit)
		}
		return e
	})
	if err != nil {
		return InboxResult{}, businessErr("读取邮件失败", err)
	}
	return InboxResult{AccountID: q.AccountID, Alias: q.Alias, Count: len(messages), Messages: messages, Method: "web_api"}, nil
}

func parseIMAPUID(messageID string) (uint32, bool) {
	uid, err := strconv.ParseUint(messageID, 10, 32)
	if err != nil || uid == 0 {
		return 0, false
	}
	return uint32(uid), true
}

func mapIMAPMessageErr(msg string, err error) *BackendError {
	if errors.Is(err, account.ErrAccountMissing) || strings.Contains(err.Error(), "账号不存在") {
		return &BackendError{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Message: "账号不存在"}
	}
	if strings.Contains(err.Error(), "未设置") {
		return &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: err.Error()}
	}
	return &BackendError{Status: http.StatusBadGateway, Code: "UPSTREAM_FAILURE", Message: msg}
}

func (b *managerBackend) GetMessage(accountID, messageID, method string) (*mail.FullMessage, error) {
	if method == "imap" {
		uid, ok := parseIMAPUID(messageID)
		if !ok {
			return nil, &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: "account_id 或邮件 ID 无效"}
		}
		var message *mail.FullMessage
		err := b.mgr.WithMailClient(accountID, func(mc *mail.Client) error {
			var e error
			message, e = mc.GetFull(uid)
			return e
		})
		if err != nil {
			return nil, mapIMAPMessageErr("读取邮件详情失败", err)
		}
		return message, nil
	}

	if method == "" {
		if uid, ok := parseIMAPUID(messageID); ok {
			var message *mail.FullMessage
			err := b.mgr.WithMailClient(accountID, func(mc *mail.Client) error {
				var e error
				message, e = mc.GetFull(uid)
				return e
			})
			if err == nil {
				return message, nil
			}
		}
	}

	var message *mail.FullMessage
	err := b.mgr.WithWebMail(accountID, func(wc *mail.WebClient) error {
		var e error
		message, e = wc.GetMessage(messageID)
		return e
	})
	if err != nil {
		return nil, businessErr("读取邮件详情失败", err)
	}
	return message, nil
}

func (b *managerBackend) DeleteMessage(accountID, messageID, method string) error {
	if method == "imap" {
		uid, ok := parseIMAPUID(messageID)
		if !ok {
			return &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: "account_id 或邮件 ID 无效"}
		}
		err := b.mgr.WithMailClient(accountID, func(mc *mail.Client) error {
			return mc.Delete(uid)
		})
		if err != nil {
			return mapIMAPMessageErr("删除邮件失败", err)
		}
		return nil
	}

	if method == "" {
		if uid, ok := parseIMAPUID(messageID); ok {
			err := b.mgr.WithMailClient(accountID, func(mc *mail.Client) error {
				return mc.Delete(uid)
			})
			if err == nil {
				return nil
			}
		}
	}

	err := b.mgr.WithWebMail(accountID, func(wc *mail.WebClient) error {
		return wc.DeleteMessage(messageID)
	})
	if err != nil {
		return businessErr("删除邮件失败", err)
	}
	return nil
}

// Reload 重新加载配置。
func (b *managerBackend) Reload() error {
	if err := b.mgr.Reload(); err != nil {
		return &BackendError{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Message: "重新加载配置失败"}
	}
	return nil
}

// mapAccountErr 把账号管理器错误映射为稳定错误。
func mapAccountErr(err error) *BackendError {
	if special := sessionErr(err); special != nil {
		return special
	}
	msg := err.Error()
	if strings.Contains(msg, "账号不存在") {
		return &BackendError{Status: http.StatusNotFound, Code: "ACCOUNT_NOT_FOUND", Message: "账号不存在"}
	}
	if strings.Contains(msg, "Cookie") && strings.Contains(msg, "未配置") {
		return &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: "账号未配置 Cookie"}
	}
	return &BackendError{Status: http.StatusBadRequest, Code: "VALIDATION_ERROR", Message: msg}
}

func sessionErr(err error) *BackendError {
	switch {
	case errors.Is(err, account.ErrSessionBusy):
		return &BackendError{409, "SESSION_BUSY", account.ErrSessionBusy.Error()}
	case errors.Is(err, account.ErrSessionChanged):
		return &BackendError{409, "SESSION_CHANGED", account.ErrSessionChanged.Error()}
	case errors.Is(err, account.ErrSessionSave):
		return &BackendError{500, "SESSION_SAVE_FAILED", account.ErrSessionSave.Error()}
	case errors.Is(err, account.ErrInvalidReplacement):
		return &BackendError{400, "VALIDATION_ERROR", account.ErrInvalidReplacement.Error()}
	}
	return nil
}
func businessErr(msg string, err error) error {
	if err == nil {
		return nil
	}
	if be := sessionErr(err); be != nil {
		return be
	}
	if errors.Is(err, account.ErrAccountMissing) || errors.Is(err, account.ErrNoCookies) {
		return mapAccountErr(err)
	}
	if errors.Is(err, websession.ErrExpired) {
		return &BackendError{401, "UPSTREAM_UNAUTHORIZED", "iCloud 会话失效，请更新 Cookie 或重新登录"}
	}
	return &BackendError{502, "UPSTREAM_FAILURE", msg}
}

// asBackendError 提取 BackendError,非 BackendError 统一为 INTERNAL_ERROR。
func asBackendError(err error) *BackendError {
	var be *BackendError
	if errors.As(err, &be) {
		return be
	}
	return &BackendError{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Message: "内部错误"}
}

// cookieInputToJSON 把 handler 解析出的 map 转回 JSON 文本,交给 ParseCookieInput。
func cookieInputToJSON(cookies map[string]string) string {
	raw, err := json.Marshal(cookies)
	if err != nil {
		return ""
	}
	return string(raw)
}
