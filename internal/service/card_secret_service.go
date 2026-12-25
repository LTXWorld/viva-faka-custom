package service

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// CardSecretService 卡密库存服务
type CardSecretService struct {
	secretRepo          repository.CardSecretRepository
	batchRepo           repository.CardSecretBatchRepository
	productRepo         repository.ProductRepository
	productSKURepo      repository.ProductSKURepository
	orderRepo           repository.OrderRepository
	paymentRepo         repository.PaymentRepository
	settingService      *SettingService
	notificationService *NotificationService
	vaultHTTPClient     *http.Client
}

// NewCardSecretService 创建卡密库存服务
func NewCardSecretService(secretRepo repository.CardSecretRepository, batchRepo repository.CardSecretBatchRepository, productRepo repository.ProductRepository, productSKURepo repository.ProductSKURepository) *CardSecretService {
	return &CardSecretService{
		secretRepo:     secretRepo,
		batchRepo:      batchRepo,
		productRepo:    productRepo,
		productSKURepo: productSKURepo,
	}
}

// SetOrderRepository 注入订单仓库（用于批次收益核算）
func (s *CardSecretService) SetOrderRepository(repo repository.OrderRepository) {
	s.orderRepo = repo
}

// SetPaymentRepository 注入支付仓库（用于按实际支付渠道核算批次平台手续费）
func (s *CardSecretService) SetPaymentRepository(repo repository.PaymentRepository) {
	s.paymentRepo = repo
}

// SetSettingService 注入系统设置服务（用于读取全局平台手续费率与默认币种）
func (s *CardSecretService) SetSettingService(settingService *SettingService) {
	s.settingService = settingService
}

// SetNotificationService 注入通知中心服务（用于批次售罄推送）
func (s *CardSecretService) SetNotificationService(notificationService *NotificationService) {
	s.notificationService = notificationService
}

// CreateCardSecretBatchInput 批量录入卡密输入
type CreateCardSecretBatchInput struct {
	ProductID   uint
	SKUID       uint
	Secrets     []string
	BatchNo     string
	Note        string
	Source      string
	UnitCost    decimal.Decimal
	AdminID     uint
	Deduplicate *bool
}

// CreateCardSecretBatch 批量录入卡密
func (s *CardSecretService) CreateCardSecretBatch(input CreateCardSecretBatchInput) (*models.CardSecretBatch, int, error) {
	if input.ProductID == 0 {
		return nil, 0, ErrCardSecretInvalid
	}
	if len(input.Secrets) == 0 {
		return nil, 0, ErrCardSecretInvalid
	}

	product, err := s.productRepo.GetByID(strings.TrimSpace(strconv.FormatUint(uint64(input.ProductID), 10)))
	if err != nil {
		return nil, 0, ErrProductFetchFailed
	}
	if product == nil {
		return nil, 0, ErrProductNotFound
	}
	sku, err := s.resolveCardSecretSKU(product.ID, input.SKUID)
	if err != nil {
		return nil, 0, err
	}

	normalized := normalizeSecrets(input.Secrets, shouldDeduplicateCardSecrets(input.Deduplicate))
	if len(normalized) == 0 {
		return nil, 0, ErrCardSecretInvalid
	}
	if s.batchRepo == nil {
		return nil, 0, ErrCardSecretBatchCreateFailed
	}

	batchNo := strings.TrimSpace(input.BatchNo)
	if batchNo == "" {
		batchNo = generateBatchNo()
	}
	source := strings.TrimSpace(input.Source)
	if source == "" {
		source = constants.CardSecretSourceManual
	}

	unitCost := input.UnitCost.Round(2)
	if unitCost.LessThan(decimal.Zero) {
		return nil, 0, ErrCardSecretInvalid
	}

	now := time.Now()
	batch := &models.CardSecretBatch{
		ProductID:  input.ProductID,
		SKUID:      sku.ID,
		BatchNo:    batchNo,
		Source:     source,
		TotalCount: len(normalized),
		UnitCost:   models.NewMoneyFromDecimal(unitCost),
		Note:       strings.TrimSpace(input.Note),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if input.AdminID > 0 {
		batch.CreatedBy = &input.AdminID
	}

	err = s.secretRepo.Transaction(func(tx *gorm.DB) error {
		batchRepo := s.batchRepo.WithTx(tx)
		secretRepo := s.secretRepo.WithTx(tx)
		if err := batchRepo.Create(batch); err != nil {
			return ErrCardSecretBatchCreateFailed
		}
		items := make([]models.CardSecret, 0, len(normalized))
		for _, secret := range normalized {
			items = append(items, models.CardSecret{
				ProductID: input.ProductID,
				SKUID:     sku.ID,
				BatchID:   &batch.ID,
				Secret:    secret,
				Status:    models.CardSecretStatusAvailable,
				CreatedAt: now,
				UpdatedAt: now,
			})
		}
		if err := secretRepo.CreateBatch(items); err != nil {
			return ErrCardSecretCreateFailed
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCardSecretBatchCreateFailed) {
			return nil, 0, ErrCardSecretBatchCreateFailed
		}
		return nil, 0, ErrCardSecretCreateFailed
	}
	return batch, batch.TotalCount, nil
}

// ImportCardSecretCSVInput 导入 CSV 输入
type ImportCardSecretCSVInput struct {
	ProductID   uint
	SKUID       uint
	File        *multipart.FileHeader
	BatchNo     string
	Note        string
	UnitCost    decimal.Decimal
	AdminID     uint
	Deduplicate *bool
}

// ImportCardSecretCSV 从 CSV 导入卡密
func (s *CardSecretService) ImportCardSecretCSV(input ImportCardSecretCSVInput) (*models.CardSecretBatch, int, error) {
	if input.ProductID == 0 || input.File == nil {
		return nil, 0, ErrCardSecretInvalid
	}

	file, err := input.File.Open()
	if err != nil {
		return nil, 0, ErrCardSecretImportFailed
	}
	defer file.Close()

	secrets, err := parseCSVSecrets(file)
	if err != nil {
		return nil, 0, ErrCardSecretImportFailed
	}
	return s.CreateCardSecretBatch(CreateCardSecretBatchInput{
		ProductID:   input.ProductID,
		SKUID:       input.SKUID,
		Secrets:     secrets,
		BatchNo:     input.BatchNo,
		Note:        input.Note,
		Source:      constants.CardSecretSourceCSV,
		UnitCost:    input.UnitCost,
		AdminID:     input.AdminID,
		Deduplicate: input.Deduplicate,
	})
}

// ListCardSecretInput 卡密列表输入
type ListCardSecretInput struct {
	ProductID uint
	SKUID     uint
	BatchID   uint
	Status    string
	Secret    string
	BatchNo   string
	Page      int
	PageSize  int
}

// ExportAvailableCardSecretInput 可用卡密出库导出输入。
type ExportAvailableCardSecretInput struct {
	ProductID         uint
	SKUID             uint
	BatchID           uint
	Limit             int
	Format            string
	DeleteAfterExport bool
	OfflineSaleAmount *decimal.Decimal
}

// ExportAvailableCardSecretResult 可用卡密出库导出结果。
type ExportAvailableCardSecretResult struct {
	Content     []byte
	ContentType string
	Count       int
}

// ListCardSecrets 获取卡密列表
func (s *CardSecretService) ListCardSecrets(input ListCardSecretInput) ([]models.CardSecret, int64, error) {
	if input.SKUID > 0 && input.ProductID == 0 {
		return nil, 0, ErrCardSecretInvalid
	}
	if input.ProductID > 0 && input.SKUID > 0 {
		if _, err := s.resolveCardSecretSKU(input.ProductID, input.SKUID); err != nil {
			return nil, 0, err
		}
	}

	items, total, err := s.secretRepo.List(repository.CardSecretListFilter{
		ProductID: input.ProductID,
		SKUID:     input.SKUID,
		BatchID:   input.BatchID,
		Status:    strings.TrimSpace(input.Status),
		Secret:    strings.TrimSpace(input.Secret),
		BatchNo:   strings.TrimSpace(input.BatchNo),
		Page:      input.Page,
		PageSize:  input.PageSize,
	})
	if err != nil {
		return nil, 0, ErrCardSecretFetchFailed
	}
	return items, total, nil
}

func (s *CardSecretService) buildRepositoryFilter(input ListCardSecretInput) repository.CardSecretListFilter {
	return repository.CardSecretListFilter{
		ProductID: input.ProductID,
		SKUID:     input.SKUID,
		BatchID:   input.BatchID,
		Status:    strings.TrimSpace(input.Status),
		Secret:    strings.TrimSpace(input.Secret),
		BatchNo:   strings.TrimSpace(input.BatchNo),
		Page:      input.Page,
		PageSize:  input.PageSize,
	}
}

func (s *CardSecretService) hasListFilter(input ListCardSecretInput) bool {
	filter := s.buildRepositoryFilter(input)
	return filter.ProductID > 0 ||
		filter.SKUID > 0 ||
		filter.BatchID > 0 ||
		filter.Status != "" ||
		filter.Secret != "" ||
		filter.BatchNo != ""
}

// BatchUpdateCardSecretStatus 批量更新卡密状态
func (s *CardSecretService) BatchUpdateCardSecretStatus(ids []uint, batchID uint, filter ListCardSecretInput, status string) (int64, error) {
	normalizedStatus := strings.TrimSpace(status)
	switch normalizedStatus {
	case models.CardSecretStatusAvailable, models.CardSecretStatusReserved, models.CardSecretStatusUsed:
	default:
		return 0, ErrCardSecretInvalid
	}
	normalizedIDs, err := s.resolveBatchTargetCardSecretIDs(ids, batchID, filter)
	if err != nil {
		return 0, err
	}
	return s.batchUpdateCardSecretStatusWithOfflineSale(normalizedIDs, normalizedStatus, nil)
}

// BatchUpdateCardSecretStatusWithOfflineSale 批量更新卡密状态（可选记录私下售卖实收金额）
func (s *CardSecretService) BatchUpdateCardSecretStatusWithOfflineSale(ids []uint, batchID uint, filter ListCardSecretInput, status string, offlineSaleAmount *decimal.Decimal) (int64, error) {
	normalizedStatus := strings.TrimSpace(status)
	switch normalizedStatus {
	case models.CardSecretStatusAvailable, models.CardSecretStatusReserved, models.CardSecretStatusUsed:
	default:
		return 0, ErrCardSecretInvalid
	}
	var saleMoney *models.Money
	if offlineSaleAmount != nil {
		val := offlineSaleAmount.Round(2)
		if val.LessThan(decimal.Zero) {
			return 0, ErrCardSecretInvalid
		}
		m := models.NewMoneyFromDecimal(val)
		saleMoney = &m
	}
	normalizedIDs, err := s.resolveBatchTargetCardSecretIDs(ids, batchID, filter)
	if err != nil {
		return 0, err
	}
	return s.batchUpdateCardSecretStatusWithOfflineSale(normalizedIDs, normalizedStatus, saleMoney)
}

func (s *CardSecretService) batchUpdateCardSecretStatusWithOfflineSale(normalizedIDs []uint, normalizedStatus string, saleMoney *models.Money) (int64, error) {
	var affectedBatchIDs []uint
	if normalizedStatus == models.CardSecretStatusUsed && len(normalizedIDs) > 0 {
		if items, err := s.secretRepo.ListByIDs(normalizedIDs); err == nil {
			for _, item := range items {
				if item.BatchID != nil && *item.BatchID > 0 {
					affectedBatchIDs = append(affectedBatchIDs, *item.BatchID)
				}
			}
		}
	}
	rows, err := s.secretRepo.BatchUpdateStatusWithOfflineSale(normalizedIDs, normalizedStatus, saleMoney, time.Now())
	if err != nil {
		return 0, ErrCardSecretUpdateFailed
	}
	if normalizedStatus == models.CardSecretStatusUsed && rows > 0 && len(affectedBatchIDs) > 0 {
		s.CheckAndNotifySoldOutBatches(affectedBatchIDs)
	}
	return rows, nil
}

// BatchDeleteCardSecrets 批量删除卡密
func (s *CardSecretService) BatchDeleteCardSecrets(ids []uint, batchID uint, filter ListCardSecretInput) (int64, error) {
	normalizedIDs, err := s.resolveBatchTargetCardSecretIDs(ids, batchID, filter)
	if err != nil {
		return 0, err
	}
	rows, err := s.secretRepo.BatchDeleteByIDs(normalizedIDs)
	if err != nil {
		return 0, ErrCardSecretDeleteFailed
	}
	return rows, nil
}

// ExportCardSecrets 批量导出卡密（txt/csv）
func (s *CardSecretService) ExportCardSecrets(ids []uint, batchID uint, filter ListCardSecretInput, format string) ([]byte, string, error) {
	normalizedFormat, err := normalizeCardSecretExportFormat(format)
	if err != nil {
		return nil, "", ErrCardSecretInvalid
	}
	normalizedIDs, err := s.resolveExportTargetCardSecretIDs(ids, batchID, filter)
	if err != nil {
		return nil, "", err
	}

	items, err := s.secretRepo.ListByIDs(normalizedIDs)
	if err != nil {
		return nil, "", ErrCardSecretFetchFailed
	}
	if len(items) == 0 {
		return nil, "", ErrNotFound
	}
	return buildCardSecretExportContent(items, normalizedFormat)
}

// ExportAvailableCardSecrets 从可用库存中导出指定数量卡密，并在同一事务内标记已用或删除。
func (s *CardSecretService) ExportAvailableCardSecrets(input ExportAvailableCardSecretInput) (*ExportAvailableCardSecretResult, error) {
	normalizedFormat, err := normalizeCardSecretExportFormat(input.Format)
	if err != nil || input.ProductID == 0 || input.Limit <= 0 {
		return nil, ErrCardSecretInvalid
	}
	if err := s.validateAutoCardSecretExportScope(input.ProductID, input.SKUID); err != nil {
		return nil, err
	}

	var saleMoney *models.Money
	if input.OfflineSaleAmount != nil {
		val := input.OfflineSaleAmount.Round(2)
		if val.LessThan(decimal.Zero) {
			return nil, ErrCardSecretInvalid
		}
		m := models.NewMoneyFromDecimal(val)
		saleMoney = &m
	}

	var result *ExportAvailableCardSecretResult
	var affectedBatchIDs []uint
	err = s.secretRepo.Transaction(func(tx *gorm.DB) error {
		secretRepo := s.secretRepo.WithTx(tx)
		items, err := secretRepo.ListAvailableByProductBatchForUpdate(input.ProductID, input.SKUID, input.BatchID, input.Limit)
		if err != nil {
			return ErrCardSecretFetchFailed
		}
		if len(items) == 0 {
			return ErrNotFound
		}
		if len(items) < input.Limit {
			return ErrCardSecretInsufficient
		}

		content, contentType, err := buildCardSecretExportContent(items, normalizedFormat)
		if err != nil {
			return err
		}

		ids := make([]uint, 0, len(items))
		for _, item := range items {
			ids = append(ids, item.ID)
			if item.BatchID != nil && *item.BatchID > 0 {
				affectedBatchIDs = append(affectedBatchIDs, *item.BatchID)
			}
		}

		var affected int64
		if input.DeleteAfterExport {
			affected, err = secretRepo.BatchDeleteByIDs(ids)
			if err != nil {
				return ErrCardSecretDeleteFailed
			}
		} else {
			affected, err = secretRepo.BatchUpdateStatusWithOfflineSale(ids, models.CardSecretStatusUsed, saleMoney, time.Now())
			if err != nil {
				return ErrCardSecretUpdateFailed
			}
		}
		if affected != int64(len(ids)) {
			if input.DeleteAfterExport {
				return ErrCardSecretDeleteFailed
			}
			return ErrCardSecretUpdateFailed
		}

		result = &ExportAvailableCardSecretResult{
			Content:     content,
			ContentType: contentType,
			Count:       len(items),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !input.DeleteAfterExport && len(affectedBatchIDs) > 0 {
		s.CheckAndNotifySoldOutBatches(affectedBatchIDs)
	}
	return result, nil
}

func normalizeCardSecretExportFormat(format string) (string, error) {
	normalizedFormat := strings.ToLower(strings.TrimSpace(format))
	switch normalizedFormat {
	case constants.ExportFormatTXT, constants.ExportFormatCSV:
		return normalizedFormat, nil
	default:
		return "", ErrCardSecretInvalid
	}
}

func buildCardSecretExportContent(items []models.CardSecret, normalizedFormat string) ([]byte, string, error) {
	if normalizedFormat == constants.ExportFormatTXT {
		lines := make([]string, 0, len(items))
		for _, item := range items {
			secret := strings.TrimSpace(item.Secret)
			if secret == "" {
				continue
			}
			lines = append(lines, secret)
		}
		return []byte(strings.Join(lines, "\n")), "text/plain; charset=utf-8", nil
	}

	buffer := bytes.NewBuffer(nil)
	writer := csv.NewWriter(buffer)
	header := []string{"id", "secret", "status", "product_id", "sku_id", "order_id", "batch_id", "created_at"}
	if err := writer.Write(header); err != nil {
		return nil, "", ErrCardSecretFetchFailed
	}
	for _, item := range items {
		orderID := ""
		if item.OrderID != nil {
			orderID = strconv.FormatUint(uint64(*item.OrderID), 10)
		}
		batchID := ""
		if item.BatchID != nil {
			batchID = strconv.FormatUint(uint64(*item.BatchID), 10)
		}
		row := []string{
			strconv.FormatUint(uint64(item.ID), 10),
			item.Secret,
			item.Status,
			strconv.FormatUint(uint64(item.ProductID), 10),
			strconv.FormatUint(uint64(item.SKUID), 10),
			orderID,
			batchID,
			item.CreatedAt.Format(time.RFC3339),
		}
		if err := writer.Write(row); err != nil {
			return nil, "", ErrCardSecretFetchFailed
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, "", ErrCardSecretFetchFailed
	}
	return buffer.Bytes(), "text/csv; charset=utf-8", nil
}

func (s *CardSecretService) validateAutoCardSecretExportScope(productID, skuID uint) error {
	if productID == 0 || s.productRepo == nil || s.productSKURepo == nil {
		return ErrCardSecretInvalid
	}
	product, err := s.productRepo.GetByID(strings.TrimSpace(strconv.FormatUint(uint64(productID), 10)))
	if err != nil {
		return err
	}
	if product == nil {
		return ErrProductNotFound
	}
	if strings.TrimSpace(product.FulfillmentType) != constants.FulfillmentTypeAuto {
		return ErrCardSecretInvalid
	}
	if skuID == 0 {
		return nil
	}
	sku, err := s.productSKURepo.GetByID(skuID)
	if err != nil {
		return err
	}
	if sku == nil || sku.ProductID != productID || !sku.IsActive {
		return ErrProductSKUInvalid
	}
	return nil
}

func (s *CardSecretService) resolveExportTargetCardSecretIDs(ids []uint, batchID uint, filter ListCardSecretInput) ([]uint, error) {
	normalizedIDs, err := s.resolveBatchTargetCardSecretIDs(ids, batchID, filter)
	if err == nil {
		return normalizedIDs, nil
	}
	if !errors.Is(err, ErrCardSecretInvalid) || len(normalizeCardSecretIDs(ids)) > 0 || batchID != 0 || s.hasListFilter(filter) {
		return nil, err
	}

	targetIDs, err := s.secretRepo.ListIDs(s.buildRepositoryFilter(filter))
	if err != nil {
		return nil, ErrCardSecretFetchFailed
	}
	if len(targetIDs) == 0 {
		return nil, ErrNotFound
	}
	return targetIDs, nil
}

func (s *CardSecretService) resolveBatchTargetCardSecretIDs(ids []uint, batchID uint, filter ListCardSecretInput) ([]uint, error) {
	normalizedIDs := normalizeCardSecretIDs(ids)
	if len(normalizedIDs) > 0 {
		return normalizedIDs, nil
	}
	if s.hasListFilter(filter) {
		targetIDs, err := s.secretRepo.ListIDs(s.buildRepositoryFilter(filter))
		if err != nil {
			return nil, ErrCardSecretFetchFailed
		}
		if len(targetIDs) == 0 {
			return nil, ErrNotFound
		}
		return targetIDs, nil
	}
	if batchID == 0 {
		return nil, ErrCardSecretInvalid
	}
	targetIDs, err := s.secretRepo.ListIDsByBatchID(batchID)
	if err != nil {
		return nil, ErrCardSecretFetchFailed
	}
	if len(targetIDs) == 0 {
		return nil, ErrNotFound
	}
	return targetIDs, nil
}

// UpdateCardSecret 更新卡密
func (s *CardSecretService) UpdateCardSecret(id uint, secret, status string) (*models.CardSecret, error) {
	return s.UpdateCardSecretWithOfflineSale(id, secret, status, false, nil)
}

// UpdateCardSecretWithOfflineSale 更新卡密（支持设置/清空私下售卖实收金额，状态改为已用时触发批次售罄检查）
func (s *CardSecretService) UpdateCardSecretWithOfflineSale(id uint, secret, status string, offlineSaleProvided bool, offlineSaleAmount *decimal.Decimal) (*models.CardSecret, error) {
	if id == 0 {
		return nil, ErrCardSecretInvalid
	}
	item, err := s.secretRepo.GetByID(id)
	if err != nil {
		return nil, ErrCardSecretFetchFailed
	}
	if item == nil {
		return nil, ErrNotFound
	}
	trimmedSecret := strings.TrimSpace(secret)
	if trimmedSecret != "" {
		item.Secret = trimmedSecret
	}
	now := time.Now()
	trimmedStatus := strings.TrimSpace(status)
	if trimmedStatus != "" {
		switch trimmedStatus {
		case models.CardSecretStatusAvailable:
			item.Status = trimmedStatus
			item.OrderID = nil
			item.ReservedAt = nil
			item.UsedAt = nil
			item.OfflineSaleAmount = nil
		case models.CardSecretStatusReserved:
			item.Status = trimmedStatus
			item.ReservedAt = &now
			item.UsedAt = nil
			item.OfflineSaleAmount = nil
		case models.CardSecretStatusUsed:
			item.Status = trimmedStatus
			item.ReservedAt = nil
			if item.UsedAt == nil {
				item.UsedAt = &now
			}
		default:
			return nil, ErrCardSecretInvalid
		}
	}
	if offlineSaleProvided && (item.OrderID == nil || *item.OrderID == 0) {
		if offlineSaleAmount == nil {
			item.OfflineSaleAmount = nil
		} else {
			val := offlineSaleAmount.Round(2)
			if val.LessThan(decimal.Zero) {
				return nil, ErrCardSecretInvalid
			}
			m := models.NewMoneyFromDecimal(val)
			item.OfflineSaleAmount = &m
		}
	}
	item.UpdatedAt = now
	if err := s.secretRepo.Update(item); err != nil {
		return nil, ErrCardSecretUpdateFailed
	}
	if item.Status == models.CardSecretStatusUsed && item.BatchID != nil && *item.BatchID > 0 {
		s.CheckAndNotifySoldOutBatches([]uint{*item.BatchID})
	}
	return item, nil
}

// CardSecretStats 卡密统计
type CardSecretStats struct {
	Total     int64 `json:"total"`
	Available int64 `json:"available"`
	Reserved  int64 `json:"reserved"`
	Used      int64 `json:"used"`
}

// CardSecretBatchSummary 卡密批次列表摘要（含真实收益核算）
type CardSecretBatchSummary struct {
	ID                uint         `json:"id"`
	ProductID         uint         `json:"product_id"`
	ProductTitle      models.JSON  `json:"product_title,omitempty"`
	SKUID             uint         `json:"sku_id"`
	SKUCode           string       `json:"sku_code,omitempty"`
	SKUSpecValues     models.JSON  `json:"sku_spec_values,omitempty"`
	Name              string       `json:"name"`
	BatchNo           string       `json:"batch_no"`
	Source            string       `json:"source"`
	Note              string       `json:"note"`
	TotalCount        int64        `json:"total_count"`
	BatchTotalCount   int          `json:"batch_total_count"`
	AvailableCount    int64        `json:"available_count"`
	ReservedCount     int64        `json:"reserved_count"`
	UsedCount         int64        `json:"used_count"`
	SoldOrderCount    int64        `json:"sold_order_count"`
	SoldCardCount     int64        `json:"sold_card_count"`
	OfflineSoldCount  int64        `json:"offline_sold_count"`
	OfflineRevenue    models.Money `json:"offline_revenue"`
	UnitCost          models.Money `json:"unit_cost"`
	TotalCost         models.Money `json:"total_cost"`
	GrossAmount       models.Money `json:"gross_amount"`
	DiscountAmount    models.Money `json:"discount_amount"`
	PaidAmount        models.Money `json:"paid_amount"`
	RefundedAmount    models.Money `json:"refunded_amount"`
	NetRevenue        models.Money `json:"net_revenue"`
	PlatformFeeRate   models.Money `json:"platform_fee_rate"`
	PlatformFeeAmount models.Money `json:"platform_fee_amount"`
	RealProfit        models.Money `json:"real_profit"`
	ProfitMargin      string       `json:"profit_margin"`
	Currency          string       `json:"currency"`
	IsSoldOut          bool          `json:"is_sold_out"`
	SoldOutNotifiedAt  *time.Time    `json:"sold_out_notified_at,omitempty"`
	VaultSyncedAt      *time.Time    `json:"vault_synced_at,omitempty"`
	VaultSyncedAmount  *models.Money `json:"vault_synced_amount,omitempty"`
	VaultTransactionID string        `json:"vault_transaction_id,omitempty"`
	VaultSyncError     string        `json:"vault_sync_error,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
}

// GetStats 获取库存统计
func (s *CardSecretService) GetStats(productID, skuID uint) (*CardSecretStats, error) {
	if productID == 0 {
		return nil, ErrCardSecretInvalid
	}
	if skuID > 0 {
		if _, err := s.resolveCardSecretSKU(productID, skuID); err != nil {
			return nil, err
		}
	}
	total, available, used, err := s.secretRepo.CountByProduct(productID, skuID)
	if err != nil {
		return nil, ErrCardSecretStatsFailed
	}
	reserved, err := s.secretRepo.CountReserved(productID, skuID)
	if err != nil {
		return nil, ErrCardSecretStatsFailed
	}
	return &CardSecretStats{
		Total:     total,
		Available: available,
		Reserved:  reserved,
		Used:      used,
	}, nil
}

// ListBatches 获取批次列表
func (s *CardSecretService) ListBatches(productID, skuID uint, page, pageSize int) ([]CardSecretBatchSummary, int64, error) {
	if productID == 0 {
		return nil, 0, ErrCardSecretInvalid
	}
	if skuID > 0 {
		if _, err := s.resolveCardSecretSKU(productID, skuID); err != nil {
			return nil, 0, err
		}
	}
	if s.batchRepo == nil {
		return nil, 0, ErrCardSecretBatchFetchFailed
	}
	items, total, err := s.batchRepo.ListByProduct(productID, skuID, page, pageSize)
	if err != nil {
		return nil, 0, ErrCardSecretBatchFetchFailed
	}
	if len(items) == 0 {
		return []CardSecretBatchSummary{}, total, nil
	}

	result, err := s.buildBatchSummaries(items)
	if err != nil {
		return nil, 0, ErrCardSecretBatchFetchFailed
	}
	return result, total, nil
}

func (s *CardSecretService) resolveCardSecretSKU(productID, rawSKUID uint) (*models.ProductSKU, error) {
	if productID == 0 || s.productSKURepo == nil {
		return nil, ErrProductSKUInvalid
	}
	product, err := s.productRepo.GetByID(strings.TrimSpace(strconv.FormatUint(uint64(productID), 10)))
	if err != nil {
		return nil, err
	}
	if product == nil {
		return nil, ErrProductNotFound
	}
	skus, err := s.productSKURepo.ListByProduct(productID, false)
	if err != nil {
		return nil, err
	}
	activeSKUs := make([]models.ProductSKU, 0, len(skus))
	for _, sku := range skus {
		if !sku.IsActive {
			continue
		}
		activeSKUs = append(activeSKUs, sku)
	}
	if rawSKUID > 0 {
		sku, err := s.productSKURepo.GetByID(rawSKUID)
		if err != nil {
			return nil, err
		}
		if sku == nil || sku.ProductID != productID {
			return nil, ErrProductSKUInvalid
		}
		if strings.TrimSpace(product.FulfillmentType) == constants.FulfillmentTypeAuto && !sku.IsActive {
			return nil, ErrProductSKUInvalid
		}
		return sku, nil
	}

	if strings.TrimSpace(product.FulfillmentType) == constants.FulfillmentTypeAuto {
		switch len(activeSKUs) {
		case 0:
		case 1:
			return &activeSKUs[0], nil
		default:
			return nil, ErrProductSKURequired
		}
	}

	defaultSKU, err := s.productSKURepo.GetByProductAndCode(productID, models.DefaultSKUCode)
	if err != nil {
		return nil, err
	}
	if defaultSKU != nil {
		return defaultSKU, nil
	}
	if len(skus) == 1 {
		return &skus[0], nil
	}
	return nil, ErrProductSKURequired
}

func shouldDeduplicateCardSecrets(value *bool) bool {
	if value == nil {
		return true
	}
	return *value
}

func normalizeSecrets(values []string, deduplicate bool) []string {
	var seen map[string]struct{}
	if deduplicate {
		seen = make(map[string]struct{})
	}
	result := make([]string, 0, len(values))
	for _, val := range values {
		for _, line := range strings.Split(val, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			if deduplicate {
				if _, ok := seen[trimmed]; ok {
					continue
				}
				seen[trimmed] = struct{}{}
			}
			result = append(result, trimmed)
		}
	}
	return result
}

func parseCSVSecrets(reader io.Reader) ([]string, error) {
	csvReader := csv.NewReader(reader)
	csvReader.TrimLeadingSpace = true
	var (
		secrets    []string
		headerRead bool
		secretIdx  = 0
	)
	for {
		record, err := csvReader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(record) == 0 {
			continue
		}
		if !headerRead {
			headerRead = true
			skipRow := false
			for i, col := range record {
				if strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(col, "\ufeff")), "secret") {
					secretIdx = i
					skipRow = true
					break
				}
			}
			if skipRow {
				continue
			}
		}
		if secretIdx >= len(record) {
			continue
		}
		secret := strings.TrimSpace(strings.TrimPrefix(record[secretIdx], "\ufeff"))
		if secret == "" {
			continue
		}
		secrets = append(secrets, secret)
	}
	return secrets, nil
}

func generateBatchNo() string {
	now := time.Now().Format("20060102150405")
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	return fmt.Sprintf("BATCH-%s-%04d", now, rng.Intn(10000))
}

func normalizeCardSecretIDs(ids []uint) []uint {
	if len(ids) == 0 {
		return []uint{}
	}
	seen := make(map[uint]struct{}, len(ids))
	result := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}
