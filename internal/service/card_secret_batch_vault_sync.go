package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/logger"
	"github.com/dujiao-next/internal/models"

	"github.com/shopspring/decimal"
)

var (
	// ErrVaultSyncNotConfigured 未配置小金库同步参数
	ErrVaultSyncNotConfigured = errors.New("vault sync is not configured")
	// ErrVaultSyncFailed 调用小金库同步接口失败
	ErrVaultSyncFailed = errors.New("vault sync request failed")
)

// CardSecretBatchVaultSyncResult 同步批次收益到小金库的结果
type CardSecretBatchVaultSyncResult struct {
	BatchID       uint                    `json:"batch_id"`
	BatchNo       string                  `json:"batch_no"`
	Action        string                  `json:"action"` // created | updated | skipped
	Reason        string                  `json:"reason,omitempty"`
	Amount        models.Money            `json:"amount"`
	HappenedOn    string                  `json:"happened_on"`
	TransactionID string                  `json:"transaction_id,omitempty"`
	Summary       *CardSecretBatchSummary `json:"summary,omitempty"`
}

type vaultBatchProfitRequest struct {
	ExternalID       string  `json:"externalId"`
	HappenedOn       string  `json:"happenedOn"`
	AttributionMonth string  `json:"attributionMonth"`
	Amount           float64 `json:"amount"`
	SubCategory      string  `json:"subCategory"`
	Account          string  `json:"account"`
	Note             string  `json:"note"`
}

type vaultBatchProfitResponse struct {
	Action      string `json:"action"`
	Error       string `json:"error"`
	Transaction struct {
		ID string `json:"id"`
	} `json:"transaction"`
}

// SetVaultHTTPClient 注入用于小金库同步的 HTTP Client（便于测试）
func (s *CardSecretService) SetVaultHTTPClient(client *http.Client) {
	s.vaultHTTPClient = client
}

func (s *CardSecretService) getVaultHTTPClient() *http.Client {
	if s.vaultHTTPClient != nil {
		return s.vaultHTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (s *CardSecretService) tryAutoSyncSoldOutBatchToVault(batch models.CardSecretBatch) {
	if s == nil || s.settingService == nil {
		return
	}
	setting, err := s.settingService.GetCardSecretBatchProfitSetting()
	if err != nil {
		logger.Warnw("card_secret_batch_vault_auto_sync_setting_failed", "batch_id", batch.ID, "error", err)
		return
	}
	if !setting.VaultSyncEnabled || strings.TrimSpace(setting.VaultEndpointURL) == "" || strings.TrimSpace(setting.VaultAPIToken) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	result, err := s.SyncBatchProfitToVault(ctx, batch.ID)
	if err != nil {
		logger.Warnw("card_secret_batch_vault_auto_sync_failed", "batch_id", batch.ID, "batch_no", batch.BatchNo, "error", err)
		return
	}
	logger.Infow("card_secret_batch_vault_auto_sync_done",
		"batch_id", batch.ID,
		"batch_no", batch.BatchNo,
		"action", result.Action,
		"amount", result.Amount.String(),
		"transaction_id", result.TransactionID,
	)
}

// SyncBatchProfitToVault 将指定批次的真实净利润幂等同步到小金库（副业收入）
func (s *CardSecretService) SyncBatchProfitToVault(ctx context.Context, batchID uint) (*CardSecretBatchVaultSyncResult, error) {
	if s == nil || s.batchRepo == nil || batchID == 0 {
		return nil, ErrCardSecretInvalid
	}
	if s.settingService == nil {
		return nil, ErrVaultSyncNotConfigured
	}

	setting, err := s.settingService.GetCardSecretBatchProfitSetting()
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimSpace(setting.VaultEndpointURL)
	token := strings.TrimSpace(setting.VaultAPIToken)
	if endpoint == "" || token == "" {
		return nil, ErrVaultSyncNotConfigured
	}

	batch, err := s.batchRepo.GetByID(batchID)
	if err != nil {
		return nil, ErrCardSecretBatchFetchFailed
	}
	if batch == nil {
		return nil, ErrNotFound
	}

	summaries, err := s.buildBatchSummaries([]models.CardSecretBatch{*batch})
	if err != nil || len(summaries) == 0 {
		return nil, ErrCardSecretBatchFetchFailed
	}
	summary := summaries[0]

	realProfit := summary.RealProfit.Decimal.Round(2)
	happenedOn := resolveVaultSyncHappenedOn(batch)
	if realProfit.LessThanOrEqual(decimal.Zero) {
		return &CardSecretBatchVaultSyncResult{
			BatchID:    batch.ID,
			BatchNo:    batch.BatchNo,
			Action:     "skipped",
			Reason:     "当前批次真实净利润 ≤ 0，已跳过入账",
			Amount:     models.NewMoneyFromDecimal(realProfit),
			HappenedOn: happenedOn,
			Summary:    &summary,
		}, nil
	}

	subCategory := strings.TrimSpace(setting.VaultSubCategory)
	if subCategory == "" {
		subCategory = DefaultVaultSyncSubCategory
	}
	account := strings.TrimSpace(setting.VaultAccount)
	if account == "" {
		account = DefaultVaultSyncAccount
	}

	amountFloat, _ := realProfit.Float64()
	payload := vaultBatchProfitRequest{
		ExternalID:       fmt.Sprintf("viva_batch:%d", batch.ID),
		HappenedOn:       happenedOn,
		AttributionMonth: happenedOn[:7],
		Amount:           amountFloat,
		SubCategory:      subCategory,
		Account:          account,
		Note:             buildVaultSyncNote(summary),
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultSyncFailed, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrVaultSyncFailed, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := s.getVaultHTTPClient().Do(req)
	if err != nil {
		s.saveBatchVaultSyncError(batch, err.Error())
		return nil, fmt.Errorf("%w: %v", ErrVaultSyncFailed, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	var parsed vaultBatchProfitResponse
	_ = json.Unmarshal(respBody, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errMsg := strings.TrimSpace(parsed.Error)
		if errMsg == "" {
			errMsg = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		s.saveBatchVaultSyncError(batch, errMsg)
		return nil, fmt.Errorf("%w: %s", ErrVaultSyncFailed, errMsg)
	}

	now := time.Now()
	syncedMoney := models.NewMoneyFromDecimal(realProfit)
	batch.VaultSyncedAt = &now
	batch.VaultSyncedAmount = &syncedMoney
	if txID := strings.TrimSpace(parsed.Transaction.ID); txID != "" {
		batch.VaultTransactionID = txID
	}
	batch.VaultSyncError = ""
	batch.UpdatedAt = now
	if err := s.batchRepo.Update(batch); err != nil {
		logger.Warnw("card_secret_batch_vault_sync_save_state_failed", "batch_id", batch.ID, "error", err)
	}

	updatedSummaries, err := s.buildBatchSummaries([]models.CardSecretBatch{*batch})
	if err == nil && len(updatedSummaries) > 0 {
		summary = updatedSummaries[0]
	}

	action := strings.TrimSpace(parsed.Action)
	if action == "" {
		action = "created"
	}

	return &CardSecretBatchVaultSyncResult{
		BatchID:       batch.ID,
		BatchNo:       batch.BatchNo,
		Action:        action,
		Amount:        syncedMoney,
		HappenedOn:    happenedOn,
		TransactionID: batch.VaultTransactionID,
		Summary:       &summary,
	}, nil
}

func (s *CardSecretService) saveBatchVaultSyncError(batch *models.CardSecretBatch, errMsg string) {
	if batch == nil || s.batchRepo == nil {
		return
	}
	batch.VaultSyncError = truncateRunes(strings.TrimSpace(errMsg), 300)
	batch.UpdatedAt = time.Now()
	if err := s.batchRepo.Update(batch); err != nil {
		logger.Warnw("card_secret_batch_vault_sync_save_error_failed", "batch_id", batch.ID, "error", err)
	}
}

func resolveVaultSyncHappenedOn(batch *models.CardSecretBatch) string {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	target := time.Now().In(loc)
	if batch != nil && batch.SoldOutNotifiedAt != nil && !batch.SoldOutNotifiedAt.IsZero() {
		notified := batch.SoldOutNotifiedAt.In(loc)
		if !notified.After(target) {
			target = notified
		}
	}
	return target.Format("2006-01-02")
}

func buildVaultSyncNote(summary CardSecretBatchSummary) string {
	productName := pickLocalizedJSONText(summary.ProductTitle, constants.LocaleZhCN)
	if productName == "" {
		productName = fmt.Sprintf("商品#%d", summary.ProductID)
	}
	skuLabel := formatBatchSKULabel(summary.SKUCode, summary.SKUSpecValues, summary.SKUID)
	titlePart := productName
	if skuLabel != "" && skuLabel != "-" {
		titlePart = fmt.Sprintf("%s(%s)", productName, skuLabel)
	}
	note := fmt.Sprintf(
		"Viva批次 %s｜%s｜售%d张 实收¥%s 手续费¥%s 成本¥%s",
		summary.BatchNo,
		titlePart,
		summary.SoldCardCount,
		summary.NetRevenue.String(),
		summary.PlatformFeeAmount.String(),
		summary.TotalCost.String(),
	)
	return truncateRunes(note, 160)
}

func truncateRunes(value string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
