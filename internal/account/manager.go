// Package account 实现多账号管理器。
//
// 负责账号 CRUD、Cookie 解析(Header String / JSON)、持久化到 accounts.json,
// 以及创建 HME 客户端和邮件客户端。对应原 Python 项目 account_manager.py。
package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"icloud-hme/internal/hme"
	"icloud-hme/internal/mail"
)

// Account 描述一个 iCloud 账号。
type Account struct {
	mailboxRevision uint64      // invalidates IMAP verification started before a detach or replacement
	WebSession      WebHealth   `json:"web_session"`
	WebFailures     int         `json:"web_failures,omitempty"`
	gate            *sync.Mutex // identity also acts as the in-flight session generation

	ID              string            `json:"id"`
	Name            string            `json:"name"`
	RealEmail       string            `json:"real_email"`
	ICloudEmail     string            `json:"icloud_email"`
	Cookies         map[string]string `json:"cookies"`
	Host            string            `json:"host"`
	Proxy           string            `json:"proxy,omitempty"` // HTTP/SOCKS5 代理
	AppPassword     string            `json:"app_password,omitempty"`
	Mailbox         *MailboxConfig    `json:"mailbox,omitempty"`
	Status          string            `json:"status"` // active / error
	AliasesSyncedAt string            `json:"aliases_synced_at,omitempty"`
	AliasTotal      int               `json:"alias_total"`
	AliasActive     int               `json:"alias_active"`
	LastValidated   string            `json:"last_validated"`
	LastError       string            `json:"last_error,omitempty"`
	CreatedAt       string            `json:"created_at"`
}

// MailboxConfig selects an external IMAP inbox for reading; it does not configure forwarding.
type MailboxConfig struct {
	Provider string `json:"provider"`
	Email    string `json:"email"`
	IMAPHost string `json:"imap_host"`
	IMAPPort int    `json:"imap_port"`
	Password string `json:"password,omitempty"`
}

// Manager 管理多个 iCloud 账号,线程安全。
type Manager struct {
	mu       sync.RWMutex
	accounts map[string]*Account
	dataDir  string
	dataFile string
	probe    sessionProbe
	imapPool *mail.Pool // IMAP 长连接池
}

// cloneCookies 返回 Cookie map 的独立副本。
func cloneCookies(cookies map[string]string) map[string]string {
	if cookies == nil {
		return nil
	}
	cloned := make(map[string]string, len(cookies))
	for k, v := range cookies {
		cloned[k] = v
	}
	return cloned
}

// copyAccount 返回账号的深拷贝(含 Cookies map),必须在持锁时调用。
func copyAccount(acc *Account) *Account {
	if acc == nil {
		return nil
	}
	cp := *acc
	cp.Cookies = cloneCookies(acc.Cookies)
	return &cp
}

// NewManager 创建管理器。dataDir 用于存放 accounts.json。
func NewManager(dataDir string) (*Manager, error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, err
	}
	m := &Manager{
		accounts: make(map[string]*Account),
		dataDir:  dataDir,
		dataFile: filepath.Join(dataDir, "accounts.json"),
		imapPool: mail.NewPool(), probe: probeApple,
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

// Close 释放 IMAP 连接池等资源。
func (m *Manager) Close() {
	if m.imapPool != nil {
		m.imapPool.Close()
	}
}

// Reload 重新加载 accounts.json 配置文件。
func (m *Manager) Reload() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.load()
}

func (m *Manager) load() error {
	raw, err := os.ReadFile(m.dataFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var wrapper struct {
		Accounts map[string]*Account `json:"accounts"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return err
	}
	m.accounts = wrapper.Accounts
	if m.accounts == nil {
		m.accounts = make(map[string]*Account)
	}
	return nil
}

func (m *Manager) save() error {
	wrapper := struct {
		Accounts  map[string]*Account `json:"accounts"`
		UpdatedAt string              `json:"updated_at"`
	}{
		Accounts:  m.accounts,
		UpdatedAt: time.Now().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(wrapper, "", "  ")
	if err != nil {
		return err
	}
	// Write a private sibling file; never truncate the last good credentials.
	f, err := os.CreateTemp(m.dataDir, ".accounts-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, m.dataFile)
}

// ParseCookieInput 解析 Cookie 输入,支持两种格式:
//   - Header String: "name1=value1; name2=value2; ..."
//   - JSON: {"name1":"value1","name2":"value2"}
//
// 值两端的双引号会被去掉。空输入返回错误。
func ParseCookieInput(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("空白输入 — 请粘贴 Cookie Header String 或 JSON")
	}

	// JSON 格式
	if strings.HasPrefix(raw, "{") {
		var cookies map[string]string
		if err := json.Unmarshal([]byte(raw), &cookies); err == nil && cookies != nil {
			out := make(map[string]string, len(cookies))
			for k, v := range cookies {
				if v = normalizeCookieValue(v); v != "" {
					out[k] = v
				}
			}
			if len(out) > 0 {
				return out, nil
			}
		}
	}

	// Header String 格式
	cookies := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		idx := strings.Index(part, "=")
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:idx])
		value := normalizeCookieValue(part[idx+1:])
		if name != "" {
			cookies[name] = value
		}
	}
	if len(cookies) == 0 {
		return nil, fmt.Errorf("无法解析 Cookie 输入,请提供 Header String 或 JSON 格式")
	}
	return cookies, nil
}

// normalizeCookieValue 去掉 Cookie 值两端的空白和双引号。
//
// 浏览器复制出的值常带引号(如 "v=1:s=1:d=123"),保留会让 dsid 解析出 `123"`,
// Web 邮件接口因此失败;hme.Client 发送时会自行补回引号。
func normalizeCookieValue(v string) string {
	return strings.Trim(strings.TrimSpace(v), `"`)
}

// AddAccount 添加一个账号。cookieInput 可为空,后续可通过 /login 获取。
//
// cookieInput 支持 Header String 或 JSON。校验失败仍会保存账号(status=error),
// 方便用户后续修正 Cookie 后重新校验。
//
// 兼容入口:新调用方请使用 AddAccountWithInput。
func (m *Manager) AddAccount(name, cookieInput, host, proxy string) (*Account, error) {
	if host == "" {
		host = "icloud.com"
	}
	acc, err := m.newAccount(name, "", cookieInput, host, proxy)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.accounts[acc.ID] = acc
	saveErr := m.save()
	if saveErr != nil {
		delete(m.accounts, acc.ID)
	}
	result := copyAccount(acc)
	m.mu.Unlock()
	if saveErr != nil {
		return nil, saveErr
	}
	return result, nil
}

// AddAccountWithInput 添加账号(带完整校验)。
//
// 无 Cookie 的添加路径不访问网络;有 Cookie 时在锁外对快照执行会话校验。
func (m *Manager) AddAccountWithInput(input AddAccountInput) (Summary, error) {
	name, err := validateName(input.Name)
	if err != nil {
		return Summary{}, err
	}
	if err := validateEmail(input.ICloudEmail); err != nil {
		return Summary{}, err
	}
	host, err := validateHost(input.Host)
	if err != nil {
		return Summary{}, err
	}
	proxy, err := validateProxy(input.Proxy)
	if err != nil {
		return Summary{}, err
	}
	acc, err := m.newAccount(name, input.ICloudEmail, input.CookieInput, host, proxy)
	if err != nil {
		return Summary{}, err
	}
	m.mu.Lock()
	m.accounts[acc.ID] = acc
	saveErr := m.save()
	if saveErr != nil {
		delete(m.accounts, acc.ID)
	}
	result := copyAccount(acc)
	m.mu.Unlock()
	if saveErr != nil {
		return Summary{}, saveErr
	}
	return result.Summary(), nil
}

// newAccount 构造账号;cookieInput 非空时在锁外对快照执行会话校验。
func (m *Manager) newAccount(name, icloudEmail, cookieInput, host, proxy string) (*Account, error) {
	var cookies map[string]string
	if cookieInput != "" {
		var err error
		cookies, err = ParseCookieInput(cookieInput)
		if err != nil {
			return nil, err
		}
	} else {
		cookies = make(map[string]string)
	}

	acc := &Account{
		ID:          "acc_" + uuid.New().String()[:8],
		Name:        name,
		RealEmail:   icloudEmail,
		ICloudEmail: icloudEmail,
		Cookies:     cookies,
		Host:        host,
		Proxy:       proxy,
		Status:      "pending", // 无 Cookie 时为 pending
		CreatedAt:   time.Now().Format(time.RFC3339),
	}

	// 有 Cookie 才校验会话
	if len(cookies) > 0 {
		acc.validateCookies()
	}
	return acc, nil
}

// validateCookies 用 Cookie 校验会话并填充账号身份(在锁外对快照操作)。
func (a *Account) validateCookies() {
	base := cloneCookies(a.Cookies)
	client, err := hme.NewClient(a.Cookies, a.Host, a.Proxy, false)
	if err == nil {
		defer client.Close()
		err = client.ValidateWebSession(context.Background())
	}
	var info *hme.AccountInfo
	if err == nil {
		info = client.AccountInfo()
		a.Cookies = client.Cookies
		_, _ = a.syncAliasCounts(client.ListAliases)
	}
	a.observe(base, info, err, time.Now())
	if err != nil {
		a.Status = "error"
	} else {
		a.Status = "active"
		a.updateIdentity(info)
	}
}

// UpdateMetadata 编辑账号基本信息(名称、iCloud 邮箱、主机),至少提供一个字段。
func (m *Manager) UpdateMetadata(id string, input UpdateAccountInput) (Summary, error) {
	if input.Name == nil && input.ICloudEmail == nil && input.Host == nil {
		return Summary{}, fmt.Errorf("至少需要提供一个可编辑字段")
	}
	var name, email, host *string
	if input.Name != nil {
		v, err := validateName(*input.Name)
		if err != nil {
			return Summary{}, err
		}
		name = &v
	}
	if input.ICloudEmail != nil {
		if err := validateEmail(*input.ICloudEmail); err != nil {
			return Summary{}, err
		}
		v := strings.TrimSpace(*input.ICloudEmail)
		email = &v
	}
	if input.Host != nil {
		v, err := validateHost(*input.Host)
		if err != nil {
			return Summary{}, err
		}
		host = &v
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.accounts[id]
	if !ok {
		return Summary{}, fmt.Errorf("账号不存在: %s", id)
	}
	old := *acc
	if name != nil {
		acc.Name = *name
	}
	if email != nil {
		acc.ICloudEmail = *email
	}
	if host != nil {
		if acc.Host != *host {
			acc.AliasesSyncedAt = ""
			acc.invalidateWeb()
		}
		acc.Host = *host
	}
	if err := m.save(); err != nil {
		*acc = old
		return Summary{}, err
	}
	return acc.Summary(), nil
}

// UpdateProxy 更新或清除账号代理。空字符串表示清除。
func (m *Manager) UpdateProxy(id, proxy string) (Summary, error) {
	proxy, err := validateProxy(proxy)
	if err != nil {
		return Summary{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.accounts[id]
	if !ok {
		return Summary{}, fmt.Errorf("账号不存在: %s", id)
	}
	old := *acc
	if acc.Proxy != proxy {
		acc.invalidateWeb()
	}
	acc.Proxy = proxy
	if err := m.save(); err != nil {
		*acc = old
		return Summary{}, err
	}
	return acc.Summary(), nil
}

// RemoveAccount 删除账号。
func (m *Manager) RemoveAccount(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[id]; !ok {
		return false
	}
	delete(m.accounts, id)
	_ = m.save()
	return true
}

// GetAccount 返回账号深拷贝(含 Cookies),调用方可安全使用。
func (m *Manager) GetAccount(id string) (*Account, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	acc, ok := m.accounts[id]
	if !ok {
		return nil, false
	}
	return copyAccount(acc), true
}

// ListAccounts 返回所有账号的深拷贝(脱敏,不含 Cookies),按活跃状态排序。
// 兼容入口:新调用方请使用 ListSummaries。
func (m *Manager) ListAccounts() []*Account {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Account, 0, len(m.accounts))
	for _, acc := range m.accounts {
		cp := copyAccount(acc)
		cp.Cookies = nil
		cp.AppPassword = ""
		if acc.Mailbox != nil {
			mailbox := *acc.Mailbox
			mailbox.Password = ""
			cp.Mailbox = &mailbox
		}
		out = append(out, cp)
	}
	return out
}

// ListSummaries 返回所有账号的安全摘要,排序为 active → pending → error,
// 同状态按 name、id 升序。
func (m *Manager) ListSummaries() []Summary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Summary, 0, len(m.accounts))
	for _, acc := range m.accounts {
		out = append(out, acc.Summary())
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := statusRank(out[i].Status), statusRank(out[j].Status)
		if ri != rj {
			return ri < rj
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// statusRank 返回状态的排序权重。
func statusRank(status string) int {
	switch status {
	case "active":
		return 0
	case "pending":
		return 1
	default:
		return 2
	}
}

// LoginAccount authenticates interactively; never persist the password or OTP.
func (m *Manager) LoginAccount(id, password string, otp hme.OTPProvider) (Summary, error) {
	snap, err := m.acquire(id, replaceSession)
	if err != nil {
		return Summary{}, err
	}
	defer snap.gate.Unlock()
	email := firstNonEmpty(snap.ICloudEmail, snap.RealEmail)
	if email == "" {
		return Summary{}, fmt.Errorf("账号未设置邮箱地址")
	}
	client, err := hme.NewClient(nil, snap.Host, snap.Proxy, false)
	if err != nil {
		return Summary{}, err
	}
	defer client.Close()
	if err = client.Login(email, password, otp); err != nil {
		return Summary{}, err
	}
	if err = client.ValidateWebSession(context.Background()); err != nil {
		return Summary{}, err
	}
	return m.commit(snap, client.Cookies, client.AccountInfo(), nil, true)
}

// MailClient 为指定账号创建 IMAP 邮件客户端(每次新建, 不走连接池)。
// 需要事先设置 iCloud 邮箱和 App 专用密码。
// 高频读信请用 WithMailClient 复用长连接。
func (m *Manager) MailClient(id string) (*mail.Client, error) {
	m.mu.RLock()
	acc, ok := m.accounts[id]
	var snap *Account
	if ok {
		snap = copyAccount(acc)
	}
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("账号不存在: %s", id)
	}
	if snap.Mailbox != nil && snap.Mailbox.Email != "" && snap.Mailbox.Password != "" {
		return mail.NewClientWithServer(snap.Mailbox.Email, snap.Mailbox.Password, snap.Mailbox.IMAPHost, snap.Mailbox.IMAPPort), nil
	}
	imapEmail := snap.ICloudEmail
	if imapEmail == "" {
		imapEmail = snap.RealEmail
	}
	if !isICloudDomain(imapEmail) {
		return nil, fmt.Errorf("账号未设置 iCloud 邮箱 (当前: %s)", imapEmail)
	}
	if snap.AppPassword == "" {
		return nil, fmt.Errorf("账号未设置 App 专用密码")
	}
	return mail.NewClient(imapEmail, snap.AppPassword), nil
}

// WithMailClient 使用连接池中的长连接执行 fn(串行/账号级)。
// fn 返回后连接保留在池中, 不会 Logout。
func (m *Manager) WithMailClient(id string, fn func(*mail.Client) error) error {
	m.mu.RLock()
	acc, ok := m.accounts[id]
	var mailbox *MailboxConfig
	if ok && acc.Mailbox != nil {
		copy := *acc.Mailbox
		mailbox = &copy
	}
	m.mu.RUnlock()
	if mailbox != nil && mailbox.Email != "" && mailbox.Password != "" {
		mc := mail.NewClientWithServer(mailbox.Email, mailbox.Password, mailbox.IMAPHost, mailbox.IMAPPort)
		if err := mc.Connect(); err != nil {
			return err
		}
		defer mc.Disconnect()
		return fn(mc)
	}
	imapEmail, appPassword, err := m.imapCreds(id)
	if err != nil {
		return err
	}
	if m.imapPool == nil {
		m.imapPool = mail.NewPool()
	}
	return m.imapPool.Do(imapEmail, appPassword, fn)
}

func (m *Manager) imapCreds(id string) (imapEmail, appPassword string, err error) {
	m.mu.RLock()
	acc, ok := m.accounts[id]
	var snap *Account
	if ok {
		snap = copyAccount(acc)
	}
	m.mu.RUnlock()
	if !ok {
		return "", "", fmt.Errorf("账号不存在: %s", id)
	}
	imapEmail = snap.ICloudEmail
	if imapEmail == "" {
		imapEmail = snap.RealEmail
	}
	if !isICloudDomain(imapEmail) {
		return "", "", fmt.Errorf("账号未设置 iCloud 邮箱 (当前: %s)", imapEmail)
	}
	if snap.AppPassword == "" {
		return "", "", fmt.Errorf("账号未设置 App 专用密码")
	}
	return imapEmail, snap.AppPassword, nil
}

var (
	ErrMailboxChanged = errors.New("收件邮箱配置已更改，请刷新后再试")
	ErrMailboxSave    = errors.New("收件邮箱设置未能保存，请检查数据目录")
)

// SetMailbox validates and stores an external IMAP mailbox after testing it.
func (m *Manager) SetMailbox(id string, config MailboxConfig) (Summary, error) {
	config.Provider = strings.TrimSpace(config.Provider)
	config.Email = strings.TrimSpace(config.Email)
	config.IMAPHost = strings.TrimSpace(config.IMAPHost)
	if config.Email == "" || config.IMAPHost == "" || config.Password == "" {
		return Summary{}, fmt.Errorf("收件邮箱、IMAP 服务器和授权码不能为空")
	}
	if strings.Contains(config.IMAPHost, "://") || config.IMAPPort < 1 || config.IMAPPort > 65535 {
		return Summary{}, fmt.Errorf("IMAP 服务器或端口无效")
	}
	m.mu.RLock()
	initial := m.accounts[id]
	if initial == nil {
		m.mu.RUnlock()
		return Summary{}, ErrAccountMissing
	}
	revision := initial.mailboxRevision
	m.mu.RUnlock()
	mc := mail.NewClientWithServer(config.Email, config.Password, config.IMAPHost, config.IMAPPort)
	if err := mc.Connect(); err != nil {
		return Summary{}, err
	}
	_, err := mc.InboxCount()
	mc.Disconnect()
	if err != nil {
		return Summary{}, err
	}
	return m.commitVerifiedMailbox(id, initial, revision, &config)
}

func (m *Manager) commitVerifiedMailbox(id string, initial *Account, revision uint64, config *MailboxConfig) (Summary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	acc := m.accounts[id]
	if acc == nil {
		return Summary{}, ErrAccountMissing
	}
	if acc != initial || acc.mailboxRevision != revision {
		return Summary{}, ErrMailboxChanged
	}
	return m.storeMailboxLocked(acc, config)
}

// ClearMailbox forgets only this account's external IMAP credentials. No network access is needed.
func (m *Manager) ClearMailbox(id string) (Summary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	acc := m.accounts[id]
	if acc == nil {
		return Summary{}, ErrAccountMissing
	}
	return m.storeMailboxLocked(acc, nil)
}

func (m *Manager) storeMailboxLocked(acc *Account, config *MailboxConfig) (Summary, error) {
	previous := acc.Mailbox
	if previous != nil || config != nil {
		acc.Mailbox = config
		if err := m.save(); err != nil {
			acc.Mailbox = previous
			return Summary{}, ErrMailboxSave
		}
	}
	// Even a repeated detach cancels an outstanding verification of a new mailbox.
	acc.mailboxRevision++
	return acc.Summary(), nil
}

// SetAppPassword 设置 iCloud 邮箱和 App 专用密码,并测试 IMAP 连接。
func (m *Manager) SetAppPassword(id, icloudEmail, appPassword string) error {
	if icloudEmail == "" {
		return fmt.Errorf("iCloud 邮箱不能为空")
	}
	if appPassword == "" {
		return fmt.Errorf("App 专用密码不能为空")
	}

	m.mu.RLock()
	_, ok := m.accounts[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("账号不存在: %s", id)
	}

	// 测试连接(锁外)
	mc := mail.NewClient(icloudEmail, appPassword)
	if err := mc.Connect(); err != nil {
		return err
	}
	count, err := mc.InboxCount()
	mc.Disconnect()
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.accounts[id]
	if !ok {
		return fmt.Errorf("账号不存在: %s", id)
	}
	acc.ICloudEmail = icloudEmail
	acc.AppPassword = appPassword
	if err := m.save(); err != nil {
		return err
	}
	_ = count
	return nil
}

// UpdateCookies validates the proposed replacement before discarding working credentials.
func (m *Manager) UpdateCookies(id string, cookies map[string]string) error {
	if len(cookies) == 0 {
		return fmt.Errorf("cookies 不能为空")
	}
	snap, err := m.acquire(id, replaceSession)
	if err != nil {
		return err
	}
	defer snap.gate.Unlock()
	candidate := *snap
	candidate.Cookies = cloneCookies(cookies)
	info, err := m.probe(context.Background(), &candidate)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidReplacement, err)
	}
	// Compare with the supplied values, not the previous login: importing a
	// cookie is not itself a rotation issued by Apple.
	snap.Cookies = cookies
	_, err = m.commit(snap, candidate.Cookies, info, nil, true)
	return err
}

// ---- 辅助函数 ----

// deriveICloudEmail 从账号身份推导 iCloud 邮箱地址(用于 IMAP 登录)。
//
// 规则:
//  1. primaryEmail 是 @icloud.com/@me.com/@mac.com → 直接用
//  2. appleId 是上述域名 → 直接用
//  3. appleId 是第三方邮箱(如 @qq.com) → 取 local part 拼 @icloud.com
func deriveICloudEmail(info *hme.AccountInfo) string {
	primary := strings.TrimSpace(info.PrimaryEmail)
	appleID := strings.TrimSpace(info.AppleID)

	if isICloudDomain(primary) {
		return primary
	}
	if isICloudDomain(appleID) {
		return appleID
	}
	if strings.Contains(appleID, "@") {
		local := strings.SplitN(appleID, "@", 2)[0]
		return local + "@icloud.com"
	}
	return firstNonEmpty(primary, appleID)
}

func isICloudDomain(email string) bool {
	return email != "" && (strings.Contains(email, "@icloud.com") ||
		strings.Contains(email, "@me.com") ||
		strings.Contains(email, "@mac.com"))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
