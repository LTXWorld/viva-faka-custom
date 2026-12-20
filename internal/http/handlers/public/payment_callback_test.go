package public

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPaymentCallbackRejectUnknownPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/callback", strings.NewReader(`{"payment_id":1,"status":"success"}`))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req

	h := &Handler{}
	h.PaymentCallback(c)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, w.Code)
	}
}

func TestPaymentCallbackEmptyProbeReturnsNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/payments/callback", nil)

	h := &Handler{}
	h.PaymentCallback(c)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, w.Code)
	}
}

func TestInspectEmptyCallbackProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name         string
		method       string
		target       string
		body         string
		wantEmpty    bool
		wantBodySize int
	}{
		{
			name:         "empty GET probe",
			method:       http.MethodGet,
			target:       "/api/v1/payments/callback",
			wantEmpty:    true,
			wantBodySize: 0,
		},
		{
			name:         "whitespace POST probe",
			method:       http.MethodPost,
			target:       "/api/v1/payments/callback",
			body:         " \n\t",
			wantEmpty:    true,
			wantBodySize: 3,
		},
		{
			name:         "GET with query is not empty probe",
			method:       http.MethodGet,
			target:       "/api/v1/payments/callback?foo=bar",
			wantEmpty:    false,
			wantBodySize: 0,
		},
		{
			name:         "POST with payload is not empty probe",
			method:       http.MethodPost,
			target:       "/api/v1/payments/callback",
			body:         `{"a":1}`,
			wantEmpty:    false,
			wantBodySize: 7,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			var bodyReader io.Reader
			if tt.body != "" {
				bodyReader = strings.NewReader(tt.body)
			}
			c.Request = httptest.NewRequest(tt.method, tt.target, bodyReader)

			gotEmpty, gotSize := inspectEmptyCallbackProbe(c)
			if gotEmpty != tt.wantEmpty || gotSize != tt.wantBodySize {
				t.Fatalf("inspectEmptyCallbackProbe() = (%v, %d), want (%v, %d)", gotEmpty, gotSize, tt.wantEmpty, tt.wantBodySize)
			}
			if tt.body != "" {
				reread, err := io.ReadAll(c.Request.Body)
				if err != nil {
					t.Fatalf("reread body failed: %v", err)
				}
				if string(reread) != tt.body {
					t.Fatalf("expected restored body %q, got %q", tt.body, string(reread))
				}
			}
		})
	}
}

func TestAppendPaymentCallbackAlertContext(t *testing.T) {
	got := appendPaymentCallbackAlertContext("支付回调请求无法匹配已支持的回调格式", "POST", "/api/v1/payments/callback", "69.63.211.205")
	want := "支付回调请求无法匹配已支持的回调格式（请求：POST /api/v1/payments/callback，来源IP：69.63.211.205）"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	gotNoIP := appendPaymentCallbackAlertContext("支付回调请求无法匹配已支持的回调格式", "GET", "/api/v1/payments/callback", "")
	wantNoIP := "支付回调请求无法匹配已支持的回调格式（请求：GET /api/v1/payments/callback）"
	if gotNoIP != wantNoIP {
		t.Fatalf("got %q, want %q", gotNoIP, wantNoIP)
	}
}
