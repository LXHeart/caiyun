package sms

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type officialTransport func(*http.Request) (*http.Response, error)

func (f officialTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func officialFixture(t *testing.T, fn func(*http.Request, []byte) string) *OfficialClient {
	t.Helper()
	c := NewOfficialClient()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	c.client.Transport = officialTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme == "https" && r.URL.Host == "yun.139.com" && r.URL.Path == "/orchestration/auth-rebuild/key/v1.0/getRsaPublicKey" {
			body, _ := json.Marshal(map[string]any{"success": true, "code": "0", "data": map[string]string{"publicKey": base64.StdEncoding.EncodeToString(der)}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header), Request: r}, nil
		}
		if r.URL.Scheme != "https" || r.URL.Host != "user-njs.yun.139.com" || r.URL.RawQuery != "" {
			t.Errorf("unexpected destination")
		}
		for _, key := range []string{"Authorization", "Cookie", "X-Api-Token"} {
			if r.Header.Get(key) != "" {
				t.Errorf("credential header %s forwarded", key)
			}
		}
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Fatal(e)
		}
		if r.URL.Path == "/user/thirdlogin" || (r.URL.Path == "/user/sms/getSmsCode" && !bytes.HasPrefix(b, []byte(`"`))) {
			wrapped, e := base64.StdEncoding.DecodeString(r.Header.Get("mcloud-skey"))
			if e != nil {
				t.Fatal("missing key envelope")
			}
			key, e := rsa.DecryptPKCS1v15(rand.Reader, private, wrapped)
			if e != nil || len(key) != 16 {
				t.Fatal("invalid RSA envelope")
			}
		}
		body := fn(r, b)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})
	return c
}
func jsonFixture(t *testing.T, b []byte, key string) map[string]any {
	t.Helper()
	if key == captchaEnvelopeKey {
		var quoted string
		if json.Unmarshal(b, &quoted) != nil {
			t.Fatal("captcha transport requires JSON-quoted ciphertext")
		}
		b = []byte(quoted)
	}
	if key != "" {
		var err error
		b, err = decryptEnvelope(b, []byte(key))
		if err != nil {
			t.Fatal(err)
		}
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		t.Fatal("invalid json")
	}
	return v
}

func TestWebSignMatchesIndependentNodeFixture(t *testing.T) {
	got := webSign([]byte(`{"msisdn":"13800138000","dycpwd":"123456","cpid":292}`), "2026-12-08 12:00:00", "0123456789abcdef")
	if got != "8EE48D9AEEC3D55304D7B39DD1159DAB" {
		t.Fatal("web signature mismatch")
	}
}
func TestOfficialSendAndManualPuzzleContract(t *testing.T) {
	t.Setenv("CAIYUN_SMS_API_BASE_URL", "https://untrusted.invalid")
	t.Setenv("CAIYUN_SMS_API_TOKEN", "fixture-secret")
	calls := 0
	c := officialFixture(t, func(r *http.Request, b []byte) string {
		calls++
		key := webEnvelopeKey
		if calls == 2 {
			key = captchaEnvelopeKey
		}
		v := jsonFixture(t, b, key)
		if r.URL.Path != "/user/sms/getSmsCode" || v["phoneNumber"] != "13800138000" || v["reqType"] != float64(3) || v["clientType"] != float64(670) {
			t.Fatal("invalid send contract")
		}
		if calls == 1 {
			return `{"success":false,"code":"200059554","data":{"captchaType":1}}`
		}
		offset, e := decryptEnvelope([]byte(v["puzzleVerfycode"].(string)), []byte(puzzleKey))
		if e != nil || string(offset) != "120" {
			t.Fatal("bad puzzle coordinate")
		}
		b, _ = encryptEnvelope([]byte(`{"success":true,"code":"0000","data":{}}`), []byte(captchaEnvelopeKey))
		return string(b)
	})
	var needed *CaptchaRequired
	if err := c.Send(context.Background(), "13800138000", nil); !errors.As(err, &needed) {
		t.Fatal(err)
	}
	x := 120
	if err := c.Send(context.Background(), "13800138000", &x); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
func TestOfficialVerifyRequiresSuccessAndMatchingAccount(t *testing.T) {
	for _, tc := range []struct {
		name, code, account, token string
		success                    bool
		want                       bool
	}{
		{"success", "0000", "13800138000", "fixture-token", true, true},
		{"wrong phone", "0000", "13900139000", "fixture-token", true, false},
		{"no token", "0000", "13800138000", "", true, false},
		{"not success", "0000", "13800138000", "fixture-token", false, false},
		{"bad code", "9441", "13800138000", "fixture-token", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := officialFixture(t, func(r *http.Request, b []byte) string {
				v := jsonFixture(t, b, webEnvelopeKey)
				if r.URL.Path != "/user/thirdlogin" || v["dycpwd"] != "123456" || v["msisdn"] != "13800138000" || v["pintype"] != float64(5) || v["extInfo"].(map[string]any)["ifOpenAccount"] != "0" {
					t.Fatal("login payload mismatch")
				}
				data, _ := json.Marshal(map[string]string{"account": tc.account, "token": tc.token})
				pad := 16 - len(data)%16
				data = append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
				block, _ := aes.NewCipher([]byte(loginResultKey))
				for i := 0; i < len(data); i += 16 {
					block.Encrypt(data[i:i+16], data[i:i+16])
				}
				res, _ := json.Marshal(map[string]any{"success": tc.success, "code": tc.code, "data": hex.EncodeToString(data)})
				enc, _ := encryptEnvelope(res, []byte(webEnvelopeKey))
				return string(enc)
			})
			result, err := c.Verify(context.Background(), "13800138000", "123456")
			if (err == nil) != tc.want {
				t.Fatal("unexpected verify result", err)
			}
			if tc.want {
				b, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(result, "Basic "))
				if e != nil || string(b) != "pc:13800138000:fixture-token" {
					t.Fatal("invalid account authorization")
				}
			}
		})
	}
}
func TestOfficialCaptchaOnlyReturnsInlinePNG(t *testing.T) {
	makeImage := func(w, h int) string {
		var b bytes.Buffer
		_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)))
		return base64.StdEncoding.EncodeToString(b.Bytes())
	}
	for _, bad := range []bool{false, true} {
		c := officialFixture(t, func(r *http.Request, b []byte) string {
			v := jsonFixture(t, b, "")
			if r.URL.Path != "/user/verfycode" || v["type"] != float64(2) {
				t.Fatal("bad challenge request")
			}
			var jpegImage bytes.Buffer
			_ = jpeg.Encode(&jpegImage, image.NewRGBA(image.Rect(0, 0, 200, 80)), nil)
			picture := base64.StdEncoding.EncodeToString(jpegImage.Bytes())
			if bad {
				picture = "https://untrusted.invalid/track"
			}
			res, _ := json.Marshal(map[string]any{"success": true, "code": "0000", "data": map[string]any{"picture": picture, "puzzle": makeImage(40, 80), "picWidth": "200", "picHeight": 80, "puzzleWidth": 40}})
			return string(res)
		})
		_, err := c.Captcha(context.Background(), "13800138000")
		if (err != nil) != bad {
			t.Fatal(err)
		}
	}
}
func TestOfficialNeverFollowsRedirectOrLeaksError(t *testing.T) {
	c := NewOfficialClient()
	calls := 0
	c.client.Transport = officialTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": []string{"https://untrusted.invalid/otp"}}, Body: io.NopCloser(strings.NewReader("fixture-secret")), Request: r}, nil
	})
	_, err := c.Verify(context.Background(), "13800138000", "123456")
	if err == nil || calls != 1 || strings.Contains(err.Error(), "fixture") {
		t.Fatal("redirect protection failed")
	}
	c.client.Transport = officialTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("https://example.invalid/?otp=fixture-secret")
	})
	_, err = c.Verify(context.Background(), "13800138000", "123456")
	if err == nil || strings.Contains(err.Error(), "fixture") {
		t.Fatal("error leak")
	}
	if strings.Contains(SafeError(errors.New("fixture-secret")), "fixture") {
		t.Fatal("unsafe message")
	}
}
func TestOfficialRejectsUnknownTLS(t *testing.T) {
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer server.Close()
	c := NewOfficialClient()
	transport := c.client.Transport.(*http.Transport)
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	t.Setenv("CAIYUN_SMS_INSECURE_SKIP_VERIFY", "true")
	if err := c.Send(context.Background(), "13800138000", nil); err == nil || calls != 0 {
		t.Fatal("untrusted TLS accepted")
	}
}
func TestOfficialFailureBoundaries(t *testing.T) {
	for _, body := range []string{`{"success":false,"code":"200059554","data":{"captchaType":2}}`, `{"success":true,"code":"0000","statusCode":429999006}`, `{"success":false,"code":"unrecognized","message":"fixture-secret"}`, strings.Repeat("X", maxSMSResponseBytes+1), `"invalid base64"`} {
		c := officialFixture(t, func(*http.Request, []byte) string { return body })
		err := c.Send(context.Background(), "13800138000", nil)
		if err == nil || strings.Contains(err.Error(), "fixture") {
			t.Fatal("untrusted response accepted")
		}
	}
}
func TestEnvelopeKnownAESVectorAndPadding(t *testing.T) {
	// NIST SP 800-38A CBC first block plus an independently encrypted PKCS#7 block.
	key, _ := hex.DecodeString("2b7e151628aed2a6abf7158809cf4f3c")
	iv, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	first, _ := hex.DecodeString("7649abac8119b246cee98e9b12e9197d")
	block, _ := aes.NewCipher(key)
	pad := bytes.Repeat([]byte{16}, 16)
	last := make([]byte, 16)
	cipher.NewCBCEncrypter(block, first).CryptBlocks(last, pad)
	all := append(append(iv, first...), last...)
	got, e := decryptEnvelope([]byte(base64.StdEncoding.EncodeToString(all)), key)
	if e != nil || hex.EncodeToString(got) != "6bc1bee22e409f96e93d7e117393172a" {
		t.Fatal("AES contract mismatch")
	}
	for _, bad := range [][]byte{nil, {0}, {17}, {2, 1, 2}} {
		if _, e := unpad(bad); e == nil {
			t.Fatal("bad padding accepted")
		}
	}
}
