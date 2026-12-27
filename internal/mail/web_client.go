// Package mail - iCloud Web 邮件客户端
//
// 使用 Cookie 认证通过 iCloud Web API 读取邮件，
// 无需 App Password。基于 mccgateway 服务。
package mail

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"icloud-hme/internal/websession"
)

// WebClientBuildNumber 是与浏览器一致的 mccgateway 邮件接口构建号。
const WebClientBuildNumber = "2624Build13"

// WebClient 是 iCloud Web 邮件客户端。
type WebClient struct {
	cookies       map[string]string
	dsid          string
	clientID      string
	mccGatewayURL string
	mailWSURL     string
	host          string // "icloud.com" 或 "icloud.com.cn"
	httpc         tls_client.HttpClient
}

// NewWebClient 创建一个 Web 邮件客户端。
func NewWebClient(cookies map[string]string, dsid, host, gateway, proxy string) (*WebClient, error) {
	gateway = strings.TrimRight(strings.TrimSpace(gateway), "/")
	gateway = strings.TrimSuffix(gateway, ":443")
	if !websession.TrustedEndpoint(gateway) {
		return nil, fmt.Errorf("无效的 iCloud 邮件服务地址")
	}
	options := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(30),
		tls_client.WithClientProfile(profiles.Chrome_146),
		tls_client.WithNotFollowRedirects(),
	}

	if proxy != "" {
		options = append(options, tls_client.WithProxyUrl(proxy))
	}
	httpc, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), options...)
	if err != nil {
		return nil, err
	}
	if host == "" {
		host = "icloud.com"
	}

	c := &WebClient{
		cookies:       cookies,
		dsid:          dsid,
		clientID:      uuid.New().String(),
		host:          host,
		httpc:         httpc,
		mccGatewayURL: gateway,
	}

	return c, nil
}

// SetMailWSURL 设置 iCloud mailws 服务地址(用于删除邮件等 JSON-RPC 操作)。
func (c *WebClient) SetMailWSURL(raw string) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	raw = strings.TrimSuffix(raw, ":443")
	if websession.TrustedEndpoint(raw) {
		c.mailWSURL = raw
	}
}

func (c *WebClient) resolvedMailWSURL() string {
	if websession.TrustedEndpoint(c.mailWSURL) {
		return c.mailWSURL
	}
	if strings.Contains(c.mccGatewayURL, "-mccgateway.") {
		derived := strings.Replace(c.mccGatewayURL, "-mccgateway.", "-mailws.", 1)
		if websession.TrustedEndpoint(derived) {
			return derived
		}
	}
	return ""
}

func (c *WebClient) Close() { c.httpc.CloseIdleConnections() }

// originFor 根据目标服务地址选择一致的 Web Origin。
func (c *WebClient) originFor(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		h := strings.ToLower(u.Hostname())
		if h == "icloud.com.cn" || strings.HasSuffix(h, ".icloud.com.cn") {
			return "https://www.icloud.com.cn"
		}
		if h == "icloud.com" || strings.HasSuffix(h, ".icloud.com") {
			return "https://www.icloud.com"
		}
	}
	return "https://www." + c.host
}

// setCommonHeaders 设置与浏览器一致的通用请求头。
func (c *WebClient) setCommonHeaders(req *http.Request, targetURL string) {
	origin := c.originFor(targetURL)
	req.Header.Set("Cookie", websession.Header(c.cookies))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Site", "same-site")
}

// withParams 给 URL 追加 clientBuildNumber / clientId / dsid 查询参数。
func (c *WebClient) withParams(rawURL string) string {
	sep := "?"
	if strings.Contains(rawURL, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%sclientBuildNumber=%s&clientMasteringNumber=%s&clientId=%s&dsid=%s",
		rawURL, sep, WebClientBuildNumber, WebClientBuildNumber, c.clientID, c.dsid)
}

func (c *WebClient) postJSON(targetURL string, payload any) ([]byte, error) {
	var rawBody []byte
	switch v := payload.(type) {
	case string:
		rawBody = []byte(v)
	case []byte:
		rawBody = v
	default:
		var err error
		rawBody, err = json.Marshal(v)
		if err != nil {
			return nil, err
		}
	}

	reqURL := c.withParams(targetURL)
	req, err := http.NewRequest("POST", reqURL, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	c.setCommonHeaders(req, targetURL)

	resp, err := c.httpc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	websession.Apply(c.cookies, resp, time.Now())
	if resp.StatusCode != 200 {
		return nil, websession.HTTPError(resp.StatusCode)
	}
	if strings.Contains(string(body), `"success":false`) {
		return nil, fmt.Errorf("iCloud 邮件接口返回失败: %s", truncate(string(body), 300))
	}
	return body, nil
}

// threadSearchResp 是 thread/search 接口的响应结构。
type threadSearchResp struct {
	TotalThreadsReturned int `json:"totalThreadsReturned"`
	ThreadList           []struct {
		ThreadID  string   `json:"threadId"`
		Subject   string   `json:"subject"`
		Senders   []string `json:"senders"`
		Preview   string   `json:"preview"`
		Timestamp int64    `json:"timestamp"`
	} `json:"threadList"`
}

type webMessagePart struct {
	ContentType string `json:"contentType"`
	PartID      string `json:"partId"`
	IsAttach    bool   `json:"isAttach"`
	Size        int    `json:"size"`
}

type webMessageMetadata struct {
	UID      string           `json:"uid"`
	Date     int64            `json:"date"`
	Folder   string           `json:"folder"`
	SentDate string           `json:"sentDate"`
	Subject  string           `json:"subject"`
	From     []string         `json:"from"`
	To       []string         `json:"to"`
	Parts    []webMessagePart `json:"parts"`
}

type threadGetResp struct {
	MessageMetadataList []webMessageMetadata `json:"messageMetadataList"`
}

type webMessageGetResp struct {
	GUID        string   `json:"guid"`
	LongHeader  string   `json:"longHeader"`
	To          []string `json:"to"`
	From        []string `json:"from"`
	ContentType string   `json:"contentType"`
	Parts       []struct {
		GUID        string `json:"guid"`
		PartID      string `json:"partId"`
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"parts"`
}

// search 执行 thread/search 请求,返回解析后的邮件列表。
func (c *WebClient) search(payload string) ([]Message, error) {
	body, err := c.postJSON(c.mccGatewayURL+"/mailws2/v1/thread/search", payload)
	if err != nil {
		return nil, err
	}

	var result threadSearchResp
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("解析邮件响应失败: %w", err)
	}

	messages := make([]Message, 0, len(result.ThreadList))
	for _, t := range result.ThreadList {
		from := ""
		if len(t.Senders) > 0 {
			from = t.Senders[0]
		}
		date := ""
		if t.Timestamp > 0 {
			date = time.UnixMilli(t.Timestamp).Format(time.RFC3339)
		}
		messages = append(messages, Message{
			ID:      t.ThreadID,
			From:    from,
			Subject: t.Subject,
			Preview: sanitizePreview(t.Preview),
			Date:    date,
		})
	}
	return messages, nil
}

// ListInbox 列出收件箱邮件。
func (c *WebClient) ListInbox(limit int) ([]Message, error) {
	payload := fmt.Sprintf(`{"responseType":"THREAD_DIGEST","includeFolderStatus":true,"maxResults":%d,"sessionHeaders":{"folder":"INBOX","modseq":null,"threadmodseq":null,"condstore":1,"qresync":1,"threadmode":1}}`, limit)
	return c.search(payload)
}

// SearchMails 搜索邮件。query 为空时等价于 ListInbox。
func (c *WebClient) SearchMails(query string, limit int) ([]Message, error) {
	if query == "" {
		return c.ListInbox(limit)
	}
	payload := fmt.Sprintf(`{"responseType":"THREAD_DIGEST","includeFolderStatus":false,"maxResults":%d,"query":%q,"sessionHeaders":{"folder":"INBOX","condstore":1,"qresync":1,"threadmode":1}}`, limit, query)
	return c.search(payload)
}

// FindByAlias 查找发给指定别名的邮件——在本地过滤(Web API 不支持收件人搜索)。
func (c *WebClient) FindByAlias(alias string, limit int) ([]Message, error) {
	// 拉取收件箱全部邮件(最多取 2*limit),本地过滤
	batchSize := limit * 2
	if batchSize < 50 {
		batchSize = 50
	}
	raw, err := c.ListInbox(batchSize)
	if err != nil {
		return nil, err
	}

	// 本地过滤: To/CC/BCC 或主题中包含 alias
	filtered := make([]Message, 0, limit)
	for _, m := range raw {
		if strings.Contains(strings.ToLower(m.Subject), strings.ToLower(alias)) ||
			strings.Contains(strings.ToLower(m.From), strings.ToLower(alias)) ||
			strings.Contains(strings.ToLower(m.To), strings.ToLower(alias)) {
			filtered = append(filtered, m)
			if len(filtered) >= limit {
				break
			}
		}
	}
	return filtered, nil
}

func (c *WebClient) getThreadMetadata(threadID string) ([]webMessageMetadata, error) {
	payload := map[string]any{
		"threadId":        threadID,
		"includeLabelIds": false,
		"sessionHeaders": map[string]any{
			"folder":     "INBOX",
			"condstore":  1,
			"qresync":    1,
			"threadmode": 1,
		},
	}
	body, err := c.postJSON(c.mccGatewayURL+"/mailws2/v1/thread/get", payload)
	if err != nil {
		return nil, err
	}
	var resp threadGetResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("解析邮件元数据失败: %w", err)
	}
	if len(resp.MessageMetadataList) == 0 {
		return nil, fmt.Errorf("邮件不存在")
	}
	return resp.MessageMetadataList, nil
}

func (c *WebClient) fetchMessageParts(uid, folder string, parts []string) (*webMessageGetResp, error) {
	payload := map[string]any{
		"uid":            uid,
		"parts":          parts,
		"dontMarkAsRead": true,
		"sessionHeaders": map[string]any{
			"folder":     folder,
			"condstore":  1,
			"qresync":    1,
			"threadmode": 1,
		},
	}
	body, err := c.postJSON(c.mccGatewayURL+"/mailws2/v1/message/get", payload)
	if err != nil {
		return nil, err
	}
	var resp webMessageGetResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("解析邮件正文失败: %w", err)
	}
	return &resp, nil
}

// GetMessage 通过 Web API 获取单封邮件的完整详情与正文(不标记已读)。
func (c *WebClient) GetMessage(threadID string) (*FullMessage, error) {
	list, err := c.getThreadMetadata(threadID)
	if err != nil {
		return nil, err
	}
	meta := pickLatestMessage(list)
	if meta.UID == "" {
		return nil, fmt.Errorf("邮件缺少 UID")
	}
	folder := strings.TrimSpace(meta.Folder)
	if folder == "" {
		folder = "INBOX"
	}

	partIDs, guessed := selectWebBodyParts(meta.Parts)
	msgResp, err := c.fetchMessageParts(meta.UID, folder, partIDs)
	if err != nil {
		return nil, err
	}

	bodyText, chosenCT, rawHTML := extractWebBody(meta.Parts, partIDs, msgResp)
	if bodyText == "" && guessed {
		if fallbackResp, ferr := c.fetchMessageParts(meta.UID, folder, []string{"2.1"}); ferr == nil {
			text, ct, html := extractWebBody(meta.Parts, []string{"2.1"}, fallbackResp)
			// 回退也没有内容时保留首次结果(如只含图片的 HTML)
			if text != "" || html != "" {
				msgResp, bodyText, chosenCT = fallbackResp, text, ct
				// 回退没有 HTML 时保留首次取得的源码
				if html != "" {
					rawHTML = html
				}
			}
		}
	}

	fromList := msgResp.From
	if len(fromList) == 0 {
		fromList = meta.From
	}
	from := strings.Join(fromList, ", ")
	if from == "" {
		from = extractLongHeaderField(msgResp.LongHeader, "From")
	}

	toList := msgResp.To
	if len(toList) == 0 {
		toList = meta.To
	}
	to := strings.Join(toList, ", ")
	if to == "" {
		to = extractLongHeaderField(msgResp.LongHeader, "To")
	}

	subject := meta.Subject
	if subject == "" {
		subject = extractLongHeaderField(msgResp.LongHeader, "Subject")
	}

	date := meta.SentDate
	if meta.Date > 0 {
		date = time.UnixMilli(meta.Date).Format(time.RFC3339)
	}

	if chosenCT == "" {
		chosenCT = "text/plain"
	}

	return &FullMessage{
		Message: Message{
			ID:      threadID,
			From:    decodeHeader(from),
			To:      decodeHeader(to),
			Subject: decodeHeader(subject),
			Date:    date,
			Preview: bodyText,
		},
		Body:        bodyText,
		HTML:        rawHTML,
		ContentType: chosenCT,
	}, nil
}

// DeleteMessage 通过 Web API 删除收件箱中的邮件线程。
func (c *WebClient) DeleteMessage(threadID string) error {
	list, err := c.getThreadMetadata(threadID)
	if err != nil {
		return err
	}
	folder, uids := collectThreadUIDs(list)
	if len(uids) == 0 {
		return fmt.Errorf("邮件不存在")
	}
	wsURL := c.resolvedMailWSURL()
	if wsURL == "" {
		return fmt.Errorf("缺少 iCloud 邮件删除服务地址")
	}

	payload := map[string]any{
		"jsonrpc": "2.0",
		"method":  "delete",
		"params": map[string]any{
			"folder":       "folder:" + folder,
			"uids":         uids,
			"rollbackslot": "0.0",
		},
	}
	body, err := c.postJSON(wsURL+"/wm/message", payload)
	if err != nil {
		return err
	}
	root := gjson.ParseBytes(body)
	if errVal := root.Get("error"); errVal.Exists() && errVal.Type != gjson.Null {
		return fmt.Errorf("删除邮件失败: %s", truncate(errVal.Raw, 200))
	}
	if !root.Get("result").Exists() {
		return fmt.Errorf("iCloud 未确认删除邮件")
	}
	return nil
}

func pickLatestMessage(list []webMessageMetadata) webMessageMetadata {
	var inbox []webMessageMetadata
	for _, m := range list {
		if strings.EqualFold(m.Folder, "INBOX") {
			inbox = append(inbox, m)
		}
	}
	candidates := inbox
	if len(candidates) == 0 {
		candidates = list
	}
	best := candidates[0]
	for _, m := range candidates[1:] {
		if m.Date >= best.Date {
			best = m
		}
	}
	return best
}

func collectThreadUIDs(list []webMessageMetadata) (string, []string) {
	folder := "INBOX"
	var inbox []webMessageMetadata
	for _, m := range list {
		if strings.EqualFold(m.Folder, "INBOX") && m.UID != "" {
			inbox = append(inbox, m)
		}
	}
	candidates := inbox
	if len(candidates) == 0 {
		candidates = list
		for _, m := range list {
			if m.Folder != "" {
				folder = m.Folder
				break
			}
		}
	}
	seen := make(map[string]struct{}, len(candidates))
	uids := make([]string, 0, len(candidates))
	for _, m := range candidates {
		if m.UID == "" {
			continue
		}
		if _, ok := seen[m.UID]; ok {
			continue
		}
		seen[m.UID] = struct{}{}
		uids = append(uids, m.UID)
	}
	return folder, uids
}

func selectWebBodyParts(parts []webMessagePart) ([]string, bool) {
	if len(parts) == 0 {
		return []string{"1"}, true
	}
	seen := make(map[string]struct{}, len(parts))
	add := func(dst *[]string, id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		*dst = append(*dst, id)
	}

	var plainIDs, htmlIDs, otherIDs []string
	for _, p := range parts {
		if p.IsAttach || strings.TrimSpace(p.PartID) == "" {
			continue
		}
		ct := strings.ToLower(strings.TrimSpace(p.ContentType))
		switch {
		case strings.HasPrefix(ct, "text/plain"):
			add(&plainIDs, p.PartID)
		case strings.HasPrefix(ct, "text/html"):
			add(&htmlIDs, p.PartID)
		default:
			add(&otherIDs, p.PartID)
		}
	}

	selected := append(plainIDs, htmlIDs...)
	if len(selected) > 0 {
		return selected, false
	}
	if len(otherIDs) > 0 {
		return otherIDs, false
	}
	return []string{"1"}, true
}

// extractWebBody 返回清洗后的正文、正文类型,以及未清洗的 HTML 源码(无 HTML part 时为空)。
func extractWebBody(metaParts []webMessagePart, requestedIDs []string, resp *webMessageGetResp) (text, contentType, rawHTML string) {
	if resp == nil || len(resp.Parts) == 0 {
		return "", "", ""
	}
	typeByID := make(map[string]string, len(metaParts))
	for _, mp := range metaParts {
		if mp.PartID != "" {
			typeByID[mp.PartID] = strings.ToLower(strings.TrimSpace(mp.ContentType))
		}
	}

	var plainTexts, htmlTexts, otherTexts, rawHTMLs []string
	for i, part := range resp.Parts {
		if strings.TrimSpace(part.Content) == "" {
			continue
		}
		ct := strings.ToLower(strings.TrimSpace(part.ContentType))
		if ct == "" && part.PartID != "" {
			ct = typeByID[part.PartID]
		}
		if ct == "" && part.GUID != "" {
			if idx := strings.LastIndex(part.GUID, "/"); idx >= 0 {
				ct = typeByID[part.GUID[idx+1:]]
			}
		}
		if ct == "" && i < len(requestedIDs) {
			ct = typeByID[requestedIDs[i]]
		}
		if ct == "" {
			ct = strings.ToLower(strings.TrimSpace(resp.ContentType))
		}

		switch {
		case strings.HasPrefix(ct, "text/html") || looksLikeHTMLBody(part.Content):
			// 声明为纯文本的段不算 HTML 源码,即使内容形似标签(如 <brad@example.com>)
			if !strings.HasPrefix(ct, "text/plain") {
				rawHTMLs = append(rawHTMLs, part.Content)
			}
			if cleaned := sanitizePreview(part.Content); cleaned != "" {
				htmlTexts = append(htmlTexts, cleaned)
			}
		case strings.HasPrefix(ct, "text/plain"):
			if cleaned := sanitizePlainPreview(part.Content); cleaned != "" {
				plainTexts = append(plainTexts, cleaned)
			}
		default:
			if cleaned := sanitizePreview(part.Content); cleaned != "" {
				otherTexts = append(otherTexts, cleaned)
			}
		}
	}

	rawHTML = strings.Join(rawHTMLs, "\n\n")
	if len(plainTexts) > 0 {
		return strings.Join(plainTexts, "\n\n"), "text/plain", rawHTML
	}
	if len(htmlTexts) > 0 {
		return strings.Join(htmlTexts, "\n\n"), "text/html", rawHTML
	}
	if len(otherTexts) > 0 {
		return strings.Join(otherTexts, "\n\n"), "text/plain", rawHTML
	}
	return "", "", rawHTML
}

func looksLikeHTMLBody(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.Contains(lower, "<html") ||
		strings.Contains(lower, "<body") ||
		strings.Contains(lower, "<div") ||
		strings.Contains(lower, "<table") ||
		strings.Contains(lower, "<p>") ||
		strings.Contains(lower, "<br") ||
		strings.Contains(lower, "<style")
}

func extractLongHeaderField(longHeader, field string) string {
	if longHeader == "" {
		return ""
	}
	prefix := strings.ToLower(field) + ":"
	lines := strings.Split(strings.ReplaceAll(longHeader, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if !strings.HasPrefix(strings.ToLower(line), prefix) {
			continue
		}
		val := strings.TrimSpace(line[len(prefix):])
		for j := i + 1; j < len(lines); j++ {
			if strings.HasPrefix(lines[j], " ") || strings.HasPrefix(lines[j], "\t") {
				val += " " + strings.TrimSpace(lines[j])
			} else {
				break
			}
		}
		return strings.TrimSpace(val)
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
