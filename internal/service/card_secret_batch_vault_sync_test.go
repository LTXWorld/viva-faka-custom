package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"

	"github.com/shopspring/decimal"
)

func TestSyncBatchProfitToVaultAndAutoSync(t *testing.T) {
	db := setupBatchProfitTestDB(t)

	product := &models.Product{
		CategoryID:      1,
		Slug:            "chatgpt-plus-vault-test",
		TitleJSON:       models.JSON{"zh-CN": "ChatGPT Plus 月卡"},
		PriceAmount:     models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		PurchaseType:    constants.ProductPurchaseGuest,
		FulfillmentType: constants.FulfillmentTypeAuto,
		IsActive:        true,
	}
	if err := db.Create(product).Error; err != nil {
		t.Fatalf("create product failed: %v", err)
	}
	sku := &models.ProductSKU{
		ProductID:   product.ID,
		SKUCode:     "PLUS-1M",
		PriceAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		IsActive:    true,
	}
	if err := db.Create(sku).Error; err != nil {
		t.Fatalf("create sku failed: %v", err)
	}

	settingSvc := NewSettingService(repository.NewSettingRepository(db))
	cardSecretSvc := NewCardSecretService(
		repository.NewCardSecretRepository(db),
		repository.NewCardSecretBatchRepository(db),
		repository.NewProductRepository(db),
		repository.NewProductSKURepository(db),
	)
	cardSecretSvc.SetOrderRepository(repository.NewOrderRepository(db))
	cardSecretSvc.SetSettingService(settingSvc)

	batch, _, err := cardSecretSvc.CreateCardSecretBatch(CreateCardSecretBatchInput{
		ProductID: product.ID,
		SKUID:     sku.ID,
		Secrets:   []string{"CARD-V1", "CARD-V2"},
		BatchNo:   "B-VAULT-001",
		UnitCost:  decimal.NewFromInt(100),
		Source:    constants.CardSecretSourceManual,
	})
	if err != nil {
		t.Fatalf("create batch failed: %v", err)
	}

	// 1. 未配置 token 时报错
	if _, err := cardSecretSvc.SyncBatchProfitToVault(context.Background(), batch.ID); !errors.Is(err, ErrVaultSyncNotConfigured) {
		t.Fatalf("expected ErrVaultSyncNotConfigured, got %v", err)
	}

	// 配置小金库同步（开启自动同步）
	enabled := true
	endpoint := "https://vault.example.test/api/integrations/viva/batch-profit"
	token := "secret-vault-token-123"
	subCat := "Viva小铺"
	account := "微信支付"
	updatedSetting, err := settingSvc.UpdateCardSecretBatchProfitSettingWithVault(UpdateCardSecretBatchProfitSettingInput{
		VaultSyncEnabled: &enabled,
		VaultEndpointURL: &endpoint,
		VaultAPIToken:    &token,
		VaultSubCategory: &subCat,
		VaultAccount:     &account,
	})
	if err != nil {
		t.Fatalf("update setting failed: %v", err)
	}
	if !updatedSetting.HasVaultAPIToken || !updatedSetting.VaultSyncEnabled {
		t.Fatalf("expected token configured and sync enabled: %+v", updatedSetting)
	}

	// 2. 尚未售出（real_profit = -200 <= 0）时跳过同步
	var received []vaultBatchProfitRequest
	var authHeaders []string
	callCount := 0
	cardSecretSvc.SetVaultHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			callCount++
			authHeaders = append(authHeaders, req.Header.Get("Authorization"))
			body, _ := io.ReadAll(req.Body)
			var payload vaultBatchProfitRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("unmarshal payload failed: %v", err)
			}
			received = append(received, payload)
			action := "created"
			if callCount > 1 {
				action = "updated"
			}
			respJSON := `{"action":"` + action + `","transaction":{"id":"tx-vault-001"}}`
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader(respJSON)),
				Header:     make(http.Header),
			}, nil
		}),
	})

	skipRes, err := cardSecretSvc.SyncBatchProfitToVault(context.Background(), batch.ID)
	if err != nil {
		t.Fatalf("expected skip without error, got %v", err)
	}
	if skipRes.Action != "skipped" || len(received) != 0 {
		t.Fatalf("expected skipped with 0 HTTP calls, got action=%s calls=%d", skipRes.Action, len(received))
	}

	// 3. 模拟两张卡密私下售出（每张 130 元，0 手续费，总成本 200 元 => 净利润 60.00）并触发售罄自动同步
	saleAmt := models.NewMoneyFromDecimal(decimal.NewFromInt(130))
	now := time.Now()
	if err := db.Model(&models.CardSecret{}).
		Where("batch_id = ?", batch.ID).
		Updates(map[string]interface{}{
			"status":              models.CardSecretStatusUsed,
			"used_at":             now,
			"offline_sale_amount": saleAmt,
		}).Error; err != nil {
		t.Fatalf("mark secrets sold failed: %v", err)
	}

	cardSecretSvc.CheckAndNotifySoldOutBatches([]uint{batch.ID})
	if len(received) != 1 {
		t.Fatalf("expected 1 auto sync call on sold out, got %d", len(received))
	}
	if authHeaders[0] != "Bearer secret-vault-token-123" {
		t.Fatalf("unexpected auth header: %s", authHeaders[0])
	}
	if received[0].ExternalID != "viva_batch:1" || received[0].Amount != 60 || received[0].SubCategory != "Viva小铺" || received[0].Account != "微信支付" {
		t.Fatalf("unexpected payload: %+v", received[0])
	}
	if !strings.Contains(received[0].Note, "B-VAULT-001") {
		t.Fatalf("expected batch no in note, got %q", received[0].Note)
	}

	// 校验落库状态
	reloaded, err := repository.NewCardSecretBatchRepository(db).GetByID(batch.ID)
	if err != nil || reloaded == nil {
		t.Fatalf("reload batch failed: %v", err)
	}
	if reloaded.VaultSyncedAt == nil || reloaded.VaultSyncedAmount == nil || reloaded.VaultSyncedAmount.String() != "60.00" || reloaded.VaultTransactionID != "tx-vault-001" {
		t.Fatalf("unexpected saved vault sync state: %+v", reloaded)
	}

	// 4. 修改成本后再手动同步，应触发 updated 并更新金额（单张成本改为 95 => 成本 190 => 净利润 70.00）
	newCost := decimal.NewFromInt(95)
	if _, err := cardSecretSvc.UpdateCardSecretBatch(UpdateCardSecretBatchInput{
		BatchID:  batch.ID,
		UnitCost: &newCost,
	}); err != nil {
		t.Fatalf("update batch cost failed: %v", err)
	}
	updateRes, err := cardSecretSvc.SyncBatchProfitToVault(context.Background(), batch.ID)
	if err != nil {
		t.Fatalf("manual re-sync failed: %v", err)
	}
	if updateRes.Action != "updated" || updateRes.Amount.String() != "70.00" {
		t.Fatalf("unexpected update result: %+v", updateRes)
	}
	if len(received) != 2 || received[1].Amount != 70 {
		t.Fatalf("expected 2nd payload amount=70, got %+v", received)
	}
}
