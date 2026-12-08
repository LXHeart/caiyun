package sms

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSMSHasNoImplicitExternalService(t *testing.T) {
	t.Setenv("CAIYUN_SMS_API_BASE_URL", "")
	if getSMSAPIBaseURL() != "" {
		t.Fatal("unconfigured service silently selects an external gateway")
	}
	// No network request is possible after the configuration check above.
	if _, err := SolveSlideContext(context.Background(), "puzzle", "picture"); err == nil {
		t.Fatal("unconfigured SMS service did not fail closed")
	}
}

func TestSolverDoesNotForwardImagesAcrossRedirect(t *testing.T) {
	forwarded := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded++
		w.Write([]byte(`{"code":0,"data":{"authorization":"fixture"}}`))
	}))
	defer target.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer gateway.Close()
	t.Setenv("CAIYUN_SMS_API_BASE_URL", gateway.URL)
	_, err := SolveSlideContext(context.Background(), "puzzle", "picture")
	if err == nil || forwarded != 0 {
		t.Fatalf("SMS redirect forwarded OTP: calls=%d error=%v", forwarded, err)
	}
}

func TestSMSDoesNotReuseGeneralAPIToken(t *testing.T) {
	t.Setenv("CAIYUN_SMS_API_TOKEN", "")
	t.Setenv("DEFAULT_API_TOKEN", "unrelated-fixture-secret")
	if getSMSAPIToken() != "" {
		t.Fatal("SMS service inherits unrelated application token")
	}
}

func TestSMSTLSCertificateCannotBeBypassed(t *testing.T) {
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(`{"code":0,"data":{"task_id":"fixture"}}`))
	}))
	defer server.Close()
	t.Setenv("CAIYUN_SMS_API_BASE_URL", server.URL)
	t.Setenv("CAIYUN_SMS_INSECURE_SKIP_VERIFY", "true")
	if _, err := SolveSlideContext(context.Background(), "puzzle", "picture"); err == nil || calls != 0 {
		t.Fatalf("untrusted TLS gateway accepted: calls=%d error=%v", calls, err)
	}
}
