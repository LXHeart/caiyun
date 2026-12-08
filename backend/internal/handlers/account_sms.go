package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"caiyun/internal/core/sms"
	"caiyun/internal/dto"
	"caiyun/internal/models"
	"caiyun/internal/services"
	apiresponse "caiyun/pkg/response"
	"github.com/gin-gonic/gin"
)

var smsTaskRe = regexp.MustCompile(`^[a-f0-9]{32}$`)
var smsOTPRe = regexp.MustCompile(`^[0-9]{6}$`)

func (h *AccountHandler) SmsCapabilities(c *gin.Context) {
	if _, ok := getUserID(c); !ok {
		return
	}
	enabled := sms.OfficialEnabled() && h.redisCache != nil
	c.Header("Cache-Control", "no-store")
	apiresponse.Success(c, gin.H{"enabled": enabled, "provider": "china_mobile_direct", "manual_captcha": true, "message": "手机号和验证码仅由本服务器提交至移动云盘官方接口；不支持的风控请使用官方客户端"})
}

func (h *AccountHandler) smsReady(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	if !sms.OfficialEnabled() || h.redisCache == nil {
		respondError(c, http.StatusServiceUnavailable, "官方直连短信登录暂不可用")
		return false
	}
	return true
}

func smsRandomID() (string, error) {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}
func smsPhoneKey(phone string) string {
	sum := sha256.Sum256([]byte(phone))
	return hex.EncodeToString(sum[:])
}
func smsActiveKey(phone string) string { return "sms_direct_active:" + smsPhoneKey(phone) }

// The phone lease prevents overlapping official challenges, even across users.
// No OTP, token or upstream response is ever persisted in a session.
func (h *AccountHandler) smsLock(phone string) (func(), error) {
	token, err := smsRandomID()
	if err != nil {
		return nil, err
	}
	key := "sms_direct_lock:" + smsPhoneKey(phone)
	ok, err := h.redisCache.SetNX(key, token, 90*time.Second)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("busy")
	}
	return func() { _, _ = h.redisCache.DelIfValue(key, token) }, nil
}

func (h *AccountHandler) smsStore(session *smsSession) error {
	ttl := time.Until(session.CreatedAt.Add(smsSessionTTL))
	if ttl <= 0 {
		return errors.New("expired")
	}
	return h.redisCache.Set(smsSessionKey(session.UserID, session.TaskID), session, ttl)
}

func (h *AccountHandler) directSession(user uint, task, phone string) (*smsSession, error) {
	if !smsTaskRe.MatchString(task) {
		return nil, errors.New("invalid")
	}
	s, err := h.loadSMSSession(user, task)
	if err != nil {
		return nil, err
	}
	if (phone != "" && s.Phone != phone) || !time.Now().Before(s.CreatedAt.Add(smsSessionTTL)) || s.State == "consumed" || s.State == "failed" || s.State == "verifying" {
		return nil, errors.New("invalid")
	}
	var active string
	if h.redisCache.Get(smsActiveKey(s.Phone), &active) != nil || active != task {
		return nil, errors.New("superseded")
	}
	return s, nil
}

func (h *AccountHandler) smsSendLimit(user uint, phone string) bool {
	for _, l := range []struct {
		key    string
		n      int
		window time.Duration
	}{
		{"sms_direct_phone:" + smsPhoneKey(phone), 1, time.Minute},
		{fmt.Sprintf("sms_direct_user:%d", user), 5, 10 * time.Minute},
		{"sms_direct_daily:" + smsPhoneKey(phone), 10, 24 * time.Hour},
	} {
		ok, _, _, err := h.redisCache.RateLimitCheck(l.key, l.n, l.window)
		if err != nil || !ok {
			return false
		}
	}
	return true
}

func (h *AccountHandler) SendSmsCode(c *gin.Context) {
	user, ok := getUserID(c)
	if !ok || !h.smsReady(c) {
		return
	}
	var req SendSmsCodeRequest
	if c.ShouldBindJSON(&req) != nil {
		respondError(c, 400, "请输入手机号")
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if !phoneRe.MatchString(req.Phone) {
		respondError(c, 400, "手机号格式不正确")
		return
	}
	if req.Offset != nil && req.TaskID == "" {
		respondError(c, 400, "请先获取滑块会话")
		return
	}
	if err := h.accountService.CheckSMSLoginAllowedContext(c.Request.Context(), user, req.Phone, req.Force); err != nil {
		respondAccountWriteError(c, err)
		return
	}
	unlock, err := h.smsLock(req.Phone)
	if err != nil {
		respondError(c, 429, "短信会话正忙或存储不可用，请稍后重试")
		return
	}
	defer unlock()
	var session *smsSession
	if req.TaskID != "" {
		session, err = h.directSession(user, req.TaskID, req.Phone)
		if err != nil || session.State != "captcha" || session.Force != req.Force || req.Offset == nil || *req.Offset < 0 || *req.Offset > session.MaxOffset || session.CaptchaAttempts >= 5 {
			respondError(c, 400, "滑块会话无效或已过期，请重新获取验证码")
			return
		}
		session.CaptchaAttempts++
	} else {
		if !h.smsSendLimit(user, req.Phone) {
			respondError(c, 429, "发送过于频繁，请至少等待一分钟；每用户十分钟最多五次")
			return
		}
		task, e := smsRandomID()
		if e != nil {
			respondError(c, 503, "短信会话创建失败")
			return
		}
		session = &smsSession{UserID: user, TaskID: task, Phone: req.Phone, Force: req.Force, CreatedAt: time.Now(), State: "pending"}
		if h.redisCache.Set(smsActiveKey(req.Phone), task, smsSessionTTL) != nil {
			respondError(c, 503, "短信会话存储不可用")
			return
		}
	}
	// Persist the attempt before the side effect; a disconnect is not retried.
	session.State = "pending"
	if h.smsStore(session) != nil {
		respondError(c, 503, "短信会话存储不可用")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	err = h.officialSMS.Send(ctx, req.Phone, req.Offset)
	var challenge *sms.Challenge
	var needed *sms.CaptchaRequired
	if errors.As(err, &needed) && session.CaptchaAttempts < 5 {
		challenge, err = h.officialSMS.Captcha(ctx, req.Phone)
		if err == nil {
			session.State = "captcha"
			session.MaxOffset = challenge.Width - challenge.PuzzleWidth
		}
	} else if err == nil {
		session.State = "completed"
	}
	if err != nil {
		session.State = "failed"
	}
	if h.smsStore(session) != nil {
		respondError(c, 503, "短信会话保存失败，请等待一分钟后重新获取")
		return
	}
	if err != nil {
		respondError(c, 502, sms.SafeError(err))
		return
	}
	apiresponse.Success(c, gin.H{"phone": req.Phone, "task_id": session.TaskID, "status": session.State, "captcha": challenge, "retry_after": 60, "expires_at": session.CreatedAt.Add(smsSessionTTL)})
}

func (h *AccountHandler) GetSmsStatus(c *gin.Context) {
	user, ok := getUserID(c)
	if !ok || !h.smsReady(c) {
		return
	}
	session, err := h.directSession(user, strings.TrimSpace(c.Param("task_id")), "")
	if err != nil {
		respondError(c, 404, "验证码会话不存在或已过期，请重新获取")
		return
	}
	apiresponse.Success(c, gin.H{"phone": session.Phone, "task_id": session.TaskID, "status": session.State, "retryable": false, "message": "", "expires_at": session.CreatedAt.Add(smsSessionTTL)})
}

func (h *AccountHandler) SmsLogin(c *gin.Context) {
	user, ok := getUserID(c)
	if !ok || !h.smsReady(c) {
		return
	}
	var req SmsLoginRequest
	if c.ShouldBindJSON(&req) != nil {
		respondError(c, 400, "请输入手机号、六位验证码和验证码会话")
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	req.SmsCode = strings.TrimSpace(req.SmsCode)
	if !phoneRe.MatchString(req.Phone) || !smsOTPRe.MatchString(req.SmsCode) || !smsTaskRe.MatchString(req.TaskID) {
		respondError(c, 400, "手机号、验证码或会话格式不正确")
		return
	}
	unlock, err := h.smsLock(req.Phone)
	if err != nil {
		respondError(c, 429, "短信会话正忙或存储不可用，请稍后重试")
		return
	}
	defer unlock()
	session, err := h.directSession(user, req.TaskID, req.Phone)
	if err != nil || session.State != "completed" || session.Force != req.Force || session.VerifyAttempts >= 5 {
		respondError(c, 400, "验证码会话无效或已过期，请重新获取")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	verified := false
	account, err := h.accountService.WithSMSLoginContext(ctx, user, req.Phone, session.Force, func(ctx context.Context) (*models.Account, error) {
		session.VerifyAttempts++
		session.State = "verifying"
		if h.smsStore(session) != nil {
			return nil, sms.ErrOfficialUnavailable
		}
		authorization, e := h.officialSMS.Verify(ctx, req.Phone, req.SmsCode)
		if e != nil {
			// Only a known rejected code may be retried. Transport ambiguity, risk
			// checks and protocol changes fail closed instead of replaying a login.
			session.State = "failed"
			if errors.Is(e, sms.ErrOfficialCode) && session.VerifyAttempts < 5 {
				session.State = "completed"
			}
			if h.smsStore(session) != nil {
				return nil, sms.ErrOfficialUnavailable
			}
			return nil, e
		}
		session.State = "consumed"
		if h.smsStore(session) != nil {
			return nil, sms.ErrOfficialUnavailable
		}
		verified = true
		return h.accountService.CreateAccountContext(ctx, user, &services.CreateAccountRequest{Phone: req.Phone, Auth: authorization, Remark: req.Remark})
	})
	if err != nil {
		if verified || errors.Is(err, services.ErrActiveAccountLogin) || errors.Is(err, services.ErrAccountLoginBusy) {
			respondAccountWriteError(c, err)
			return
		}
		respondError(c, 400, sms.SafeError(err))
		return
	}
	apiresponse.Success(c, dto.ToAccountResponse(account))
}
