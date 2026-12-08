package http

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// SameOriginRedirect prevents forwarding custom tokens, Referer/query data or
// replayable request bodies to a different host, port or scheme. In particular,
// net/http's built-in Authorization handling does not protect custom JWT headers.
func SameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	if len(via) == 0 {
		return http.ErrUseLastResponse
	}
	first := via[0].URL
	if req.URL.User != nil || req.URL.Scheme != first.Scheme || !strings.EqualFold(req.URL.Host, first.Host) {
		return http.ErrUseLastResponse
	}
	return nil
}

// These are the exact service hosts called by the cloud/mail integrations.
// Never use a substring match or attach account Basic auth to arbitrary URLs.
func accountCredentialURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "m.mcloud.139.com", "mrp.mcloud.139.com", "gp.mcloud.139.com",
		"caiyun.feixin.10086.cn", "aas.caiyun.feixin.10086.cn",
		"yun.139.com", "ai.yun.139.com", "orches.yun.139.com", "middle.yun.139.com",
		"user-njs.yun.139.com", "personal-kd-njs.yun.139.com", "group.yun.139.com",
		"frontend.mcloud.139.com", "note.mcloud.139.com", "mnote.caiyun.feixin.10086.cn",
		"mail.10086.cn", "smsrebuild1.mail.10086.cn", "happy.mail.10086.cn",
		"appmail.mail.10086.cn", "datacenter.mail.10086.cn", "h.139.com",
		"cpactiv.buy.139.com", "cloud.139.com", "ad.mcloud.139.com":
		return true
	}
	return false
}
