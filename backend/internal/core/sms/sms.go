package sms

import (
	"caiyun/internal/utils"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	smsAPITimeout       = 30 * time.Second
	maxSMSResponseBytes = 1 << 20 // 1 MiB
)

// ErrDisabled prevents sending phones, OTPs or captcha images to an implicit service.
var ErrDisabled = errors.New("短信服务未配置可信地址，已停用")

// SmsApiResponse 表示短信服务接口响应结构。
type SmsApiResponse struct {
	Code    int                    `json:"code"`
	Message string                 `json:"message"`
	Data    map[string]interface{} `json:"data"`
}

// SlideSolveResult 表示滑块识别服务返回的结果。
type SlideSolveResult struct {
	Offset        int
	Confidence    float64
	HasConfidence bool
	Method        string
	Attempt       int
}

// CodeStatus 表示验证码任务状态。
type CodeStatus struct {
	Phone     string
	TaskID    string
	Status    string
	CreatedAt string
}

// newHTTPClient 创建短信接口客户端。
// 始终校验证书，且不跟随可能转发手机号、验证码或令牌的重定向。
func newHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS12,
	}

	return &http.Client{
		Timeout:       smsAPITimeout,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// SolveSlide 调用短信登录服务的 /api/sms/solve 接口识别滑块偏移量。
// 仅依赖远端接口返回的 offset，项目内不做本地图像识别。
func SolveSlide(puzzle, picture string) (*SlideSolveResult, error) {
	return SolveSlideContext(context.Background(), puzzle, picture)
}

func SolveSlideContext(ctx context.Context, puzzle, picture string) (*SlideSolveResult, error) {
	puzzle = strings.TrimSpace(puzzle)
	picture = strings.TrimSpace(picture)
	if puzzle == "" || picture == "" {
		return nil, fmt.Errorf("缺少滑块图片数据")
	}

	apiResp, err := postJSONContext(ctx, "/api/sms/solve", map[string]string{
		"puzzle":  puzzle,
		"picture": picture,
	}, "")
	if err != nil {
		return nil, err
	}
	if apiResp.Data == nil {
		return nil, fmt.Errorf("滑块识别响应数据为空")
	}

	offset, ok := numberFromSMSData(apiResp.Data["offset"])
	if !ok {
		offset, ok = numberFromSMSData(apiResp.Data["x"])
	}
	if !ok || math.IsNaN(offset) || math.IsInf(offset, 0) || offset < 0 || math.Trunc(offset) != offset || offset > float64(math.MaxInt32) {
		return nil, fmt.Errorf("滑块识别响应缺少 offset")
	}
	result := &SlideSolveResult{Offset: int(offset)}
	if value, present := apiResp.Data["confidence"]; present {
		confidence, ok := numberFromSMSData(value)
		if !ok || math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence < 0 || confidence > 1 {
			return nil, fmt.Errorf("滑块识别置信度无效")
		}
		result.Confidence = confidence
		result.HasConfidence = true
	}
	if attempt, ok := numberFromSMSData(apiResp.Data["attempt"]); ok {
		result.Attempt = int(attempt)
	}
	if method, ok := apiResp.Data["method"].(string); ok {
		result.Method = strings.TrimSpace(method)
	}
	return result, nil
}

// postJSON 调用短信服务 JSON POST 接口。
func postJSON(path string, payload map[string]string, phone string) (*SmsApiResponse, error) {
	return postJSONContext(context.Background(), path, payload, phone)
}

func postJSONContext(ctx context.Context, path string, payload map[string]string, phone string) (*SmsApiResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	requestURL, err := buildSMSAPIURL(path)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("序列化请求失败: %w", err)
	}

	client := newHTTPClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}
	applyCommonHeaders(req)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, smsRequestError(err)
	}
	defer resp.Body.Close()

	respBody, err := utils.ReadLimitedBody(resp.Body, maxSMSResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		log.Printf("[SMS] 响应异常 phone=%s path=%s status=%d body_bytes=%d", maskPhone(phone), path, resp.StatusCode, len(respBody))
		return nil, fmt.Errorf("HTTP 状态码异常: %d", resp.StatusCode)
	}

	var apiResp SmsApiResponse
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		return nil, fmt.Errorf("解析响应失败: %w", err)
	}
	log.Printf("[SMS] 响应 phone=%s path=%s status=%d code=%d", maskPhone(phone), path, resp.StatusCode, apiResp.Code)
	if apiResp.Code != 0 {
		return nil, fmt.Errorf("短信服务返回错误码: %d", apiResp.Code)
	}

	return &apiResp, nil
}

// buildSMSAPIURL 拼接短信服务接口地址。
func buildSMSAPIURL(path string) (string, error) {
	baseURL := getSMSAPIBaseURL()
	if baseURL == "" {
		return "", ErrDisabled
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("短信服务地址无效")
	}
	// Only a literal loopback address may use HTTP, for a local trusted gateway/tests.
	loopback := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback != nil && loopback.IsLoopback()) {
		return "", fmt.Errorf("短信服务必须使用 HTTPS 或本机回环地址")
	}
	return strings.TrimRight(baseURL, "/") + path, nil
}

// Enabled reports whether an operator explicitly configured a valid gateway.
func Enabled() bool { _, err := buildSMSAPIURL("/api/sms/send"); return err == nil }

// getSMSAPIBaseURL 读取短信服务基础地址。
func getSMSAPIBaseURL() string {
	return strings.TrimSpace(os.Getenv("CAIYUN_SMS_API_BASE_URL"))
}

func getSMSAPIToken() string {
	if value := strings.TrimSpace(os.Getenv("CAIYUN_SMS_API_TOKEN")); value != "" {
		return value
	}
	return ""
}

func applyCommonHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json")
	if token := getSMSAPIToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

// net/url errors contain the request URL (including the status phone path).
func smsRequestError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return fmt.Errorf("短信服务请求失败: %w", err)
}

func maskPhone(phone string) string {
	return utils.MaskPhone(phone)
}

func responseDataKeys(data map[string]interface{}) string {
	if len(data) == 0 {
		return ""
	}
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	return strings.Join(keys, ",")
}

func numberFromSMSData(value interface{}) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return 0, false
		}
		var n json.Number = json.Number(v)
		parsed, err := n.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}
