package sms

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestQRChallengeUsesOnlyOfficialURLAndRandomIdentifiers(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		session, device, link, err := NewQRChallenge()
		u, _ := url.Parse(link)
		if err != nil || !qrSessionRE.MatchString(session) || !qrDeviceRE.MatchString(device) || seen[session] || seen[device] {
			t.Fatal("invalid challenge identity")
		}
		seen[session], seen[device] = true, true
		if u.Scheme != "https" || u.Host != "yun.139.com" || u.Path != "/w/" || !strings.HasPrefix(u.Fragment, "/qrcLogin?") {
			t.Fatal("unexpected official destination")
		}
		q, _ := url.ParseQuery(strings.TrimPrefix(u.Fragment, "/qrcLogin?"))
		if q.Get("sID") != session || q.Get("dID") != device || q.Get("cType") != "9" {
			t.Fatal("challenge binding mismatch")
		}
	}
}

func TestQRProtocolStatesAndCredentialExtraction(t *testing.T) {
	for _, tc := range []struct{ code, state string }{
		{"200059541", "waiting"}, {"200059548", "scanned"}, {"200059542", "expired"}, {"200059549", "cancelled"},
		{"200059543", "failed"}, {"200059545", "failed"}, {"200059546", "failed"}, {"200059547", "failed"}, {"0", "confirmed"},
	} {
		t.Run(tc.state+tc.code, func(t *testing.T) {
			c := officialFixture(t, func(r *http.Request, b []byte) string {
				p := jsonFixture(t, b, webEnvelopeKey)
				if r.URL.Path != "/user/thirdlogin" || p["pintype"] != float64(21) || p["dycpwd"] != "Abcd1234EFgh5678" || p["msisdn"] != "" || !strings.Contains(r.Header.Get("x-deviceinfo"), strings.Repeat("a", 32)) {
					t.Fatal("incorrect QR protocol")
				}
				if _, present := p["verType"]; present {
					t.Fatal("SMS-only field in QR request")
				}
				if tc.state == "confirmed" {
					return `{"success":true,"code":"0","data":{"account":"13800138000","token":"fixture-token"}}`
				}
				b, _ = json.Marshal(map[string]any{"success": false, "code": tc.code})
				return string(b)
			})
			result, err := c.PollQR(context.Background(), "Abcd1234EFgh5678", strings.Repeat("a", 32))
			if err != nil || result.Status != tc.state {
				t.Fatalf("state=%v error=%v", result, err)
			}
			if tc.state == "confirmed" && (result.Phone != "13800138000" || !strings.HasPrefix(result.Authorization, "Basic ")) {
				t.Fatal("credentials not extracted")
			}
			if tc.state != "confirmed" && (result.Phone != "" || result.Authorization != "") {
				t.Fatal("waiting response exposed credentials")
			}
		})
	}
}

func TestQRFailsClosedOnRiskInvalidIdentityAndMalformedSuccess(t *testing.T) {
	for _, body := range []string{
		`{"success":false,"code":"200059541","statusCode":429999006}`,
		`{"success":false,"code":"200059554","data":{"captchaType":2}}`,
		`{"success":false,"code":"unknown","message":"fixture-secret"}`,
		`{"success":true,"code":"0","data":{"account":"13800138000"}}`,
		`{"success":true,"code":"0","data":{"account":"invalid","token":"fixture-secret"}}`,
		`{"success":true,"code":"0","data":{"account":"13800138000","token":"fixture-secret","result":{"resultCode":"denied"}}}`,
	} {
		c := officialFixture(t, func(*http.Request, []byte) string { return body })
		result, err := c.PollQR(t.Context(), "Abcd1234EFgh5678", strings.Repeat("a", 32))
		if err == nil || result != nil || strings.Contains(SafeError(err), "fixture-secret") {
			t.Fatal("unsafe QR response accepted")
		}
	}
	c := officialFixture(t, func(*http.Request, []byte) string { t.Fatal("network for invalid session"); return "" })
	if _, err := c.PollQR(t.Context(), "bad", "bad"); err == nil {
		t.Fatal("invalid session accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.PollQR(ctx, "Abcd1234EFgh5678", strings.Repeat("a", 32)); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
}

func TestSMSRiskMessagesAreSpecificAndSanitized(t *testing.T) {
	for _, tc := range []struct {
		body string
		want error
	}{
		{`{"success":false,"code":"200059554","data":{"captchaType":2}}`, ErrOfficialCaptcha},
		{`{"success":false,"code":"200059554","data":{"captchaType":3}}`, ErrOfficialCaptcha},
		{`{"statusCode":429999006}`, ErrOfficialIP},
		{`{"statusCode":429999001}`, ErrOfficialRate},
		{`{"code":"unrecognized","message":"fixture-secret"}`, ErrOfficialRejected},
	} {
		var r officialResponse
		_ = json.Unmarshal([]byte(tc.body), &r)
		if err := r.check(); !errors.Is(err, tc.want) || SafeError(err) != tc.want.Error() {
			t.Fatalf("wrong classification: %v", err)
		}
	}
}
