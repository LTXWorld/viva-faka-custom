package models

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestJSONTypesScanSupportsBytesAndString(t *testing.T) {
	t.Run("JSON from string and bytes", func(t *testing.T) {
		var fromStr JSON
		if err := fromStr.Scan(`{"vault_api_token":"tok_123","vault_sync_enabled":true}`); err != nil {
			t.Fatalf("JSON.Scan(string) failed: %v", err)
		}
		if fromStr["vault_api_token"] != "tok_123" || fromStr["vault_sync_enabled"] != true {
			t.Fatalf("unexpected JSON from string: %#v", fromStr)
		}

		var fromBytes JSON
		if err := fromBytes.Scan([]byte(`{"platform_fee_rate":"0.00"}`)); err != nil {
			t.Fatalf("JSON.Scan([]byte) failed: %v", err)
		}
		if fromBytes["platform_fee_rate"] != "0.00" {
			t.Fatalf("unexpected JSON from bytes: %#v", fromBytes)
		}

		var fromEmpty JSON
		if err := fromEmpty.Scan(""); err != nil {
			t.Fatalf("JSON.Scan(empty string) failed: %v", err)
		}
		if fromEmpty == nil || len(fromEmpty) != 0 {
			t.Fatalf("expected empty map for empty string, got: %#v", fromEmpty)
		}
	})

	t.Run("StringArray from string and bytes", func(t *testing.T) {
		var fromStr StringArray
		if err := fromStr.Scan(`["a","b"]`); err != nil {
			t.Fatalf("StringArray.Scan(string) failed: %v", err)
		}
		if len(fromStr) != 2 || fromStr[0] != "a" || fromStr[1] != "b" {
			t.Fatalf("unexpected StringArray from string: %#v", fromStr)
		}

		var fromBytes StringArray
		if err := fromBytes.Scan([]byte(`["c"]`)); err != nil {
			t.Fatalf("StringArray.Scan([]byte) failed: %v", err)
		}
		if len(fromBytes) != 1 || fromBytes[0] != "c" {
			t.Fatalf("unexpected StringArray from bytes: %#v", fromBytes)
		}
	})

	t.Run("UintArray from string and bytes", func(t *testing.T) {
		var fromStr UintArray
		if err := fromStr.Scan(`[1,2,3]`); err != nil {
			t.Fatalf("UintArray.Scan(string) failed: %v", err)
		}
		if len(fromStr) != 3 || fromStr[0] != 1 || fromStr[2] != 3 {
			t.Fatalf("unexpected UintArray from string: %#v", fromStr)
		}
	})

	t.Run("WholesalePriceTiers from string and bytes", func(t *testing.T) {
		var fromStr WholesalePriceTiers
		if err := fromStr.Scan(`[{"min_quantity":5,"unit_price":"9.90"}]`); err != nil {
			t.Fatalf("WholesalePriceTiers.Scan(string) failed: %v", err)
		}
		if len(fromStr) != 1 || fromStr[0].MinQuantity != 5 || fromStr[0].UnitPrice.String() != "9.90" {
			t.Fatalf("unexpected WholesalePriceTiers from string: %#v", fromStr)
		}
	})
}

func TestSettingJSONScanFromSQLiteTextColumn(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	if err := db.AutoMigrate(&Setting{}); err != nil {
		t.Fatalf("automigrate failed: %v", err)
	}

	raw := `{"platform_fee_rate":"0.00","channel_fee_rates":{"1":"1.58"},"vault_api_token":"secret_tok","vault_sync_enabled":true}`
	if err := db.Exec(`INSERT INTO settings (key, value_json) VALUES (?, CAST(? AS TEXT))`, "card_secret_batch_profit_config", raw).Error; err != nil {
		t.Fatalf("insert text json failed: %v", err)
	}

	var got Setting
	if err := db.Where("key = ?", "card_secret_batch_profit_config").First(&got).Error; err != nil {
		t.Fatalf("query setting failed: %v", err)
	}
	if got.ValueJSON == nil {
		t.Fatalf("expected non-nil ValueJSON when reading SQLite TEXT")
	}
	if got.ValueJSON["vault_api_token"] != "secret_tok" {
		t.Fatalf("expected vault_api_token to be preserved, got: %#v", got.ValueJSON)
	}
	if got.ValueJSON["vault_sync_enabled"] != true {
		t.Fatalf("expected vault_sync_enabled=true, got: %#v", got.ValueJSON)
	}
}
