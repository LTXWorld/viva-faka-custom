package service

import (
	"strings"
	"testing"

	"github.com/dujiao-next/internal/constants"
)

func TestNormalizeCardRedeemURL(t *testing.T) {
	tests := []struct {
		name    string
		raw     interface{}
		want    string
		wantErr bool
	}{
		{name: "empty", raw: "  ", want: ""},
		{name: "valid https", raw: " https://gptchongzhi.cc.cd/ ", want: "https://gptchongzhi.cc.cd/"},
		{name: "http is rejected", raw: "http://gptchongzhi.cc.cd/", wantErr: true},
		{name: "relative url is rejected", raw: "/redeem", wantErr: true},
		{name: "non string is rejected", raw: true, wantErr: true},
		{name: "credentials are rejected", raw: "https://user:secret@example.com/", wantErr: true},
		{name: "empty hostname is rejected", raw: "https://:443/", wantErr: true},
		{name: "script URL is rejected", raw: "javascript:alert(1)", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeCardRedeemURL(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NormalizeCardRedeemURL() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("NormalizeCardRedeemURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNormalizeCardRedeemRules(t *testing.T) {
	tests := []struct {
		name    string
		raw     interface{}
		wantErr bool
	}{
		{name: "missing"},
		{name: "nil slice", raw: []CardRedeemRule(nil)},
		{name: "empty list", raw: []interface{}{}},
		{name: "overlapping prefixes", raw: []CardRedeemRule{{Prefix: "A", URL: "https://example.com/a"}, {Prefix: "AB", URL: "https://example.com/b"}}},
		{name: "duplicate prefix ignores case and space", raw: []CardRedeemRule{{Prefix: " A ", URL: "https://example.com"}, {Prefix: "a", URL: "https://example.org"}}, wantErr: true},
		{name: "blank prefix", raw: []CardRedeemRule{{Prefix: " ", URL: "https://example.com"}}, wantErr: true},
		{name: "whitespace in prefix", raw: []CardRedeemRule{{Prefix: "A B", URL: "https://example.com"}}, wantErr: true},
		{name: "control in prefix", raw: []CardRedeemRule{{Prefix: "A\x00", URL: "https://example.com"}}, wantErr: true},
		{name: "prefix too long", raw: []CardRedeemRule{{Prefix: strings.Repeat("A", 129), URL: "https://example.com"}}, wantErr: true},
		{name: "empty URL", raw: []CardRedeemRule{{Prefix: "A"}}, wantErr: true},
		{name: "http URL", raw: []CardRedeemRule{{Prefix: "A", URL: "http://example.com"}}, wantErr: true},
		{name: "object instead of list", raw: map[string]interface{}{"prefix": "A", "url": "https://example.com"}, wantErr: true},
		{name: "wrong field type", raw: []interface{}{map[string]interface{}{"prefix": 1, "url": "https://example.com"}}, wantErr: true},
		{name: "null row", raw: []interface{}{nil}, wantErr: true},
		{name: "too many rules", raw: make([]CardRedeemRule, 101), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules, err := NormalizeCardRedeemRules(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NormalizeCardRedeemRules() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && rules == nil {
				t.Fatal("empty rules should be a JSON array, not null")
			}
		})
	}
}

func TestNormalizeSiteConfigCardRedeemRules(t *testing.T) {
	config := map[string]interface{}{
		constants.SettingFieldCardRedeemURL: "invalid retired URL",
		constants.SettingFieldCardRedeemRules: []interface{}{
			map[string]interface{}{"prefix": " A ", "url": " https://example.com/redeem "},
		},
	}
	if err := NormalizeSiteConfig(config); err != nil {
		t.Fatal(err)
	}
	if _, exists := config[constants.SettingFieldCardRedeemURL]; exists {
		t.Fatal("legacy global URL must be removed without changing prefix rules")
	}
	rules := config[constants.SettingFieldCardRedeemRules].([]CardRedeemRule)
	if len(rules) != 1 || rules[0].Prefix != "A" || rules[0].URL != "https://example.com/redeem" {
		t.Fatalf("unexpected normalized rules: %#v", rules)
	}
}

func TestNormalizeSiteConfig(t *testing.T) {
	config := map[string]interface{}{
		constants.SettingFieldCardRedeemURL: " https://gptchongzhi.cc.cd/redeem ",
	}
	if err := NormalizeSiteConfig(config); err != nil {
		t.Fatalf("NormalizeSiteConfig() error = %v", err)
	}
	if _, exists := config[constants.SettingFieldCardRedeemURL]; exists {
		t.Fatal("legacy global URL must be removed")
	}
	if got := config[constants.SettingFieldCardRedeemRules].([]CardRedeemRule); len(got) != 2 || got[0].Prefix != "BBL" || got[1].Prefix != "PLUS" {
		t.Fatalf("missing rules should preserve existing providers: %#v", got)
	}
}

func TestNormalizeGPTResetCardNotice(t *testing.T) {
	t.Run("nil returns disabled default", func(t *testing.T) {
		got, err := NormalizeGPTResetCardNotice(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Enabled || got.Status != "upcoming" {
			t.Fatalf("unexpected default notice: %#v", got)
		}
	})

	t.Run("enabled requires title", func(t *testing.T) {
		_, err := NormalizeGPTResetCardNotice(map[string]interface{}{
			"enabled": true,
			"status":  "upcoming",
			"title":   "   ",
		})
		if err == nil {
			t.Fatal("expected error when enabled without title")
		}
	})

	t.Run("rejects invalid expected_date", func(t *testing.T) {
		_, err := NormalizeGPTResetCardNotice(map[string]interface{}{
			"enabled":       true,
			"status":        "upcoming",
			"title":         "Tibo 预告重置卡",
			"expected_date": "2026/12/28",
		})
		if err == nil {
			t.Fatal("expected error for invalid expected_date format")
		}
	})

	t.Run("normalizes valid payload and auto fills updated_at", func(t *testing.T) {
		got, err := NormalizeGPTResetCardNotice(map[string]interface{}{
			"enabled":       true,
			"status":        "UNKNOWN",
			"title":         "  Tibo 预告近期发放重置卡  ",
			"expected_date": " 2026-12-28 ",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !got.Enabled || got.Status != "info" || got.Title != "Tibo 预告近期发放重置卡" {
			t.Fatalf("unexpected normalized notice: %#v", got)
		}
		if got.ExpectedDate != "2026-12-28" {
			t.Fatalf("unexpected expected_date: %q", got.ExpectedDate)
		}
		if got.UpdatedAt == "" {
			t.Fatal("expected updated_at to be populated automatically")
		}
	})

	t.Run("site config normalizes gpt_reset_card_notice", func(t *testing.T) {
		config := map[string]interface{}{
			constants.SettingFieldGPTResetCardNotice: map[string]interface{}{
				"enabled":       true,
				"status":        "upcoming",
				"title":         "官方预告近期发重置卡",
				"expected_date": "2026-12-28",
				"updated_at":    "2026-12-23T15:00:00+08:00",
			},
		}
		if err := NormalizeSiteConfig(config); err != nil {
			t.Fatalf("NormalizeSiteConfig() error = %v", err)
		}
		got, ok := config[constants.SettingFieldGPTResetCardNotice].(GPTResetCardNotice)
		if !ok || !got.Enabled || got.Status != "upcoming" || got.ExpectedDate != "2026-12-28" || got.UpdatedAt != "2026-12-23T07:00:00Z" {
			t.Fatalf("unexpected notice in site config: %#v", config[constants.SettingFieldGPTResetCardNotice])
		}
	})
}
