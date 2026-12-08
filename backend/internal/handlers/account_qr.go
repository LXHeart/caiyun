package handlers

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"caiyun/internal/core/sms"
	"caiyun/internal/models"
	"caiyun/internal/services"
	apiresponse "caiyun/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	qrcode "github.com/skip2/go-qrcode"
)

const qrSessionTTL = 5 * time.Minute
const qrPollInterval = 3 * time.Second

type CreateQRLoginRequest struct {
	Phone  string `json:"phone" binding:"required"`
	Force  bool   `json:"force"`
	Remark string `json:"remark"`
}

// Credentials are never stored in the QR session. The upstream ticket and
// device identify only this short-lived challenge and are erased on completion.
type qrSession struct {
	ID         string    `json:"id"`
	UserID     uint      `json:"user_id"`
	Phone      string    `json:"phone"`
	Force      bool      `json:"force"`
	Remark     string    `json:"remark"`
	Ticket     string    `json:"ticket"`
	Device     string    `json:"device"`
	State      string    `json:"state"`
	Message    string    `json:"message"`
	CreatedAt  time.Time `json:"created_at"`
	LastPollAt time.Time `json:"last_poll_at"`
	AccountID  uint      `json:"account_id,omitempty"`
}

func qrKey(user uint, id string) string { return fmt.Sprintf("qr_direct:%d:%s", user, id) }
func qrActiveKey(user uint) string      { return fmt.Sprintf("qr_direct_active:%d", user) }

func (h *AccountHandler) QRCapabilities(c *gin.Context) {
	if _, ok := getUserID(c); !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	apiresponse.Success(c, gin.H{"enabled": sms.OfficialQREnabled() && h.redisCache != nil, "provider": "china_mobile_app"})
}

func (h *AccountHandler) qrReady(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if !sms.OfficialQREnabled() || h.redisCache == nil {
		respondError(c, 503, "官方 APP 扫码登录暂不可用")
		return false
	}
	return true
}

// One user lease serializes create, supersession, poll and cancellation across
// replicas. It outlives the bounded upstream call and database save.
func (h *AccountHandler) qrLock(user uint) (func(), error) {
	token, err := smsRandomID()
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("qr_direct_lock:%d", user)
	ok, err := h.redisCache.SetNX(key, token, 90*time.Second)
	if err != nil || !ok {
		return nil, errors.New("qr session busy or unavailable")
	}
	return func() { _, _ = h.redisCache.DelIfValue(key, token) }, nil
}

func (h *AccountHandler) storeQR(s *qrSession) error {
	ttl := time.Until(s.CreatedAt.Add(qrSessionTTL))
	if ttl <= 0 {
		return errors.New("expired")
	}
	return h.redisCache.Set(qrKey(s.UserID, s.ID), s, ttl)
}

func finishQR(s *qrSession, state, message string) {
	s.State, s.Message, s.Ticket, s.Device = state, message, "", ""
}

func qrStatus(s *qrSession) gin.H {
	after := 0
	if s.State == "waiting" || s.State == "scanned" {
		after = int(qrPollInterval / time.Second)
	}
	return gin.H{"session_id": s.ID, "status": s.State, "message": s.Message,
		"expires_at": s.CreatedAt.Add(qrSessionTTL), "poll_after": after, "account_id": s.AccountID}
}

func (h *AccountHandler) CreateQRLogin(c *gin.Context) {
	user, ok := getUserID(c)
	if !ok || !h.qrReady(c) {
		return
	}
	var req CreateQRLoginRequest
	if c.ShouldBindJSON(&req) != nil {
		respondError(c, 400, "请输入要绑定的手机号")
		return
	}
	req.Phone, req.Remark = strings.TrimSpace(req.Phone), strings.TrimSpace(req.Remark)
	if !phoneRe.MatchString(req.Phone) || utf8.RuneCountInString(req.Remark) > 200 {
		respondError(c, 400, "手机号格式不正确或备注超过 200 字")
		return
	}
	unlock, err := h.qrLock(user)
	if err != nil {
		respondError(c, 429, "扫码会话正忙，请稍后重试")
		return
	}
	defer unlock()
	if err := h.accountService.CheckSMSLoginAllowedContext(c.Request.Context(), user, req.Phone, req.Force); err != nil {
		respondAccountWriteError(c, err)
		return
	}
	allowed, _, _, err := h.redisCache.RateLimitCheck(fmt.Sprintf("qr_direct_create:%d", user), 10, 10*time.Minute)
	if err != nil || !allowed {
		respondError(c, 429, "二维码生成过于频繁或会话存储不可用，请稍后重试")
		return
	}
	var active string
	if err := h.redisCache.Get(qrActiveKey(user), &active); err != nil && !errors.Is(err, redis.Nil) {
		respondError(c, 503, "扫码会话存储不可用")
		return
	}
	if active != "" {
		var previous qrSession
		err := h.redisCache.Get(qrKey(user, active), &previous)
		if err == nil && (previous.State == "waiting" || previous.State == "scanned") {
			finishQR(&previous, "cancelled", "已生成新的二维码，请使用新二维码")
			err = h.storeQR(&previous)
		}
		if err != nil && !errors.Is(err, redis.Nil) {
			respondError(c, 503, "旧扫码会话无法关闭，请稍后重试")
			return
		}
	}
	id, err := smsRandomID()
	if err != nil {
		respondError(c, 503, "二维码生成失败")
		return
	}
	ticket, device, link, err := sms.NewQRChallenge()
	if err != nil {
		respondError(c, 503, "二维码生成失败")
		return
	}
	image, err := qrcode.Encode(link, qrcode.Medium, 280)
	if err != nil {
		respondError(c, 503, "二维码生成失败")
		return
	}
	s := &qrSession{ID: id, UserID: user, Phone: req.Phone, Force: req.Force, Remark: req.Remark,
		Ticket: ticket, Device: device, State: "waiting", Message: "请使用对应账号的移动云盘 APP 扫码", CreatedAt: time.Now()}
	if err := h.storeQR(s); err != nil {
		respondError(c, 503, "扫码会话保存失败")
		return
	}
	if err := h.redisCache.Set(qrActiveKey(user), id, qrSessionTTL); err != nil {
		_ = h.redisCache.Del(qrKey(user, id))
		respondError(c, 503, "扫码会话保存失败")
		return
	}
	result := qrStatus(s)
	result["image"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(image)
	apiresponse.Success(c, result)
}

func (h *AccountHandler) loadQR(c *gin.Context, user uint) *qrSession {
	id := c.Param("session_id")
	if !smsTaskRe.MatchString(id) {
		respondError(c, 404, "扫码会话不存在或已过期，请重新生成")
		return nil
	}
	var s qrSession
	if h.redisCache.Get(qrKey(user, id), &s) != nil || s.UserID != user || s.ID != id || !time.Now().Before(s.CreatedAt.Add(qrSessionTTL)) {
		respondError(c, 404, "扫码会话不存在或已过期，请重新生成")
		return nil
	}
	return &s
}

func (h *AccountHandler) PollQRLogin(c *gin.Context) {
	user, ok := getUserID(c)
	if !ok || !h.qrReady(c) {
		return
	}
	unlock, err := h.qrLock(user)
	if err != nil {
		respondError(c, 429, "扫码会话正忙，请稍后重试")
		return
	}
	defer unlock()
	s := h.loadQR(c, user)
	if s == nil {
		return
	}
	if s.State != "waiting" && s.State != "scanned" {
		if s.State == "verifying" || s.State == "consumed" {
			finishQR(s, "failed", "上次登录结果未确认，请先检查账号列表，再重新生成二维码")
			if h.storeQR(s) != nil {
				respondError(c, 503, "扫码会话存储不可用")
				return
			}
		}
		apiresponse.Success(c, qrStatus(s))
		return
	}
	var active string
	if h.redisCache.Get(qrActiveKey(user), &active) != nil || active != s.ID {
		respondError(c, 404, "二维码已失效，请重新生成")
		return
	}
	if time.Since(s.LastPollAt) < qrPollInterval {
		apiresponse.Success(c, qrStatus(s))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	var result *sms.QRResult
	account, err := h.accountService.WithSMSLoginContext(ctx, user, s.Phone, s.Force, func(ctx context.Context) (*models.Account, error) {
		s.LastPollAt, s.State = time.Now(), "verifying"
		if h.storeQR(s) != nil {
			return nil, sms.ErrOfficialUnavailable
		}
		var pollErr error
		result, pollErr = h.officialQR.PollQR(ctx, s.Ticket, s.Device)
		if pollErr != nil {
			return nil, pollErr
		}
		if !time.Now().Before(s.CreatedAt.Add(qrSessionTTL)) || ctx.Err() != nil {
			return nil, sms.ErrOfficialUnavailable
		}
		if result == nil {
			return nil, sms.ErrOfficialProtocol
		}
		if result.Status != "confirmed" {
			return nil, nil
		}
		if result.Phone != s.Phone || strings.TrimSpace(result.Authorization) == "" {
			return nil, errQRAccountMismatch
		}
		// Persist consumption before saving the credential. Ambiguous saves are
		// never retried through the official login endpoint.
		finishQR(s, "consumed", "正在保存账号")
		if h.storeQR(s) != nil {
			return nil, sms.ErrOfficialUnavailable
		}
		return h.accountService.CreateAccountContext(ctx, user, &services.CreateAccountRequest{Phone: s.Phone, Auth: result.Authorization, Remark: s.Remark})
	})
	if err != nil {
		message := sms.SafeError(err)
		switch {
		case errors.Is(err, errQRAccountMismatch):
			message = "扫码账号与填写的手机号不一致，请使用对应账号重新扫码"
		case errors.Is(err, services.ErrActiveAccountLogin):
			message = services.ErrActiveAccountLogin.Error()
		case errors.Is(err, services.ErrAccountLoginBusy):
			message = "该手机号正在处理登录，请稍后重新生成二维码"
		case s.State == "consumed":
			message = "账号保存结果未确认，请先检查账号列表，再重新扫码"
		}
		finishQR(s, "failed", message)
	} else if account != nil {
		s.AccountID = account.ID
		finishQR(s, "completed", "账号已添加")
	} else {
		messages := map[string]string{"waiting": "等待移动云盘 APP 扫码", "scanned": "已扫码，请在手机端确认登录",
			"expired": "二维码已过期，请重新生成", "cancelled": "已在手机端取消，请重新生成", "failed": "官方拒绝了扫码登录，请重新生成或使用官方客户端"}
		message, valid := messages[result.Status]
		if !valid {
			finishQR(s, "failed", "扫码响应异常，请重新生成")
		} else if result.Status == "waiting" || result.Status == "scanned" {
			s.State, s.Message = result.Status, message
		} else {
			finishQR(s, result.Status, message)
		}
	}
	if h.storeQR(s) != nil {
		respondError(c, 503, "扫码结果无法保存，请先检查账号列表，再重新生成")
		return
	}
	apiresponse.Success(c, qrStatus(s))
}

var errQRAccountMismatch = errors.New("QR account mismatch")

func (h *AccountHandler) CancelQRLogin(c *gin.Context) {
	user, ok := getUserID(c)
	if !ok || !h.qrReady(c) {
		return
	}
	unlock, err := h.qrLock(user)
	if err != nil {
		respondError(c, 429, "扫码会话正忙，请稍后重试")
		return
	}
	defer unlock()
	s := h.loadQR(c, user)
	if s == nil {
		return
	}
	if s.State == "waiting" || s.State == "scanned" || s.State == "verifying" {
		finishQR(s, "cancelled", "扫码登录已取消")
		if h.storeQR(s) != nil {
			respondError(c, 503, "扫码会话无法取消，请稍后重试")
			return
		}
	}
	if s.State == "consumed" {
		finishQR(s, "failed", "账号保存结果未确认，请先检查账号列表，再重新扫码")
		if h.storeQR(s) != nil {
			respondError(c, 503, "扫码会话存储不可用")
			return
		}
	}
	apiresponse.Success(c, qrStatus(s))
}
