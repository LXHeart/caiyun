package http

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAccountCredentialsDoNotEscapeTrustedHosts(t *testing.T) {
	c := NewClient()
	c.SetAuth("fixture-basic")
	c.SetJWTToken("fixture-jwt")
	for _, target := range []string{
		"https://untrusted.example/collect",
		"https://m.mcloud.139.com.attacker.example/collect",
		"https://prefix-m.mcloud.139.com/collect",
		"http://m.mcloud.139.com/collect",
	} {
		for _, extra := range []map[string]string{nil, {"authorization": "Basic fixture", "jwtToken": "fixture", "Cookie": "session=fixture"}} {
			headers := c.buildHeaders(target, extra)
			if headers["Authorization"] != "" || headers["Jwttoken"] != "" || headers["Cookie"] != "" {
				t.Errorf("account credentials attached to %s", target)
			}
		}
	}
}

func TestAccountRedirectDoesNotForwardJWTOrReplayBody(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, target := range []string{"https://other.example/collect", "http://m.mcloud.139.com/collect", "https://m.mcloud.139.com:8443/collect"} {
			forwarded := 0
			c := NewClient(WithTransport(cookieIsolationTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != "https://m.mcloud.139.com/start" {
					forwarded++
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Location": {target}}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
			})))
			c.SetAuth("fixture-basic")
			c.SetJWTToken("fixture-jwt")
			resp, err := c.Post("https://m.mcloud.139.com/start", nil, `{"token":"fixture-body"}`)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if forwarded != 0 || resp.StatusCode != status {
				t.Errorf("redirect %d to %s escaped: calls=%d", status, target, forwarded)
			}
		}
	}
}
