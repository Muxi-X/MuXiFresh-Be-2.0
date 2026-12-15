package tool

import (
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
)

func CCNULogin(studentID string, password string) bool {
	return ccnuLoginWithBase(ccnuCASBaseURL, studentID, password)
}

// ccnuLoginWithBase 抽出实际请求逻辑供测试注入本地 CAS 服务地址。
func ccnuLoginWithBase(baseURL, studentID, password string) bool {
	jar, err := cookiejar.New(&cookiejar.Options{})
	if err != nil {
		return false
	}
	client := &http.Client{
		Jar:     jar,
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// 登录页 GET 允许跟随重定向；POST 登录成功会 302 到 service 并携带
			// ticket，保留 302 响应便于判定而不是自动跟到业务页。
			if len(via) > 0 && via[0].Method == http.MethodPost {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}

	loginPageURL := baseURL + ccnuCASLoginDir + "?" + url.Values{"service": {ccnuServiceURL}}.Encode()
	resp, err := client.Get(loginPageURL)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	htmlBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return false
	}
	if resp.StatusCode != http.StatusOK {
		return false
	}
	js, st, ok := parseCasLogin(string(htmlBody))
	if !ok {
		return false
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
	req, err := http.NewRequest(http.MethodPost, postURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", baseURL)
	req.Header.Set("Referer", loginPageURL)

	resp, err = client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	// 丢弃响应体避免连接泄漏，同时保留状态码与 Location 做判定。
	_, _ = io.Copy(io.Discard, resp.Body)
	return isCasLoginSuccess(resp, postURL)
}

// isCasLoginSuccess 通过 302 跳转目标是否携带 service 票据判定登录成功，
// 避免失败页仅带 cookie 时被误判。
func isCasLoginSuccess(resp *http.Response, requestURL string) bool {
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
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
	if target.Hostname() != "one.ccnu.edu.cn" {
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
