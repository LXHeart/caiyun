package sms

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strings"
)

var qrSessionRE = regexp.MustCompile(`^[A-Za-z0-9]{16}$`)
var qrDeviceRE = regexp.MustCompile(`^[a-f0-9]{32}$`)

func OfficialQREnabled() bool { return os.Getenv("CAIYUN_OFFICIAL_QR_ENABLED") == "true" }

type QRResult struct {
	Status        string
	Phone         string
	Authorization string
}

// NewQRChallenge creates an anonymous official session. No fingerprint SDK,
// account credentials, or analytics endpoints are needed to render the code.
func NewQRChallenge() (sessionID, deviceID, link string, err error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	var session strings.Builder
	for session.Len() < 16 {
		var b [1]byte
		if _, err = rand.Read(b[:]); err != nil {
			return "", "", "", ErrOfficialUnavailable
		}
		if b[0] < 248 { // Rejection sampling avoids modulo bias.
			session.WriteByte(alphabet[int(b[0])%len(alphabet)])
		}
	}
	deviceID, err = randomID()
	if err != nil {
		return "", "", "", ErrOfficialUnavailable
	}
	sessionID = session.String()
	values := url.Values{"sID": {sessionID}, "dID": {deviceID}, "cType": {"9"}}
	return sessionID, deviceID, "https://yun.139.com/w/#/qrcLogin?" + values.Encode(), nil
}

// PollQR only accepts a locally created anonymous session. A successful
// response must contain a valid account and token before it is considered done.
func (c *OfficialClient) PollQR(ctx context.Context, sessionID, deviceID string) (*QRResult, error) {
	if !qrSessionRE.MatchString(sessionID) || !qrDeviceRE.MatchString(deviceID) {
		return nil, ErrOfficialProtocol
	}
	sec := sha1.Sum([]byte("fetion.com.cn:" + sessionID))
	payload := map[string]any{"msisdn": "", "random": "", "dycpwd": sessionID, "cpid": 292, "clienttype": 670,
		"version": "mCloud_4.3.0_536", "pintype": 21, "secinfo": strings.ToUpper(hex.EncodeToString(sec[:])),
		"loginMode": "0", "extInfo": map[string]string{"ifOpenAccount": "0"}}
	r, err := c.postWithDevice(ctx, "/user/thirdlogin", payload, webEnvelopeKey, deviceID)
	if r == nil {
		return nil, err
	}
	// A risk response must never be disguised as a waiting QR response.
	if r.StatusCode != 0 && r.StatusCode != 200 {
		return nil, err
	}
	if !r.Success {
		states := map[string]string{"200059541": "waiting", "200059548": "scanned", "200059542": "expired",
			"200059549": "cancelled", "200059543": "failed", "200059545": "failed", "200059546": "failed", "200059547": "failed"}
		if state, ok := states[responseCode(r.Code)]; ok {
			return &QRResult{Status: state}, nil
		}
	}
	if err != nil {
		var challenge *CaptchaRequired
		if errors.As(err, &challenge) || errors.Is(err, ErrOfficialCaptcha) {
			err = ErrOfficialRisk
		}
		return nil, err
	}
	phone, authorization, err := decodeOfficialCredentials(r.Data)
	if err != nil {
		return nil, err
	}
	return &QRResult{Status: "confirmed", Phone: phone, Authorization: authorization}, nil
}
