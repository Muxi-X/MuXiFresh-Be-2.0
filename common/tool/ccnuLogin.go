package tool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/anaskhan96/soup"
)

const (
	ccnuCASBaseURL  = "https://account.ccnu.edu.cn"
	ccnuServiceURL  = "https://one.ccnu.edu.cn/cas/login_portal"
	ccnuCASLoginDir = "/cas/login"

	ccnuLoginTimeout  = 5 * time.Second
	ccnuMaxBodyBytes  = 1 << 20
	ccnuMaxRedirects  = 10
	ccnuServiceHost   = "one.ccnu.edu.cn"
	ccnuServicePath   = "/cas/login_portal"
	ccnuServiceScheme = "https"
)

// CCNULogin 校验 CCNU 一站式账号密码。返回 (false, nil) 表示密码错误或被 CAS 拒绝，
// 返回非 nil error 表示网络、协议或上游服务异常，调用方不应把它误判为密码错误。
func CCNULogin(ctx context.Context, studentID string, password string) (bool, error) {
	return ccnuLoginWithBase(ctx, ccnuCASBaseURL, studentID, password)
}

// ccnuLoginWithBase 抽出实际请求逻辑供测试注入本地 CAS 服务地址。
func ccnuLoginWithBase(ctx context.Context, baseURL, studentID, password string) (bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, ccnuLoginTimeout)
	defer cancel()

	jar, err := cookiejar.New(&cookiejar.Options{})
	if err != nil {
		return false, fmt.Errorf("create cas cookie jar: %w", err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= ccnuMaxRedirects {
				return errors.New("too many CAS redirects")
			}
			// 登录页 GET 允许跟随重定向；POST 登录成功会 302 到 service 并携带
			// ticket，保留 302 响应便于判定而不是自动跟到业务页。
			if len(via) > 0 && via[0].Method == http.MethodPost {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}

	loginPageURL := baseURL + ccnuCASLoginDir + "?" + url.Values{"service": {ccnuServiceURL}}.Encode()
	getReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, loginPageURL, nil)
	if err != nil {
		return false, fmt.Errorf("build cas login page request: %w", err)
	}
	resp, err := client.Do(getReq)
	if err != nil {
		return false, fmt.Errorf("fetch cas login page: %w", err)
	}
	defer resp.Body.Close()
	htmlBody, err := readLimited(resp.Body, ccnuMaxBodyBytes)
	if err != nil {
		return false, fmt.Errorf("read cas login page: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("unexpected cas login page status %d", resp.StatusCode)
	}
	js, st, ok := parseCasLogin(string(htmlBody))
	if !ok {
		return false, errors.New("parse cas login page failed")
	}

	postURL := baseURL + ccnuCASLoginDir + ";jsessionid=" + url.PathEscape(js) +
		"?" + url.Values{"service": {ccnuServiceURL}}.Encode()
	form := url.Values{
		"username":  {studentID},
		"password":  {password},
		"lt":        {st},
		"execution": {"e1s1"},
		"_eventId":  {"submit"},
		"submit":    {"登录"},
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, postURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false, fmt.Errorf("build cas login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", baseURL)
	req.Header.Set("Referer", loginPageURL)

	resp, err = client.Do(req)
	if err != nil {
		return false, fmt.Errorf("submit cas login: %w", err)
	}
	defer resp.Body.Close()
	// 丢弃响应体避免连接泄漏，同时保留状态码与 Location 做判定；响应体截断
	// 属于网络异常，必须返回 error 而不是误报密码错误。
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, ccnuMaxBodyBytes)); err != nil {
		return false, fmt.Errorf("drain cas login response: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect:
		return isCasLoginSuccess(resp, postURL), nil
	case http.StatusOK:
		// CAS 登录失败页通常返回 200 且不跳转服务端票据。
		return false, nil
	default:
		return false, fmt.Errorf("unexpected cas login status %d", resp.StatusCode)
	}
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response body exceeds limit")
	}
	return data, nil
}

// isCasLoginSuccess 通过跳转目标是否严格指向服务端 HTTPS 登录回调并携带 ticket 判定成功，
// 避免失败页仅带 cookie 或伪造跳转目标时被误判。
func isCasLoginSuccess(resp *http.Response, requestURL string) bool {
	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusTemporaryRedirect {
		return false
	}
	location := resp.Header.Get("Location")
	if location == "" {
		return false
	}
	base, err := url.Parse(requestURL)
	if err != nil {
		return false
	}
	target, err := url.Parse(location)
	if err != nil {
		return false
	}
	target = base.ResolveReference(target)
	if target.Scheme != ccnuServiceScheme ||
		target.Hostname() != ccnuServiceHost ||
		(target.Port() != "" && target.Port() != "443") ||
		target.Path != ccnuServicePath {
		return false
	}
	return target.Query().Get("ticket") != ""
}

// jsessionidPattern 从 script src 中提取 jsessionid 值：大小写不敏感，
// 要求参数名位于行首或 ; ? & 之后，值遇分隔符截断。
var jsessionidPattern = regexp.MustCompile(`(?i)(?:^|[;?&])jsessionid=([^;?&#]*)`)

// parseCasLogin 从 CCNU CAS 登录页解析 jsessionid（js）与 lt 参数（st）。
// 页面结构不匹配或 HTML 缺失时返回 ok=false，避免对 soup 结果越界访问。
func parseCasLogin(html string) (js, st string, ok bool) {
	doc := soup.HTMLParse(html)
	casBody := doc.Find("body", "id", "cas")
	if casBody.Pointer == nil {
		return "", "", false
	}
	for _, sc := range casBody.FindAll("script") {
		if m := jsessionidPattern.FindStringSubmatch(sc.Attrs()["src"]); m != nil {
			js = m[1]
			break
		}
	}
	if js == "" {
		return "", "", false
	}
	logo := doc.Find("div", "class", "logo")
	if logo.Pointer == nil {
		return "", "", false
	}
	for _, in := range logo.FindAll("input") {
		attrs := in.Attrs()
		if attrs["name"] == "lt" && attrs["value"] != "" {
			return js, attrs["value"], true
		}
	}
	return "", "", false
}
