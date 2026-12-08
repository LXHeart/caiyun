package middleware

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"caiyun/internal/models"
	"github.com/gin-gonic/gin"
)

func TestQRAuditRetainsMetadataWithoutCopyingLoginPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Capture what the middleware enqueues, before any persistence/redaction.
	w := &asyncAuditWriter{ch: make(chan *models.AuditLog, 1)}
	globalAuditWriterMu.Lock()
	previous := globalAuditWriter
	globalAuditWriter = w
	globalAuditWriterMu.Unlock()
	t.Cleanup(func() {
		globalAuditWriterMu.Lock()
		globalAuditWriter = previous
		globalAuditWriterMu.Unlock()
	})
	for _, path := range []string{"/api/accounts/qr", "/api/v1/accounts/qr", "/api/v1/accounts/qr/fixture/poll", "/api/v1/accounts/qr/fixture/cancel"} {
		r := gin.New()
		r.Use(AuditMiddleware(nil))
		r.POST(path, func(c *gin.Context) {
			body, _ := io.ReadAll(c.Request.Body)
			if !strings.Contains(string(body), "fixture-private-phone") {
				t.Error("request body lost")
			}
			c.JSON(200, gin.H{"image": "data:image/png;base64,fixture-private-QR-ticket", "status": "waiting"})
		})
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"phone":"fixture-private-phone"}`))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		r.ServeHTTP(response, req)
		if response.Code != 200 || !strings.Contains(response.Body.String(), "fixture-private-QR-ticket") {
			t.Fatal("response damaged")
		}
		select {
		case logged := <-w.ch:
			if logged.Path != path || logged.StatusCode != 200 || logged.RequestData != "" || logged.ResponseData != "" {
				t.Fatal("QR audit lost metadata or captured private body")
			}
		default:
			t.Fatal("QR metadata audit missing")
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/api/v1/accounts", nil)
	if !shouldCaptureAuditBody(c) {
		t.Fatal("unrelated account auditing changed")
	}
}
