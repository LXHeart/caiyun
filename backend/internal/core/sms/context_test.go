package sms

import (
	"context"
	"errors"
	"testing"
)

func TestSMSContextAPIsStopBeforeNetworkWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c := NewOfficialClient()
	if err := c.Send(ctx, "13800138000", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := c.Captcha(ctx, "13800138000"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := c.Verify(ctx, "13800138000", "123456"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := SolveSlideContext(ctx, "puzzle", "picture"); !errors.Is(err, context.Canceled) {
		t.Fatalf("SolveSlideContext() error = %v, want context.Canceled", err)
	}
}
