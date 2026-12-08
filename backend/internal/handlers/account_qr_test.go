package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"caiyun/internal/core/sms"
	"caiyun/internal/models"
	"caiyun/internal/services"
	"github.com/gin-gonic/gin"
)

type qrTestUpstream struct {
	result *sms.QRResult
	err    error
	calls  int
	hook   func()
}

func (f *qrTestUpstream) PollQR(context.Context, string, string) (*sms.QRResult, error) {
	f.calls++
	if f.hook != nil {
		f.hook()
	}
	return f.result, f.err
}
func qrRequest(h *AccountHandler, user uint, method, path, body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if user != 0 {
			c.Set("user_id", user)
		}
	})
	r.GET("/capabilities", h.QRCapabilities)
	r.POST("/qr", h.CreateQRLogin)
	r.POST("/qr/:session_id/poll", h.PollQRLogin)
	r.POST("/qr/:session_id/cancel", h.CancelQRLogin)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}
func qrHandler(t *testing.T) (*AccountHandler, *qrTestUpstream, *smsTestRepo) {
	h, _, repo := smsTestHandler(t)
	t.Setenv("CAIYUN_OFFICIAL_QR_ENABLED", "true")
	up := &qrTestUpstream{result: &sms.QRResult{Status: "waiting"}}
	h.officialQR = up
	return h, up, repo
}
func createQR(t *testing.T, h *AccountHandler, body string) string {
	t.Helper()
	if body == "" {
		body = `{"phone":"13800138000","remark":"fixture"}`
	}
	w := qrRequest(h, 1, "POST", "/qr", body)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var v struct {
		Data struct {
			ID    string `json:"session_id"`
			Image string `json:"image"`
		}
	}
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || !smsTaskRe.MatchString(v.Data.ID) || !strings.HasPrefix(v.Data.Image, "data:image/png;base64,") {
		t.Fatal("invalid QR response")
	}
	png, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v.Data.Image, "data:image/png;base64,"))
	if err != nil || !strings.HasPrefix(string(png), "\x89PNG") {
		t.Fatal("QR must be local PNG")
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("QR response cacheable")
	}
	return v.Data.ID
}
func pollQR(h *AccountHandler, user uint, id string) *httptest.ResponseRecorder {
	return qrRequest(h, user, "POST", "/qr/"+id+"/poll", "{}")
}
func readQR(t *testing.T, h *AccountHandler, id string) qrSession {
	t.Helper()
	var s qrSession
	if h.redisCache.Get(qrKey(1, id), &s) != nil {
		t.Fatal("session missing")
	}
	return s
}
func allowNextQR(t *testing.T, h *AccountHandler, id string) {
	s := readQR(t, h, id)
	s.LastPollAt = time.Time{}
	if h.storeQR(&s) != nil {
		t.Fatal("store failed")
	}
}
func confirmedQR() *sms.QRResult {
	return &sms.QRResult{Status: "confirmed", Phone: "13800138000", Authorization: "Basic cGM6MTM4MDAxMzgwMDA6Zml4dHVyZS10b2tlbg=="}
}

func TestQRSessionOwnershipWaitingThrottleSuccessAndReplay(t *testing.T) {
	h, up, repo := qrHandler(t)
	id := createQR(t, h, "")
	if pollQR(h, 2, id).Code != 404 || up.calls != 0 {
		t.Fatal("cross-user poll accepted")
	}
	if qrRequest(h, 2, "POST", "/qr/"+id+"/cancel", "{}").Code != 404 {
		t.Fatal("cross-user cancel accepted")
	}
	if pollQR(h, 1, id).Code != 200 || up.calls != 1 {
		t.Fatal("waiting poll failed")
	}
	if pollQR(h, 1, id).Code != 200 || up.calls != 1 {
		t.Fatal("poll throttle failed")
	}
	allowNextQR(t, h, id)
	up.result = &sms.QRResult{Status: "scanned"}
	if !strings.Contains(pollQR(h, 1, id).Body.String(), `"status":"scanned"`) {
		t.Fatal("scan state missing")
	}
	allowNextQR(t, h, id)
	up.result = confirmedQR()
	w := pollQR(h, 1, id)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"completed"`) || repo.account == nil || repo.account.UserID != 1 {
		t.Fatalf("save failed: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "fixture-token") || strings.Contains(w.Body.String(), "Basic") || strings.Contains(w.Body.String(), "13800138000") {
		t.Fatal("status leaked credential or phone")
	}
	s := readQR(t, h, id)
	if s.Ticket != "" || s.Device != "" || s.AccountID == 0 {
		t.Fatal("terminal session not cleaned")
	}
	calls := up.calls
	if pollQR(h, 1, id).Code != 200 || up.calls != calls {
		t.Fatal("successful login replayed")
	}
}

func TestQRPhoneMismatchAndAmbiguousFailureAreTerminal(t *testing.T) {
	for _, failure := range []string{"phone", "network", "database", "malformed", "expired-during-poll", "crash"} {
		t.Run(failure, func(t *testing.T) {
			h, up, repo := qrHandler(t)
			id := createQR(t, h, "")
			up.result = confirmedQR()
			switch failure {
			case "phone":
				up.result.Phone = "13900139000"
			case "network":
				up.err = errors.New("private upstream response fixture-secret")
			case "database":
				repo.err = errors.New("database fixture-secret")
			case "malformed":
				up.result = nil
			case "expired-during-poll":
				s := readQR(t, h, id)
				s.CreatedAt = time.Now().Add(-qrSessionTTL + 50*time.Millisecond)
				_ = h.storeQR(&s)
				up.hook = func() { time.Sleep(70 * time.Millisecond) }
			case "crash":
				s := readQR(t, h, id)
				s.State = "verifying"
				_ = h.storeQR(&s)
			}
			w := pollQR(h, 1, id)
			if strings.Contains(w.Body.String(), "fixture-secret") || strings.Contains(w.Body.String(), `"status":"completed"`) {
				t.Fatal("failure exposed or succeeded")
			}
			calls := up.calls
			_ = pollQR(h, 1, id)
			if up.calls != calls {
				t.Fatal("ambiguous login replayed")
			}
			if failure != "database" && repo.account != nil {
				t.Fatal("unexpected account saved")
			}
		})
	}
}

func TestQRCancelRefreshExpiryAndDisabled(t *testing.T) {
	h, up, _ := qrHandler(t)
	first := createQR(t, h, "")
	second := createQR(t, h, "")
	if !strings.Contains(pollQR(h, 1, first).Body.String(), `"status":"cancelled"`) || up.calls != 0 {
		t.Fatal("superseded QR polled")
	}
	if qrRequest(h, 1, "POST", "/qr/"+second+"/cancel", "{}").Code != 200 {
		t.Fatal("cancel failed")
	}
	_ = pollQR(h, 1, second)
	if up.calls != 0 {
		t.Fatal("cancelled QR polled")
	}
	id := createQR(t, h, "")
	s := readQR(t, h, id)
	s.CreatedAt = time.Now().Add(-qrSessionTTL)
	_ = h.redisCache.Set(qrKey(1, id), s, time.Minute)
	if pollQR(h, 1, id).Code != 404 || up.calls != 0 {
		t.Fatal("expired QR polled")
	}
	if qrRequest(h, 0, "POST", "/qr", `{"phone":"13800138000"}`).Code != 401 {
		t.Fatal("anonymous create allowed")
	}
	t.Setenv("CAIYUN_OFFICIAL_QR_ENABLED", "false")
	if qrRequest(h, 1, "POST", "/qr", `{"phone":"13800138000"}`).Code != 503 || up.calls != 0 {
		t.Fatal("disabled flow active")
	}
}

type qrSaveSpy struct {
	smsTestRepo
	beforeSave func()
	saveErr    error
}

func (r *qrSaveSpy) Create(account *models.Account) error {
	r.beforeSave()
	if r.saveErr != nil {
		return r.saveErr
	}
	return r.smsTestRepo.Create(account)
}

func TestQRLockAndConsumptionBeforeSave(t *testing.T) {
	h, up, _ := qrHandler(t)
	saved := false
	repo := &qrSaveSpy{}
	h.accountService = services.NewAccountService(repo, &smsTestUsers{}, nil, nil)
	id := createQR(t, h, "")
	repo.beforeSave = func() {
		saved = true
		s := readQR(t, h, id)
		if s.State != "consumed" || s.Ticket != "" || s.Device != "" {
			t.Error("credential save occurred before session consumption")
		}
	}
	up.result = confirmedQR()
	up.hook = func() {
		if pollQR(h, 1, id).Code != 429 {
			t.Error("concurrent poll allowed")
		}
		if qrRequest(h, 1, "POST", "/qr/"+id+"/cancel", "{}").Code != 429 {
			t.Error("cancel raced with poll")
		}
		if qrRequest(h, 1, "POST", "/qr", `{"phone":"13800138000"}`).Code != 429 {
			t.Error("create raced with poll")
		}
		if readQR(t, h, id).State != "verifying" {
			t.Error("attempt not persisted")
		}
	}
	if !strings.Contains(pollQR(h, 1, id).Body.String(), `"status":"completed"`) {
		t.Fatal("locked success failed")
	}
	if !saved {
		t.Fatal("repository save not reached")
	}
}

func TestQRDatabaseFailureAfterConsumptionAndCrashCancel(t *testing.T) {
	h, up, _ := qrHandler(t)
	repo := &qrSaveSpy{saveErr: errors.New("fixture-private-database-error")}
	h.accountService = services.NewAccountService(repo, &smsTestUsers{}, nil, nil)
	id := createQR(t, h, "")
	saved := false
	repo.beforeSave = func() {
		saved = true
		if readQR(t, h, id).State != "consumed" {
			t.Error("not consumed before failed save")
		}
	}
	up.result = confirmedQR()
	w := pollQR(h, 1, id)
	if !saved || !strings.Contains(w.Body.String(), "保存结果未确认") || strings.Contains(w.Body.String(), "fixture-private") {
		t.Fatal("save failure not handled safely")
	}
	_ = pollQR(h, 1, id)
	if up.calls != 1 {
		t.Fatal("failed save replayed official login")
	}
	id = createQR(t, h, "")
	s := readQR(t, h, id)
	finishQR(&s, "consumed", "正在保存账号")
	if h.storeQR(&s) != nil {
		t.Fatal("store failed")
	}
	w = qrRequest(h, 1, "POST", "/qr/"+id+"/cancel", "{}")
	if !strings.Contains(w.Body.String(), `"status":"failed"`) || !strings.Contains(w.Body.String(), "先检查账号列表") {
		t.Fatal("unknown save outcome reported as cancelled")
	}
}

type qrGuardRepo struct {
	smsTestRepo
	active bool
}

func (r *qrGuardRepo) HasActiveLoginForPhone(string, int64) (bool, error) { return r.active, nil }
func TestQRActiveCredentialProtectionAndBoundForce(t *testing.T) {
	h, up, _ := qrHandler(t)
	repo := &qrGuardRepo{active: true}
	h.accountService = services.NewAccountService(repo, &smsTestUsers{}, nil, nil)
	if qrRequest(h, 1, "POST", "/qr", `{"phone":"13800138000"}`).Code != 409 {
		t.Fatal("active login not protected")
	}
	id := createQR(t, h, `{"phone":"13800138000","force":true}`)
	if !readQR(t, h, id).Force {
		t.Fatal("force not bound")
	}
	up.result = confirmedQR()
	if !strings.Contains(pollQR(h, 1, id).Body.String(), `"status":"completed"`) {
		t.Fatal("explicit replacement failed")
	}
	repo.active = false
	id = createQR(t, h, "")
	repo.active = true
	calls := up.calls
	if !strings.Contains(pollQR(h, 1, id).Body.String(), `"status":"failed"`) || up.calls != calls {
		t.Fatal("active credential not rechecked before official poll")
	}
}

func TestQRCreateRateLimitAndRedisFailure(t *testing.T) {
	h, up, _ := qrHandler(t)
	for i := 0; i < 10; i++ {
		createQR(t, h, "")
	}
	if qrRequest(h, 1, "POST", "/qr", `{"phone":"13800138000"}`).Code != 429 {
		t.Fatal("creation not limited")
	}
	for _, phone := range []string{"bad", "1380013800", "+8613800138000"} {
		if qrRequest(h, 1, "POST", "/qr", fmt.Sprintf(`{"phone":%q}`, phone)).Code != 400 {
			t.Fatal("invalid phone accepted")
		}
	}
	id := readQRActive(t, h)
	_ = h.redisCache.Close()
	if pollQR(h, 1, id).Code == 200 || up.calls != 0 {
		t.Fatal("network called without Redis lease")
	}
}
func readQRActive(t *testing.T, h *AccountHandler) string {
	t.Helper()
	var id string
	if h.redisCache.Get(qrActiveKey(1), &id) != nil {
		t.Fatal("active missing")
	}
	return id
}
