package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dujiao-next/internal/config"
	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func setupBatchProfitTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:card_secret_batch_profit_test_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	if err := db.AutoMigrate(
		&models.Setting{},
		&models.Product{},
		&models.ProductSKU{},
		&models.CardSecretBatch{},
		&models.CardSecret{},
		&models.Order{},
		&models.OrderItem{},
		&models.Payment{},
		&models.Fulfillment{},
		&models.NotificationLog{},
	); err != nil {
		t.Fatalf("auto migrate failed: %v", err)
	}
	models.DB = db
	return db
}

func TestCardSecretBatchProfitCalculationAndSettings(t *testing.T) {
	db := setupBatchProfitTestDB(t)

	product := &models.Product{
		CategoryID:      1,
		Slug:            "chatgpt-plus-card",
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
		SKUCode:     models.DefaultSKUCode,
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

	// 验证默认手续费率为 0.00%（自营无手续费优先，第三方按渠道或默认值配置）
	defaultSetting, err := settingSvc.GetCardSecretBatchProfitSetting()
	if err != nil {
		t.Fatalf("get default profit setting failed: %v", err)
	}
	if defaultSetting.PlatformFeeRate.String() != "0.00" {
		t.Fatalf("expected default fee rate 0.00, got %s", defaultSetting.PlatformFeeRate.String())
	}
	// 设置默认费率为 1.58% 以验证原有费率核算链路
	if _, err := settingSvc.UpdateCardSecretBatchProfitSetting(decimal.RequireFromString("1.58")); err != nil {
		t.Fatalf("set 1.58 fee rate failed: %v", err)
	}

	// 创建一个 3 张卡密的批次，单张成本 100.00 -> 总成本 300.00
	batch, created, err := cardSecretSvc.CreateCardSecretBatch(CreateCardSecretBatchInput{
		ProductID: product.ID,
		SKUID:     sku.ID,
		Secrets:   []string{"CODE-1", "CODE-2", "CODE-3"},
		BatchNo:   "BATCH-PROFIT-001",
		UnitCost:  decimal.NewFromInt(100),
		Note:      "首批进货",
	})
	if err != nil || created != 3 {
		t.Fatalf("create batch failed: err=%v created=%d", err, created)
	}

	now := time.Now()
	// 订单 1：买 2 张，原价 260，优惠 20，实付 240，无退款
	order1 := &models.Order{
		OrderNo:        "ORD-1",
		Status:         constants.OrderStatusCompleted,
		Currency:       "CNY",
		OriginalAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(260)),
		DiscountAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(20)),
		TotalAmount:    models.NewMoneyFromDecimal(decimal.NewFromInt(240)),
		PaidAt:         &now,
	}
	if err := db.Create(order1).Error; err != nil {
		t.Fatalf("create order1 failed: %v", err)
	}
	if err := db.Create(&models.OrderItem{
		OrderID:            order1.ID,
		ProductID:          product.ID,
		SKUID:              sku.ID,
		TitleJSON:          product.TitleJSON,
		OriginalUnitPrice:  models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		UnitPrice:          models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		Quantity:           2,
		OriginalTotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(260)),
		TotalPrice:         models.NewMoneyFromDecimal(decimal.NewFromInt(260)),
		CouponDiscount:     models.NewMoneyFromDecimal(decimal.NewFromInt(20)),
		FulfillmentType:    constants.FulfillmentTypeAuto,
	}).Error; err != nil {
		t.Fatalf("create order1 item failed: %v", err)
	}

	// 订单 2：买 1 张，原价 130，实付 130，部分退款 10
	order2 := &models.Order{
		OrderNo:        "ORD-2",
		Status:         constants.OrderStatusPartiallyRefunded,
		Currency:       "CNY",
		OriginalAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		TotalAmount:    models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		RefundedAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(10)),
		PaidAt:         &now,
	}
	if err := db.Create(order2).Error; err != nil {
		t.Fatalf("create order2 failed: %v", err)
	}
	if err := db.Create(&models.OrderItem{
		OrderID:            order2.ID,
		ProductID:          product.ID,
		SKUID:              sku.ID,
		TitleJSON:          product.TitleJSON,
		OriginalUnitPrice:  models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		UnitPrice:          models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		Quantity:           1,
		OriginalTotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		TotalPrice:         models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		FulfillmentType:    constants.FulfillmentTypeAuto,
	}).Error; err != nil {
		t.Fatalf("create order2 item failed: %v", err)
	}

	var secrets []models.CardSecret
	if err := db.Where("batch_id = ?", batch.ID).Order("id asc").Find(&secrets).Error; err != nil {
		t.Fatalf("list secrets failed: %v", err)
	}
	secretRepo := repository.NewCardSecretRepository(db)
	if _, err := secretRepo.MarkUsed([]uint{secrets[0].ID, secrets[1].ID}, order1.ID, now); err != nil {
		t.Fatalf("mark order1 used failed: %v", err)
	}
	if _, err := secretRepo.MarkUsed([]uint{secrets[2].ID}, order2.ID, now); err != nil {
		t.Fatalf("mark order2 used failed: %v", err)
	}

	items, overview, total, err := cardSecretSvc.ListBatchProfits(CardSecretBatchProfitListInput{
		Page:     1,
		PageSize: 20,
	})
	if err != nil {
		t.Fatalf("list batch profits failed: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("expected 1 batch, got total=%d len=%d", total, len(items))
	}

	got := items[0]
	// 原价 = 260 + 130 = 390.00
	// 优惠 = 20.00
	// 实付 = 240 + 130 = 370.00
	// 退款 = 10.00
	// 有效实收 = 370 - 10 = 360.00
	// 平台手续费 = 370 * 1.58% = 5.846 -> 5.85
	// 总成本 = 100 * 3 = 300.00
	// 真实净利润 = 360 - 5.85 - 300 = 54.15
	if got.TotalCost.String() != "300.00" {
		t.Fatalf("expected total_cost 300.00, got %s", got.TotalCost.String())
	}
	if got.GrossAmount.String() != "390.00" {
		t.Fatalf("expected gross_amount 390.00, got %s", got.GrossAmount.String())
	}
	if got.DiscountAmount.String() != "20.00" {
		t.Fatalf("expected discount_amount 20.00, got %s", got.DiscountAmount.String())
	}
	if got.PaidAmount.String() != "370.00" {
		t.Fatalf("expected paid_amount 370.00, got %s", got.PaidAmount.String())
	}
	if got.RefundedAmount.String() != "10.00" {
		t.Fatalf("expected refunded_amount 10.00, got %s", got.RefundedAmount.String())
	}
	if got.NetRevenue.String() != "360.00" {
		t.Fatalf("expected net_revenue 360.00, got %s", got.NetRevenue.String())
	}
	if got.PlatformFeeAmount.String() != "5.85" {
		t.Fatalf("expected platform_fee_amount 5.85, got %s", got.PlatformFeeAmount.String())
	}
	if got.RealProfit.String() != "54.15" {
		t.Fatalf("expected real_profit 54.15, got %s", got.RealProfit.String())
	}
	if !got.IsSoldOut {
		t.Fatalf("expected batch is_sold_out=true")
	}
	if overview.RealProfit.String() != "54.15" || overview.SoldOutBatches != 1 {
		t.Fatalf("unexpected overview: %+v", overview)
	}

	// 修改单张成本为 90.00 -> 总成本 270.00，真实净利润应变为 84.15
	newCost := decimal.NewFromInt(90)
	updated, err := cardSecretSvc.UpdateCardSecretBatch(UpdateCardSecretBatchInput{
		BatchID:  batch.ID,
		UnitCost: &newCost,
	})
	if err != nil {
		t.Fatalf("update batch cost failed: %v", err)
	}
	if updated.TotalCost.String() != "270.00" || updated.RealProfit.String() != "84.15" {
		t.Fatalf("unexpected updated profit: total_cost=%s real_profit=%s", updated.TotalCost.String(), updated.RealProfit.String())
	}

	// 修改全局手续费率为 2.00% -> 370 * 2% = 7.40，真实净利润 = 360 - 7.40 - 270 = 82.60
	if _, err := settingSvc.UpdateCardSecretBatchProfitSetting(decimal.NewFromInt(2)); err != nil {
		t.Fatalf("update global fee rate failed: %v", err)
	}
	itemsAfterRate, _, _, err := cardSecretSvc.ListBatchProfits(CardSecretBatchProfitListInput{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("relist batch profits failed: %v", err)
	}
	if itemsAfterRate[0].PlatformFeeAmount.String() != "7.40" || itemsAfterRate[0].RealProfit.String() != "82.60" {
		t.Fatalf("unexpected recalc after fee rate update: fee=%s profit=%s",
			itemsAfterRate[0].PlatformFeeAmount.String(), itemsAfterRate[0].RealProfit.String())
	}
}

func TestCardSecretBatchSoldOutTriggersTelegramNotificationOnce(t *testing.T) {
	db := setupBatchProfitTestDB(t)

	product := &models.Product{
		CategoryID:      1,
		Slug:            "gemini-pro-card",
		TitleJSON:       models.JSON{"zh-CN": "Gemini Pro 月卡"},
		PriceAmount:     models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		PurchaseType:    constants.ProductPurchaseGuest,
		FulfillmentType: constants.FulfillmentTypeAuto,
		IsActive:        true,
	}
	if err := db.Create(product).Error; err != nil {
		t.Fatalf("create product failed: %v", err)
	}
	sku := &models.ProductSKU{
		ProductID:   product.ID,
		SKUCode:     models.DefaultSKUCode,
		PriceAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		IsActive:    true,
	}
	if err := db.Create(sku).Error; err != nil {
		t.Fatalf("create sku failed: %v", err)
	}

	settingSvc := NewSettingService(repository.NewSettingRepository(db))
	if _, err := settingSvc.UpdateCardSecretBatchProfitSetting(decimal.RequireFromString("1.58")); err != nil {
		t.Fatalf("set 1.58 fee rate failed: %v", err)
	}
	// 开启通知中心 Telegram 渠道
	tgEnabled := true
	recipients := []string{"123456789"}
	if _, err := settingSvc.PatchNotificationCenterSetting(NotificationCenterSettingPatch{
		Channels: &NotificationChannelsPatch{
			Telegram: &NotificationChannelPatch{
				Enabled:    &tgEnabled,
				Recipients: &recipients,
			},
		},
	}); err != nil {
		t.Fatalf("patch notification center setting failed: %v", err)
	}

	var sentMessages []string
	notifySvc := NewNotificationService(
		settingSvc,
		nil,
		nil, // 无队列模式，同步直发
		nil,
		NewNotificationLogService(repository.NewNotificationLogRepository(db)),
		config.TelegramAuthConfig{BotToken: "test-bot-token"},
	)
	notifySvc.telegramSender.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			var payload map[string]interface{}
			_ = json.Unmarshal(raw, &payload)
			if text, ok := payload["text"].(string); ok {
				sentMessages = append(sentMessages, text)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{}}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	secretRepo := repository.NewCardSecretRepository(db)
	batchRepo := repository.NewCardSecretBatchRepository(db)
	orderRepo := repository.NewOrderRepository(db)
	fulfillmentRepo := repository.NewFulfillmentRepository(db)

	cardSecretSvc := NewCardSecretService(secretRepo, batchRepo, repository.NewProductRepository(db), repository.NewProductSKURepository(db))
	cardSecretSvc.SetOrderRepository(orderRepo)
	cardSecretSvc.SetSettingService(settingSvc)
	cardSecretSvc.SetNotificationService(notifySvc)

	fulfillmentSvc := NewFulfillmentService(orderRepo, fulfillmentRepo, secretRepo, nil, settingSvc, config.EmailConfig{}, nil)
	fulfillmentSvc.SetCardSecretService(cardSecretSvc)

	// 创建 2 张卡密的批次，单张成本 80
	batch, _, err := cardSecretSvc.CreateCardSecretBatch(CreateCardSecretBatchInput{
		ProductID: product.ID,
		SKUID:     sku.ID,
		Secrets:   []string{"GEM-1", "GEM-2"},
		BatchNo:   "BATCH-SOLDOUT-001",
		UnitCost:  decimal.NewFromInt(80),
	})
	if err != nil {
		t.Fatalf("create batch failed: %v", err)
	}

	now := time.Now()
	// 订单 1 消耗第 1 张（未售罄，不应发送通知）
	order1 := &models.Order{
		OrderNo:        "ORD-SO-1",
		Status:         constants.OrderStatusPaid,
		Currency:       "CNY",
		OriginalAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		TotalAmount:    models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		PaidAt:         &now,
	}
	if err := db.Create(order1).Error; err != nil {
		t.Fatalf("create order1 failed: %v", err)
	}
	if err := db.Create(&models.OrderItem{
		OrderID:            order1.ID,
		ProductID:          product.ID,
		SKUID:              sku.ID,
		TitleJSON:          product.TitleJSON,
		OriginalUnitPrice:  models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		UnitPrice:          models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		Quantity:           1,
		OriginalTotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		TotalPrice:         models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		FulfillmentType:    constants.FulfillmentTypeAuto,
	}).Error; err != nil {
		t.Fatalf("create order1 item failed: %v", err)
	}

	if _, err := fulfillmentSvc.CreateAuto(order1.ID); err != nil {
		t.Fatalf("fulfill order1 failed: %v", err)
	}
	if len(sentMessages) != 0 {
		t.Fatalf("expected 0 telegram messages before batch sold out, got %d", len(sentMessages))
	}

	// 订单 2 消耗最后 1 张（批次售罄，应触发 1 条 Telegram 通知）
	order2 := &models.Order{
		OrderNo:        "ORD-SO-2",
		Status:         constants.OrderStatusPaid,
		Currency:       "CNY",
		OriginalAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		DiscountAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(10)),
		TotalAmount:    models.NewMoneyFromDecimal(decimal.NewFromInt(110)),
		PaidAt:         &now,
	}
	if err := db.Create(order2).Error; err != nil {
		t.Fatalf("create order2 failed: %v", err)
	}
	if err := db.Create(&models.OrderItem{
		OrderID:            order2.ID,
		ProductID:          product.ID,
		SKUID:              sku.ID,
		TitleJSON:          product.TitleJSON,
		OriginalUnitPrice:  models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		UnitPrice:          models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		Quantity:           1,
		OriginalTotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		TotalPrice:         models.NewMoneyFromDecimal(decimal.NewFromInt(120)),
		CouponDiscount:     models.NewMoneyFromDecimal(decimal.NewFromInt(10)),
		FulfillmentType:    constants.FulfillmentTypeAuto,
	}).Error; err != nil {
		t.Fatalf("create order2 item failed: %v", err)
	}

	if _, err := fulfillmentSvc.CreateAuto(order2.ID); err != nil {
		t.Fatalf("fulfill order2 failed: %v", err)
	}
	if len(sentMessages) != 1 {
		t.Fatalf("expected 1 telegram message when batch sold out, got %d", len(sentMessages))
	}
	msg := sentMessages[0]
	// 实付 = 120 + 110 = 230.00，手续费 = 230 * 1.58% = 3.63，总成本 = 160.00，真实净利润 = 230 - 3.63 - 160 = 66.37
	for _, want := range []string{"BATCH-SOLDOUT-001", "160.00", "230.00", "3.63", "66.37"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected telegram message to contain %q, got:\n%s", want, msg)
		}
	}

	// 再次检查不会重复发送
	cardSecretSvc.CheckAndNotifySoldOutBatches([]uint{batch.ID})
	if len(sentMessages) != 1 {
		t.Fatalf("expected no duplicate telegram message, got %d", len(sentMessages))
	}
}

func TestCardSecretBatchOfflineSalesAndManualSoldOutNotification(t *testing.T) {
	db := setupBatchProfitTestDB(t)

	product := &models.Product{
		CategoryID:      1,
		Slug:            "chatgpt-offline-mix",
		TitleJSON:       models.JSON{"zh-CN": "ChatGPT Plus 一卡一充"},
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
		SKUCode:     models.DefaultSKUCode,
		PriceAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		IsActive:    true,
	}
	if err := db.Create(sku).Error; err != nil {
		t.Fatalf("create sku failed: %v", err)
	}

	settingSvc := NewSettingService(repository.NewSettingRepository(db))
	if _, err := settingSvc.UpdateCardSecretBatchProfitSetting(decimal.RequireFromString("1.58")); err != nil {
		t.Fatalf("set 1.58 fee rate failed: %v", err)
	}
	tgEnabled := true
	recipients := []string{"123456789"}
	if _, err := settingSvc.PatchNotificationCenterSetting(NotificationCenterSettingPatch{
		Channels: &NotificationChannelsPatch{
			Telegram: &NotificationChannelPatch{
				Enabled:    &tgEnabled,
				Recipients: &recipients,
			},
		},
	}); err != nil {
		t.Fatalf("patch notification center failed: %v", err)
	}

	var sentMessages []string
	notifySvc := NewNotificationService(
		settingSvc,
		nil,
		nil,
		nil,
		NewNotificationLogService(repository.NewNotificationLogRepository(db)),
		config.TelegramAuthConfig{BotToken: "test-bot-token"},
	)
	notifySvc.telegramSender.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			var payload map[string]interface{}
			_ = json.Unmarshal(raw, &payload)
			if text, ok := payload["text"].(string); ok {
				sentMessages = append(sentMessages, text)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{}}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	secretRepo := repository.NewCardSecretRepository(db)
	batchRepo := repository.NewCardSecretBatchRepository(db)
	orderRepo := repository.NewOrderRepository(db)

	cardSecretSvc := NewCardSecretService(secretRepo, batchRepo, repository.NewProductRepository(db), repository.NewProductSKURepository(db))
	cardSecretSvc.SetOrderRepository(orderRepo)
	cardSecretSvc.SetSettingService(settingSvc)
	cardSecretSvc.SetNotificationService(notifySvc)

	// 4 张卡密，单张成本 100 -> 总成本 400
	batch, _, err := cardSecretSvc.CreateCardSecretBatch(CreateCardSecretBatchInput{
		ProductID: product.ID,
		SKUID:     sku.ID,
		Secrets:   []string{"MIX-1", "MIX-2", "MIX-3", "MIX-4"},
		BatchNo:   "BATCH-MIX-001",
		UnitCost:  decimal.NewFromInt(100),
	})
	if err != nil {
		t.Fatalf("create batch failed: %v", err)
	}

	var secrets []models.CardSecret
	if err := db.Where("batch_id = ?", batch.ID).Order("id asc").Find(&secrets).Error; err != nil {
		t.Fatalf("list secrets failed: %v", err)
	}

	// 第 1 张：线上订单实付 130（扣 1.58% 手续费 = 2.05）
	now := time.Now()
	order1 := &models.Order{
		OrderNo:        "ORD-MIX-1",
		Status:         constants.OrderStatusCompleted,
		Currency:       "CNY",
		OriginalAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		TotalAmount:    models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		PaidAt:         &now,
	}
	if err := db.Create(order1).Error; err != nil {
		t.Fatalf("create order1 failed: %v", err)
	}
	if err := db.Create(&models.OrderItem{
		OrderID:            order1.ID,
		ProductID:          product.ID,
		SKUID:              sku.ID,
		TitleJSON:          product.TitleJSON,
		OriginalUnitPrice:  models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		UnitPrice:          models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		Quantity:           1,
		OriginalTotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		TotalPrice:         models.NewMoneyFromDecimal(decimal.NewFromInt(130)),
		FulfillmentType:    constants.FulfillmentTypeAuto,
	}).Error; err != nil {
		t.Fatalf("create order1 item failed: %v", err)
	}
	if _, err := secretRepo.MarkUsed([]uint{secrets[0].ID}, order1.ID, now); err != nil {
		t.Fatalf("mark online secret used failed: %v", err)
	}

	// 第 2 张：历史私下售出，未填 offline_sale_amount -> 默认按 SKU 原价 130.00，0 手续费
	if _, err := cardSecretSvc.UpdateCardSecret(secrets[1].ID, "", models.CardSecretStatusUsed); err != nil {
		t.Fatalf("mark offline default secret used failed: %v", err)
	}

	// 第 3 张：私下优惠价 115.00，0 手续费
	friendPrice := decimal.NewFromInt(115)
	if _, err := cardSecretSvc.UpdateCardSecretWithOfflineSale(secrets[2].ID, "", models.CardSecretStatusUsed, true, &friendPrice); err != nil {
		t.Fatalf("mark offline custom secret used failed: %v", err)
	}
	if len(sentMessages) != 0 {
		t.Fatalf("expected 0 telegram messages before last card sold, got %d", len(sentMessages))
	}

	// 第 4 张：通过可用导出出库并填 0 元免费赠送 -> 批次售罄，触发 1 次 Telegram 通知！
	zeroPrice := decimal.Zero
	if _, err := cardSecretSvc.ExportAvailableCardSecrets(ExportAvailableCardSecretInput{
		ProductID:         product.ID,
		SKUID:             sku.ID,
		BatchID:           batch.ID,
		Limit:             1,
		Format:            constants.ExportFormatTXT,
		DeleteAfterExport: false,
		OfflineSaleAmount: &zeroPrice,
	}); err != nil {
		t.Fatalf("export available secret failed: %v", err)
	}

	if len(sentMessages) != 1 {
		t.Fatalf("expected 1 telegram notification after manual/export sold out, got %d", len(sentMessages))
	}

	items, overview, _, err := cardSecretSvc.ListBatchProfits(CardSecretBatchProfitListInput{Page: 1, PageSize: 10})
	if err != nil || len(items) != 1 {
		t.Fatalf("list batch profits failed: err=%v len=%d", err, len(items))
	}
	got := items[0]
	// 线上实付 = 130.00，手续费 = 130 * 1.58% = 2.05
	// 私下实收 = 130.00 (默认原价) + 115.00 (朋友价) + 0.00 (免费赠送) = 245.00（3张，0手续费）
	// 有效实收 = 130 + 245 = 375.00
	// 总成本 = 400.00
	// 真实净利润 = 375.00 - 2.05 - 400.00 = -27.05
	if got.OfflineSoldCount != 3 || got.OfflineRevenue.String() != "245.00" {
		t.Fatalf("unexpected offline stats: count=%d rev=%s", got.OfflineSoldCount, got.OfflineRevenue.String())
	}
	if got.PaidAmount.String() != "130.00" || got.PlatformFeeAmount.String() != "2.05" {
		t.Fatalf("unexpected online/fee stats: paid=%s fee=%s", got.PaidAmount.String(), got.PlatformFeeAmount.String())
	}
	if got.NetRevenue.String() != "375.00" || got.RealProfit.String() != "-27.05" {
		t.Fatalf("unexpected net/profit: net=%s profit=%s", got.NetRevenue.String(), got.RealProfit.String())
	}
	if overview.OfflineSoldCards != 3 || overview.OfflineRevenue.String() != "245.00" {
		t.Fatalf("unexpected overview offline stats: %+v", overview)
	}
	for _, want := range []string{"BATCH-MIX-001", "245.00", "2.05", "-27.05"} {
		if !strings.Contains(sentMessages[0], want) {
			t.Fatalf("expected telegram message to contain %q, got:\n%s", want, sentMessages[0])
		}
	}
}

func TestCardSecretBatchProfitPerChannelFeeRates(t *testing.T) {
	db := setupBatchProfitTestDB(t)

	product := &models.Product{
		CategoryID:      1,
		Slug:            "chatgpt-plus-channel-fee",
		TitleJSON:       models.JSON{"zh-CN": "ChatGPT Plus 月卡"},
		PriceAmount:     models.NewMoneyFromDecimal(decimal.NewFromInt(129)),
		PurchaseType:    constants.ProductPurchaseGuest,
		FulfillmentType: constants.FulfillmentTypeAuto,
		IsActive:        true,
	}
	if err := db.Create(product).Error; err != nil {
		t.Fatalf("create product failed: %v", err)
	}
	sku := &models.ProductSKU{
		ProductID:   product.ID,
		SKUCode:     models.DefaultSKUCode,
		PriceAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(129)),
		IsActive:    true,
	}
	if err := db.Create(sku).Error; err != nil {
		t.Fatalf("create sku failed: %v", err)
	}

	settingSvc := NewSettingService(repository.NewSettingRepository(db))
	secretRepo := repository.NewCardSecretRepository(db)
	batchRepo := repository.NewCardSecretBatchRepository(db)
	orderRepo := repository.NewOrderRepository(db)
	paymentRepo := repository.NewPaymentRepository(db)

	cardSecretSvc := NewCardSecretService(secretRepo, batchRepo, repository.NewProductRepository(db), repository.NewProductSKURepository(db))
	cardSecretSvc.SetOrderRepository(orderRepo)
	cardSecretSvc.SetPaymentRepository(paymentRepo)
	cardSecretSvc.SetSettingService(settingSvc)

	// 配置：默认费率 0.00%，渠道 1（第三方 KPay）= 1.58%，渠道 2（自营安卓无手续费）= 0.00%
	defaultZero := decimal.Zero
	channelRates := map[uint]decimal.Decimal{
		1: decimal.RequireFromString("1.58"),
		2: decimal.Zero,
	}
	saved, err := settingSvc.UpdateCardSecretBatchProfitSettingWithVault(UpdateCardSecretBatchProfitSettingInput{
		PlatformFeeRate: &defaultZero,
		ChannelFeeRates: &channelRates,
	})
	if err != nil {
		t.Fatalf("save per-channel fee rates failed: %v", err)
	}
	if saved.ChannelFeeRates["1"].String() != "1.58" || saved.ChannelFeeRates["2"].String() != "0.00" {
		t.Fatalf("unexpected saved channel fee rates: %+v", saved.ChannelFeeRates)
	}

	// 验证仅更新小金库开关不会清空已保存的渠道费率
	vaultEnabled := true
	afterVaultUpdate, err := settingSvc.UpdateCardSecretBatchProfitSettingWithVault(UpdateCardSecretBatchProfitSettingInput{
		VaultSyncEnabled: &vaultEnabled,
	})
	if err != nil {
		t.Fatalf("update vault setting failed: %v", err)
	}
	if afterVaultUpdate.ChannelFeeRates["1"].String() != "1.58" || afterVaultUpdate.ChannelFeeRates["2"].String() != "0.00" {
		t.Fatalf("channel fee rates lost after vault update: %+v", afterVaultUpdate.ChannelFeeRates)
	}

	// 创建两个批次：
	// 批次 A（混合渠道）：2 张卡密，单张成本 100（1 张走渠道 1 第三方 KPay，1 张走渠道 2 自营无手续费）
	batchMixed, _, err := cardSecretSvc.CreateCardSecretBatch(CreateCardSecretBatchInput{
		ProductID: product.ID,
		SKUID:     sku.ID,
		Secrets:   []string{"CH-MIX-1", "CH-MIX-2"},
		BatchNo:   "BATCH-CH-MIX",
		UnitCost:  decimal.NewFromInt(100),
	})
	if err != nil {
		t.Fatalf("create mixed batch failed: %v", err)
	}
	// 批次 B（纯自营渠道）：1 张卡密，单张成本 590，实付 640，走渠道 2（0% 手续费）
	batchSelf, _, err := cardSecretSvc.CreateCardSecretBatch(CreateCardSecretBatchInput{
		ProductID: product.ID,
		SKUID:     sku.ID,
		Secrets:   []string{"CH-SELF-1"},
		BatchNo:   "BATCH-CH-SELF",
		UnitCost:  decimal.NewFromInt(590),
	})
	if err != nil {
		t.Fatalf("create self batch failed: %v", err)
	}

	now := time.Now()
	createParentChildPaidOrder := func(orderNo string, amount int64, channelID uint) *models.Order {
		parent := &models.Order{
			OrderNo:          orderNo,
			Status:           constants.OrderStatusCompleted,
			Currency:         "CNY",
			OriginalAmount:   models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			TotalAmount:      models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			OnlinePaidAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			PaidAt:           &now,
		}
		if err := db.Create(parent).Error; err != nil {
			t.Fatalf("create parent order failed: %v", err)
		}
		child := &models.Order{
			OrderNo:          orderNo + "-01",
			ParentID:         &parent.ID,
			Status:           constants.OrderStatusCompleted,
			Currency:         "CNY",
			OriginalAmount:   models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			TotalAmount:      models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			OnlinePaidAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			PaidAt:           &now,
		}
		if err := db.Create(child).Error; err != nil {
			t.Fatalf("create child order failed: %v", err)
		}
		if err := db.Create(&models.OrderItem{
			OrderID:            child.ID,
			ProductID:          product.ID,
			SKUID:              sku.ID,
			TitleJSON:          product.TitleJSON,
			OriginalUnitPrice:  models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			UnitPrice:          models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			Quantity:           1,
			OriginalTotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			TotalPrice:         models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			FulfillmentType:    constants.FulfillmentTypeAuto,
		}).Error; err != nil {
			t.Fatalf("create order item failed: %v", err)
		}
		// 支付记录挂在父订单上（与生产结构一致）
		if err := db.Create(&models.Payment{
			OrderID:         parent.ID,
			ChannelID:       channelID,
			ProviderType:    constants.PaymentProviderEpay,
			ChannelType:     constants.PaymentChannelTypeAlipay,
			InteractionMode: constants.PaymentInteractionRedirect,
			Amount:          models.NewMoneyFromDecimal(decimal.NewFromInt(amount)),
			Currency:        "CNY",
			Status:          constants.PaymentStatusSuccess,
			PaidAt:          &now,
		}).Error; err != nil {
			t.Fatalf("create payment failed: %v", err)
		}
		return child
	}

	childKPay := createParentChildPaidOrder("ORD-KPAY-1", 129, 1)
	childSelf1 := createParentChildPaidOrder("ORD-SELF-1", 129, 2)
	childSelf2 := createParentChildPaidOrder("ORD-SELF-2", 640, 2)

	var mixedSecrets []models.CardSecret
	if err := db.Where("batch_id = ?", batchMixed.ID).Order("id asc").Find(&mixedSecrets).Error; err != nil {
		t.Fatalf("list mixed secrets failed: %v", err)
	}
	if _, err := secretRepo.MarkUsed([]uint{mixedSecrets[0].ID}, childKPay.ID, now); err != nil {
		t.Fatalf("mark mixed[0] failed: %v", err)
	}
	if _, err := secretRepo.MarkUsed([]uint{mixedSecrets[1].ID}, childSelf1.ID, now); err != nil {
		t.Fatalf("mark mixed[1] failed: %v", err)
	}

	var selfSecrets []models.CardSecret
	if err := db.Where("batch_id = ?", batchSelf.ID).Order("id asc").Find(&selfSecrets).Error; err != nil {
		t.Fatalf("list self secrets failed: %v", err)
	}
	if _, err := secretRepo.MarkUsed([]uint{selfSecrets[0].ID}, childSelf2.ID, now); err != nil {
		t.Fatalf("mark self[0] failed: %v", err)
	}

	items, overview, total, err := cardSecretSvc.ListBatchProfits(CardSecretBatchProfitListInput{Page: 1, PageSize: 20})
	if err != nil || total != 2 {
		t.Fatalf("list batch profits failed: err=%v total=%d", err, total)
	}

	byBatchNo := make(map[string]CardSecretBatchSummary, len(items))
	for _, it := range items {
		byBatchNo[it.BatchNo] = it
	}

	// 批次 B（纯自营）：实付 640，手续费 0.00，费率 0.00%，净利润 640 - 590 = 50.00
	gotSelf := byBatchNo["BATCH-CH-SELF"]
	if gotSelf.PlatformFeeAmount.String() != "0.00" || gotSelf.PlatformFeeRate.String() != "0.00" || gotSelf.RealProfit.String() != "50.00" {
		t.Fatalf("unexpected self batch profit: fee=%s rate=%s profit=%s",
			gotSelf.PlatformFeeAmount.String(), gotSelf.PlatformFeeRate.String(), gotSelf.RealProfit.String())
	}

	// 批次 A（混合）：129*1.58% + 129*0% = 2.0382 -> 2.04，综合费率 = 2.04/258*100 = 0.79%，净利润 = 258 - 2.04 - 200 = 55.96
	gotMixed := byBatchNo["BATCH-CH-MIX"]
	if gotMixed.PlatformFeeAmount.String() != "2.04" || gotMixed.PlatformFeeRate.String() != "0.79" || gotMixed.RealProfit.String() != "55.96" {
		t.Fatalf("unexpected mixed batch profit: fee=%s rate=%s profit=%s",
			gotMixed.PlatformFeeAmount.String(), gotMixed.PlatformFeeRate.String(), gotMixed.RealProfit.String())
	}

	// 汇总：总实付 898，总手续费 2.04，综合费率 2.04/898*100 = 0.23%，总净利润 105.96
	if overview.PlatformFeeAmount.String() != "2.04" || overview.EffectiveFeeRate.String() != "0.23" || overview.RealProfit.String() != "105.96" {
		t.Fatalf("unexpected overview: fee=%s eff_rate=%s profit=%s",
			overview.PlatformFeeAmount.String(), overview.EffectiveFeeRate.String(), overview.RealProfit.String())
	}
}
