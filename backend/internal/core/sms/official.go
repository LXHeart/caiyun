package sms

// Direct authentication uses the public China Mobile Cloud web protocol. The
// protocol constants below are published in the official web client, not
// application secrets. See SMS-DIRECT.md for the source snapshots and limits.
import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"caiyun/internal/core/auth"
	"caiyun/internal/utils"
)

const officialOrigin = "https://user-njs.yun.139.com"
const webEnvelopeKey = "UqEZkrjCKfa02pP6jntzFmkzOz86zHUC"
const captchaEnvelopeKey = "h7DLzCTAjn+altjy2a9E9FSt7AC6pmx1"
const loginResultKey = "qPqDw263XgFgL3u8"
const puzzleKey = "CREATPUZZLE03F9A"

var (
	ErrOfficialUnavailable = errors.New("移动云盘服务暂不可用，请稍后重试")
	ErrOfficialProtocol    = errors.New("移动云盘响应格式已变化，请使用官方客户端登录")
	ErrOfficialRisk        = errors.New("官方要求额外安全验证，请前往移动云盘官方客户端登录")
	ErrOfficialCaptcha     = errors.New("官方要求阿里安全验证，当前短信登录暂不支持，请改用 APP 扫码登录")
	ErrOfficialIP          = errors.New("移动云盘提示服务器 IP 访问异常，请稍后重试；扫码登录也可能受影响")
	ErrOfficialRejected    = errors.New("移动云盘未接受本次请求，请稍后重试或使用 APP 扫码登录")
	ErrOfficialCode        = errors.New("验证码错误或已过期，请检查后重试")
	ErrOfficialRate        = errors.New("官方限制了请求频率，请稍后重试")
	ErrOfficialPuzzle      = errors.New("滑块验证失败或已过期，请重新获取验证码")
	officialPhone          = regexp.MustCompile(`^1[3-9][0-9]{9}$`)
	officialOTP            = regexp.MustCompile(`^[0-9]{6}$`)
)

// OfficialEnabled is deliberately independent of the obsolete gateway setting.
func OfficialEnabled() bool { return os.Getenv("CAIYUN_OFFICIAL_SMS_ENABLED") == "true" }

type CaptchaRequired struct{}

func (*CaptchaRequired) Error() string { return "请手动完成官方滑块验证" }

type Challenge struct {
	Picture     string `json:"picture"`
	Puzzle      string `json:"puzzle"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	PuzzleWidth int    `json:"puzzle_width"`
}

type OfficialClient struct{ client *http.Client }

func NewOfficialClient() *OfficialClient {
	c := newHTTPClient()
	// No environment proxy, cookies, shared account headers, or remote solver.
	c.Transport.(*http.Transport).Proxy = nil
	return &OfficialClient{client: c}
}

type officialResponse struct {
	Success    bool            `json:"success"`
	Code       json.RawMessage `json:"code"`
	StatusCode int             `json:"statusCode"`
	Data       json.RawMessage `json:"data"`
}

func responseCode(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func (r officialResponse) check() error {
	code := responseCode(r.Code)
	if r.StatusCode == 429999001 {
		return ErrOfficialRate
	}
	if r.StatusCode == 429999006 {
		return ErrOfficialIP
	}
	if r.StatusCode != 0 && r.StatusCode != 200 {
		return ErrOfficialRisk
	}
	if r.Success && (code == "0" || code == "0000") {
		return nil
	}
	switch code {
	case "200059504", "200059554":
		var data struct {
			CaptchaType int `json:"captchaType"`
		}
		if len(r.Data) > 0 && json.Unmarshal(r.Data, &data) != nil {
			return ErrOfficialProtocol
		}
		if data.CaptchaType == 2 || data.CaptchaType == 3 {
			return ErrOfficialCaptcha
		}
		if data.CaptchaType != 0 && data.CaptchaType != 1 {
			return ErrOfficialRisk
		}
		return &CaptchaRequired{}
	case "200059552", "200059553", "200059555":
		return ErrOfficialPuzzle
	case "200050437", "200059508", "200059514", "140005", "104030":
		return ErrOfficialRate
	case "9441", "9442", "200059521", "200059522", "200050422", "200059527":
		return ErrOfficialCode
	default:
		return ErrOfficialRejected
	}
}

func (c *OfficialClient) post(ctx context.Context, path string, payload any, key string) (*officialResponse, error) {
	return c.postWithDevice(ctx, path, payload, key, "")
}

func (c *OfficialClient) postWithDevice(ctx context.Context, path string, payload any, key, deviceID string) (*officialResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch path {
	case "/user/sms/getSmsCode", "/user/thirdlogin", "/user/verfycode":
	default:
		return nil, ErrOfficialProtocol
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrOfficialProtocol
	}
	plainBody := append([]byte(nil), body...)
	if key != "" {
		body, err = encryptEnvelope(body, []byte(key))
		if err != nil {
			return nil, ErrOfficialProtocol
		}
		// The captcha bundle uses Axios 1.x, which JSON-quotes string data
		// for application/json; the main web bundle uses raw Axios 0.x data.
		if key == captchaEnvelopeKey {
			body, _ = json.Marshal(string(body))
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, officialOrigin+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrOfficialProtocol
	}
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://yun.139.com")
	req.Header.Set("Referer", "https://yun.139.com/w/")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("x-NationCode", "+86")
	req.Header.Set("x-yun-app-channel", "10000034")
	req.Header.Set("x-yun-api-version", "v1")
	req.Header.Set("caller", "web")
	if key != captchaEnvelopeKey {
		nonce, e := randomID()
		if e != nil {
			return nil, ErrOfficialUnavailable
		}
		timestamp := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
		req.Header.Set("mcloud-sign", timestamp+","+nonce[:16]+","+webSign(plainBody, timestamp, nonce[:16]))
		for name, value := range map[string]string{"mcloud-client": "10701", "mcloud-version": "7.18.3", "mcloud-channel": "1000101", "mcloud-route": "001", "x-m4c-caller": "PC", "x-m4c-src": "10002", "x-inner-ntwk": "2", "x-yun-channel-source": "10000034", "x-huawei-channelSrc": "10000034", "x-yun-svc-type": "1", "x-SvcType": "1", "INNER-HCY-ROUTER-HTTPS": "1", "CMS-DEVICE": "default"} {
			req.Header.Set(name, value)
		}
	}
	if key == webEnvelopeKey {
		wrapped, e := c.wrappingKey(ctx)
		if e != nil {
			return nil, e
		}
		req.Header.Set("mcloud-skey", wrapped)
	}
	device := "||9|7.18.3|Web|1|||Web||zh-CN|||"
	if deviceID != "" {
		if !qrDeviceRE.MatchString(deviceID) {
			return nil, ErrOfficialProtocol
		}
		device = "||9|7.18.3|Web|1|" + deviceID + "||Web||zh-CN|||"
	}
	if key == captchaEnvelopeKey {
		device = "||3|7.17.7|Web|Web|||Web|||||V2Vi|"
	}
	req.Header.Set("x-deviceinfo", device)
	req.Header.Set("x-yun-client-info", device)
	if key != "" {
		req.Header.Set("hcy-cool-flag", "1")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrOfficialUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrOfficialUnavailable
	}
	body, err = utils.ReadLimitedBody(resp.Body, maxSMSResponseBytes)
	if err != nil {
		return nil, ErrOfficialProtocol
	}
	// The official server can also return a plain JSON error envelope.
	if !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		if key == "" {
			return nil, ErrOfficialProtocol
		}
		var quoted string
		if json.Unmarshal(body, &quoted) == nil {
			body = []byte(quoted)
		}
		body, err = decryptEnvelope(body, []byte(key))
		if err != nil {
			return nil, ErrOfficialProtocol
		}
	}
	var result officialResponse
	if json.Unmarshal(body, &result) != nil {
		return nil, ErrOfficialProtocol
	}
	return &result, result.check()
}

// The web client fetches an official public key before SMS/login and wraps a
// fresh per-request AES key with RSA PKCS#1 v1.5. Nothing is stored or logged.
func (c *OfficialClient) wrappingKey(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://yun.139.com/orchestration/auth-rebuild/key/v1.0/getRsaPublicKey", strings.NewReader(`{"clientCode":"10701","type":1}`))
	if err != nil {
		return "", ErrOfficialProtocol
	}
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	req.Header.Set("caller", "web")
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrOfficialUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", ErrOfficialUnavailable
	}
	b, err := utils.ReadLimitedBody(resp.Body, 16<<10)
	if err != nil {
		return "", ErrOfficialProtocol
	}
	var result officialResponse
	if json.Unmarshal(b, &result) != nil {
		return "", ErrOfficialProtocol
	}
	if err := result.check(); err != nil {
		return "", err
	}
	var data struct {
		PublicKey string `json:"publicKey"`
	}
	if json.Unmarshal(result.Data, &data) != nil {
		return "", ErrOfficialProtocol
	}
	var der []byte
	if block, _ := pem.Decode([]byte(data.PublicKey)); block != nil {
		der = block.Bytes
	} else {
		der, err = base64.StdEncoding.DecodeString(data.PublicKey)
	}
	if err != nil {
		return "", ErrOfficialProtocol
	}
	public, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return "", ErrOfficialProtocol
	}
	rsaKey, ok := public.(*rsa.PublicKey)
	if !ok || rsaKey.N.BitLen() < 1024 || rsaKey.N.BitLen() > 4096 {
		return "", ErrOfficialProtocol
	}
	key, err := randomID()
	if err != nil {
		return "", ErrOfficialUnavailable
	}
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, rsaKey, []byte(key[:16]))
	if err != nil {
		return "", ErrOfficialProtocol
	}
	return base64.StdEncoding.EncodeToString(wrapped), nil
}

func (c *OfficialClient) Send(ctx context.Context, phone string, offset *int) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if !officialPhone.MatchString(phone) {
		return ErrOfficialProtocol
	}
	random, err := randomID()
	if err != nil {
		return ErrOfficialUnavailable
	}
	payload := map[string]any{"clientType": 670, "nationCode": "+86", "phoneNumber": phone, "reqType": 3, "random": random}
	key := webEnvelopeKey
	if offset != nil {
		if *offset < 0 || *offset > 4096 {
			return ErrOfficialPuzzle
		}
		encoded, err := encryptEnvelope([]byte(strconv.Itoa(*offset)), []byte(puzzleKey))
		if err != nil {
			return ErrOfficialUnavailable
		}
		payload["puzzleVerfycode"] = string(encoded)
		key = captchaEnvelopeKey
	}
	_, err = c.post(ctx, "/user/sms/getSmsCode", payload, key)
	return err
}

func (c *OfficialClient) Captcha(ctx context.Context, phone string) (*Challenge, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !officialPhone.MatchString(phone) {
		return nil, ErrOfficialProtocol
	}
	r, err := c.post(ctx, "/user/verfycode", map[string]any{"account": phone, "type": 2}, "")
	if err != nil {
		return nil, err
	}
	var data struct {
		Picture     string          `json:"picture"`
		Puzzle      string          `json:"puzzle"`
		Width       json.RawMessage `json:"picWidth"`
		Height      json.RawMessage `json:"picHeight"`
		PuzzleWidth json.RawMessage `json:"puzzleWidth"`
	}
	if json.Unmarshal(r.Data, &data) != nil {
		return nil, ErrOfficialProtocol
	}
	w, _ := strconv.Atoi(responseCode(data.Width))
	h, _ := strconv.Atoi(responseCode(data.Height))
	pw, _ := strconv.Atoi(responseCode(data.PuzzleWidth))
	if w < 1 || w > 4096 || h < 1 || h > 4096 || w*h > 4_000_000 || pw < 1 || pw > w {
		return nil, ErrOfficialProtocol
	}
	// Official backgrounds may be JPEG and pieces PNG. Normalize both to
	// inline PNG; no remote URL, SVG, or compressed image bomb is returned.
	normalized := make([]string, 0, 2)
	for _, im := range []struct {
		s    string
		w, h int
	}{{data.Picture, w, h}, {data.Puzzle, pw, h}} {
		decoded, e := base64.StdEncoding.DecodeString(im.s)
		if e != nil {
			return nil, ErrOfficialProtocol
		}
		config, format, e := image.DecodeConfig(bytes.NewReader(decoded))
		if e != nil || (format != "png" && format != "jpeg") || config.Width != im.w || config.Height != im.h {
			return nil, ErrOfficialProtocol
		}
		raster, _, e := image.Decode(bytes.NewReader(decoded))
		if e != nil {
			return nil, ErrOfficialProtocol
		}
		var out bytes.Buffer
		if png.Encode(&out, raster) != nil {
			return nil, ErrOfficialProtocol
		}
		normalized = append(normalized, base64.StdEncoding.EncodeToString(out.Bytes()))
	}
	data.Picture, data.Puzzle = normalized[0], normalized[1]
	return &Challenge{data.Picture, data.Puzzle, w, h, pw}, nil
}

func (c *OfficialClient) Verify(ctx context.Context, phone, otp string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if !officialPhone.MatchString(phone) || !officialOTP.MatchString(otp) {
		return "", ErrOfficialCode
	}
	sec := sha1.Sum([]byte("fetion.com.cn:" + otp))
	payload := map[string]any{"msisdn": phone, "random": "", "dycpwd": otp, "cpid": 292, "clienttype": 670, "version": "mCloud_4.3.0_536", "pintype": 5, "secinfo": strings.ToUpper(hex.EncodeToString(sec[:])), "verType": 2, "loginMode": "0", "extInfo": map[string]string{"ifOpenAccount": "0"}}
	r, err := c.post(ctx, "/user/thirdlogin", payload, webEnvelopeKey)
	if err != nil {
		var captcha *CaptchaRequired
		if errors.As(err, &captcha) {
			err = ErrOfficialRisk
		}
		return "", err
	}
	account, authorization, err := decodeOfficialCredentials(r.Data)
	if err != nil {
		return "", err
	}
	if account != phone {
		return "", ErrOfficialProtocol
	}
	return authorization, nil
}

func decodeOfficialCredentials(data json.RawMessage) (string, string, error) {
	var encrypted string
	if json.Unmarshal(data, &encrypted) == nil {
		b, e := hex.DecodeString(encrypted)
		if e != nil {
			return "", "", ErrOfficialProtocol
		}
		data, e = decryptECB(b, []byte(loginResultKey))
		if e != nil {
			return "", "", ErrOfficialProtocol
		}
	}
	var credentials struct {
		Account string `json:"account"`
		Token   string `json:"token"`
	}
	if json.Unmarshal(data, &credentials) != nil || !officialPhone.MatchString(credentials.Account) || len(credentials.Token) == 0 || len(credentials.Token) > 8192 || strings.ContainsAny(credentials.Token, "\r\n") {
		return "", "", ErrOfficialProtocol
	}
	var nested struct {
		Result *struct {
			Code json.RawMessage `json:"resultCode"`
		} `json:"result"`
	}
	if json.Unmarshal(data, &nested) != nil {
		return "", "", ErrOfficialProtocol
	}
	if nested.Result != nil {
		code := responseCode(nested.Result.Code)
		if code != "0" && code != "0000" {
			return "", "", ErrOfficialProtocol
		}
	}
	return credentials.Account, auth.GenerateAuth(credentials.Token, credentials.Account, "pc"), nil
}

func randomID() (string, error) {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func webSign(body []byte, timestamp, nonce string) string {
	// Match encodeURIComponent, character sorting, Base64 and MD5 in the
	// public web client's getNewSign. This is a protocol checksum, not secrecy.
	encoded := strings.ReplaceAll(url.QueryEscape(string(body)), "+", "%20")
	for _, pair := range [][2]string{{"%21", "!"}, {"%27", "'"}, {"%28", "("}, {"%29", ")"}, {"%2A", "*"}} {
		encoded = strings.ReplaceAll(encoded, pair[0], pair[1])
	}
	chars := strings.Split(encoded, "")
	sort.Strings(chars)
	a := md5.Sum([]byte(base64.StdEncoding.EncodeToString([]byte(strings.Join(chars, "")))))
	b := md5.Sum([]byte(timestamp + ":" + nonce))
	c := md5.Sum([]byte(hex.EncodeToString(a[:]) + hex.EncodeToString(b[:])))
	return strings.ToUpper(hex.EncodeToString(c[:]))
}
func encryptEnvelope(data, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, aes.BlockSize)
	if _, err = rand.Read(iv); err != nil {
		return nil, err
	}
	pad := aes.BlockSize - len(data)%aes.BlockSize
	data = append(append([]byte{}, data...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	output := make([]byte, len(iv)+len(data))
	copy(output, iv)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(output[len(iv):], data)
	return []byte(base64.StdEncoding.EncodeToString(output)), nil
}
func decryptEnvelope(encoded, key []byte) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil || len(b) < 32 || len(b)%16 != 0 {
		return nil, ErrOfficialProtocol
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(b)-16)
	cipher.NewCBCDecrypter(block, b[:16]).CryptBlocks(out, b[16:])
	return unpad(out)
}
func decryptECB(data, key []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%16 != 0 {
		return nil, ErrOfficialProtocol
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += 16 {
		block.Decrypt(out[i:i+16], data[i:i+16])
	}
	return unpad(out)
}
func unpad(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, ErrOfficialProtocol
	}
	n := int(data[len(data)-1])
	if n < 1 || n > 16 || n > len(data) {
		return nil, ErrOfficialProtocol
	}
	if !bytes.Equal(data[len(data)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
		return nil, ErrOfficialProtocol
	}
	return data[:len(data)-n], nil
}

// SafeError returns only our own fixed messages, never an upstream response,
// HTTP URL, OTP, account token, or transport error.
func SafeError(err error) string {
	for _, known := range []error{ErrOfficialUnavailable, ErrOfficialProtocol, ErrOfficialRisk, ErrOfficialCaptcha, ErrOfficialIP, ErrOfficialRejected, ErrOfficialCode, ErrOfficialRate, ErrOfficialPuzzle} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return fmt.Sprint(ErrOfficialUnavailable)
}
