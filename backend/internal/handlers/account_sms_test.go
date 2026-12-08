package handlers

import (
	"caiyun/internal/cache"
	"caiyun/internal/core/sms"
	"caiyun/internal/models"
	"caiyun/internal/services"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"io"
	"net"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func smsTestRedis(t *testing.T) *cache.RedisCache {
	t.Helper()
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("isolated Redis integration needs redis-server")
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	cmd := exec.Command(binary, "--bind", "127.0.0.1", "--port", strconv.Itoa(port), "--save", "", "--appendonly", "no", "--dir", t.TempDir())
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if cmd.Start() != nil {
		t.Fatal("could not start isolated Redis")
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var rc *cache.RedisCache
	for i := 0; i < 40; i++ {
		rc, err = cache.NewRedisClient(fmt.Sprintf("127.0.0.1:%d", port), "", 0)
		if err == nil {
			t.Cleanup(func() { rc.Close() })
			return rc
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("isolated Redis unavailable")
	return nil
}

type smsTestUpstream struct {
	sendErr, verifyErr error
	sends, verifies    int
	hook               func()
}

func (f *smsTestUpstream) Send(context.Context, string, *int) error { f.sends++; return f.sendErr }
func (f *smsTestUpstream) Captcha(context.Context, string) (*sms.Challenge, error) {
	return &sms.Challenge{Width: 200, Height: 80, PuzzleWidth: 40, Picture: "fixture", Puzzle: "fixture"}, nil
}
func (f *smsTestUpstream) Verify(context.Context, string, string) (string, error) {
	f.verifies++
	if f.hook != nil {
		f.hook()
	}
	return "Basic cGM6MTM4MDAxMzgwMDA6Zml4dHVyZS10b2tlbg==", f.verifyErr
}

func smsTestRequest(h *AccountHandler, user uint, method, path, body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if user != 0 {
			c.Set("user_id", user)
		}
	})
	r.POST("/send", h.SendSmsCode)
	r.POST("/verify", h.SmsLogin)
	r.GET("/status/:task_id", h.GetSmsStatus)
	r.GET("/capabilities", h.SmsCapabilities)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}
func smsTestHandler(t *testing.T) (*AccountHandler, *smsTestUpstream, *smsTestRepo) {
	t.Helper()
	t.Setenv("CAIYUN_OFFICIAL_SMS_ENABLED", "true")
	rc := smsTestRedis(t)
	repo := &smsTestRepo{}
	service := services.NewAccountService(repo, &smsTestUsers{}, nil, nil)
	h := NewAccountHandler(service, nil, rc)
	t.Cleanup(h.Close)
	up := &smsTestUpstream{}
	h.officialSMS = up
	return h, up, repo
}
func smsTestSend(t *testing.T, h *AccountHandler) string {
	t.Helper()
	w := smsTestRequest(h, 1, "POST", "/send", `{"phone":"13800138000"}`)
	if w.Code != 200 {
		t.Fatalf("send failed %s", w.Body.String())
	}
	var envelope struct {
		Data struct {
			TaskID string `json:"task_id"`
		}
	}
	if json.Unmarshal(w.Body.Bytes(), &envelope) != nil || envelope.Data.TaskID == "" {
		t.Fatal("missing task")
	}
	return envelope.Data.TaskID
}
func smsVerifyBody(task string) string {
	return fmt.Sprintf(`{"phone":"13800138000","sms_code":"123456","task_id":%q}`, task)
}

func TestDirectSMSSessionPrivacyAndReplay(t *testing.T) {
	h, up, repo := smsTestHandler(t)
	task := smsTestSend(t, h)
	if w := smsTestRequest(h, 2, "POST", "/verify", smsVerifyBody(task)); w.Code == 200 || up.verifies != 0 {
		t.Fatal("cross-user OTP accepted")
	}
	if w := smsTestRequest(h, 1, "POST", "/verify", strings.Replace(smsVerifyBody(task), "13800138000", "13900139000", 1)); w.Code == 200 || up.verifies != 0 {
		t.Fatal("cross-phone OTP accepted")
	}
	if w := smsTestRequest(h, 2, "GET", "/status/"+task, ""); w.Code != 404 {
		t.Fatal("cross-user status exposed")
	}
	if w := smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task)); w.Code != 200 || up.verifies != 1 || repo.account == nil {
		t.Fatalf("save failed %d", w.Code)
	} else if strings.Contains(w.Body.String(), "fixture-token") || strings.Contains(w.Body.String(), "cGM6") {
		t.Fatal("credential exposed")
	}
	if w := smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task)); w.Code == 200 || up.verifies != 1 {
		t.Fatal("OTP replay")
	}
}
func TestDirectSMSExpiryAndRetryBudget(t *testing.T) {
	h, up, _ := smsTestHandler(t)
	task := smsTestSend(t, h)
	up.verifyErr = sms.ErrOfficialCode
	for i := 0; i < 6; i++ {
		smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task))
	}
	if up.verifies != 5 {
		t.Fatal("OTP attempt budget", up.verifies)
	}
	s := &smsSession{UserID: 1, TaskID: task, Phone: "13800138000", State: "completed", CreatedAt: time.Now().Add(-6 * time.Minute)}
	if h.redisCache.Set(smsSessionKey(1, task), s, time.Minute) != nil {
		t.Fatal("store failed")
	}
	if w := smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task)); w.Code == 200 || up.verifies != 5 {
		t.Fatal("expired OTP accepted")
	}
}
func TestDirectSMSManualCaptchaAndRateLimit(t *testing.T) {
	h, up, _ := smsTestHandler(t)
	up.sendErr = &sms.CaptchaRequired{}
	task := smsTestSend(t, h)
	if w := smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task)); w.Code == 200 || up.verifies != 0 {
		t.Fatal("captcha state accepted as sent")
	}
	if w := smsTestRequest(h, 2, "POST", "/send", `{"phone":"13800138000"}`); w.Code != 429 || up.sends != 1 {
		t.Fatal("cross-user phone rate limit bypassed")
	}
	if w := smsTestRequest(h, 1, "POST", "/send", fmt.Sprintf(`{"phone":"13800138000","task_id":%q,"offset":999}`, task)); w.Code == 200 || up.sends != 1 {
		t.Fatal("invalid offset accepted")
	}
	up.sendErr = nil
	if w := smsTestRequest(h, 1, "POST", "/send", fmt.Sprintf(`{"phone":"13800138000","task_id":%q,"offset":100}`, task)); w.Code != 200 || up.sends != 2 {
		t.Fatalf("manual captcha failed %d", w.Code)
	}
	if w := smsTestRequest(h, 1, "POST", "/send", fmt.Sprintf(`{"phone":"13800138000","task_id":%q,"offset":100}`, task)); w.Code == 200 || up.sends != 2 {
		t.Fatal("replayed captcha sent another SMS")
	}
}
func TestDirectSMSAmbiguousLoginFailsClosed(t *testing.T) {
	h, up, repo := smsTestHandler(t)
	task := smsTestSend(t, h)
	up.verifyErr = errors.New("secret-response-fixture")
	for i := 0; i < 2; i++ {
		w := smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task))
		if w.Code == 200 || strings.Contains(w.Body.String(), "secret-response-fixture") {
			t.Fatal("unsafe error")
		}
	}
	if up.verifies != 1 || repo.account != nil {
		t.Fatal("uncertain upstream call replayed")
	}
}
func TestDirectSMSConsumedBeforeDatabaseWrite(t *testing.T) {
	h, up, repo := smsTestHandler(t)
	task := smsTestSend(t, h)
	repo.err = errors.New("db fixture")
	up.hook = func() {
		w := smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task))
		if w.Code != 429 {
			t.Error("concurrent login not locked")
		}
	}
	smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task))
	smsTestRequest(h, 1, "POST", "/verify", smsVerifyBody(task))
	if up.verifies != 1 {
		t.Fatal("credential replayed after DB failure")
	}
}
func TestDirectSMSCapabilityAndDisabledRoutes(t *testing.T) {
	h, up, _ := smsTestHandler(t)
	t.Setenv("CAIYUN_OFFICIAL_SMS_ENABLED", "false")
	if w := smsTestRequest(h, 0, "GET", "/capabilities", ""); w.Code != 401 {
		t.Fatal("anonymous capability")
	}
	if w := smsTestRequest(h, 1, "GET", "/capabilities", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatal("capability mismatch")
	}
	if w := smsTestRequest(h, 1, "POST", "/send", `{"phone":"13800138000"}`); w.Code != 503 || up.sends != 0 {
		t.Fatal("disabled sends network")
	}
}

type smsTestRepo struct {
	account *models.Account
	err     error
}

func (s *smsTestRepo) Create(account *models.Account) error {
	account.ID = 7
	s.account = account
	return s.err
}
func (s *smsTestRepo) FindByID(id uint) (*models.Account, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.account != nil {
		clone := *s.account
		if clone.ID == 0 {
			clone.ID = id
		}
		return &clone, nil
	}
	return nil, errors.New("should not be called")
}
func (s *smsTestRepo) Update(account *models.Account) error { return nil }
func (s *smsTestRepo) Delete(id uint) error                 { return nil }
func (s *smsTestRepo) ListByUserID(userID uint, offset, limit int, phone string) ([]*models.Account, int64, error) {
	return nil, 0, nil
}
func (s *smsTestRepo) FindActiveAccounts() ([]*models.Account, error) { return nil, nil }
func (s *smsTestRepo) FindActiveAccountsPaged(offset, limit int) ([]*models.Account, error) {
	return nil, nil
}
func (s *smsTestRepo) FindActiveAccountsAfterID(lastID uint, limit int) ([]*models.Account, error) {
	return nil, nil
}
func (s *smsTestRepo) FindActiveAccountsByUserID(userID uint) ([]*models.Account, error) {
	return nil, nil
}
func (s *smsTestRepo) UpdateCloudCount(id uint, cloudCount int) error      { return nil }
func (s *smsTestRepo) GetTotalCloudCountByUserID(userID uint) (int, error) { return 0, nil }
func (s *smsTestRepo) ExistsByPhoneAndUserID(phone string, userID uint) (bool, error) {
	return false, nil
}
func (s *smsTestRepo) FindByPhoneAndUserID(phone string, userID uint) (*models.Account, error) {
	return nil, nil
}
func (s *smsTestRepo) SetActiveStatus(id uint, isActive bool) error { return nil }
func (s *smsTestRepo) UpdateAuthorizationFields(id uint, authValue, token, jwtToken, platform string, expireAt int64) error {
	return nil
}

type smsTestUsers struct{}

func (s *smsTestUsers) FindByID(id uint) (*models.User, error) {
	return &models.User{ID: id}, nil
}
