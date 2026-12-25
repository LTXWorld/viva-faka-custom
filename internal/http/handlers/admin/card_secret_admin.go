package admin

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/http/handlers/shared"
	"github.com/dujiao-next/internal/http/response"
	"github.com/dujiao-next/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// CreateCardSecretBatchRequest 批量录入卡密请求
type CreateCardSecretBatchRequest struct {
	ProductID   uint            `json:"product_id" binding:"required"`
	SKUID       uint            `json:"sku_id"`
	Secrets     []string        `json:"secrets" binding:"required"`
	BatchNo     string          `json:"batch_no"`
	Note        string          `json:"note"`
	UnitCost    json.RawMessage `json:"unit_cost"`
	Deduplicate *bool           `json:"deduplicate"`
}

// UpdateCardSecretBatchRequest 更新卡密批次请求
type UpdateCardSecretBatchRequest struct {
	UnitCost json.RawMessage `json:"unit_cost"`
	Note     *string         `json:"note"`
}

// UpdateCardSecretBatchProfitSettingsRequest 更新批次收益全局手续费率与小金库同步设置请求
type UpdateCardSecretBatchProfitSettingsRequest struct {
	PlatformFeeRate    json.RawMessage `json:"platform_fee_rate"`
	ChannelFeeRates    json.RawMessage `json:"channel_fee_rates"`
	VaultSyncEnabled   *bool           `json:"vault_sync_enabled"`
	VaultEndpointURL   *string         `json:"vault_endpoint_url"`
	VaultAPIToken      *string         `json:"vault_api_token"`
	ClearVaultAPIToken bool            `json:"clear_vault_api_token"`
	VaultSubCategory   *string         `json:"vault_sub_category"`
	VaultAccount       *string         `json:"vault_account"`
}

func parseOptionalChannelFeeRatesJSON(raw json.RawMessage) (*map[uint]decimal.Decimal, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return nil, err
	}
	parsed := make(map[uint]decimal.Decimal, len(rawMap))
	for k, v := range rawMap {
		id, err := strconv.ParseUint(strings.TrimSpace(k), 10, 64)
		if err != nil || id == 0 {
			return nil, errors.New("invalid channel id")
		}
		rate, err := parseOptionalDecimalJSON(v)
		if err != nil {
			return nil, err
		}
		// 值为空字符串或 null 表示取消该渠道单独配置（回退默认费率）
		if rate == nil {
			continue
		}
		parsed[uint(id)] = *rate
	}
	return &parsed, nil
}

func parseOptionalDecimalJSON(raw json.RawMessage) (*decimal.Decimal, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	trimmed = strings.Trim(trimmed, "\"")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := decimal.NewFromString(trimmed)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

// UpdateCardSecretRequest 更新卡密请求
type UpdateCardSecretRequest struct {
	Secret            *string         `json:"secret"`
	Status            *string         `json:"status"`
	OfflineSaleAmount json.RawMessage `json:"offline_sale_amount"`
}

// CardSecretQueryRequest 卡密查询条件
type CardSecretQueryRequest struct {
	ProductID uint   `json:"product_id"`
	SKUID     uint   `json:"sku_id"`
	BatchID   uint   `json:"batch_id"`
	Status    string `json:"status"`
	Secret    string `json:"secret"`
	BatchNo   string `json:"batch_no"`
}

// BatchUpdateCardSecretStatusRequest 批量更新卡密状态请求
type BatchUpdateCardSecretStatusRequest struct {
	IDs               []uint                  `json:"ids"`
	BatchID           uint                    `json:"batch_id"`
	Filter            *CardSecretQueryRequest `json:"filter"`
	Status            string                  `json:"status" binding:"required"`
	OfflineSaleAmount json.RawMessage         `json:"offline_sale_amount"`
}

// BatchDeleteCardSecretRequest 批量删除卡密请求
type BatchDeleteCardSecretRequest struct {
	IDs     []uint                  `json:"ids"`
	BatchID uint                    `json:"batch_id"`
	Filter  *CardSecretQueryRequest `json:"filter"`
}

// ExportCardSecretRequest 批量导出卡密请求
type ExportCardSecretRequest struct {
	IDs     []uint                  `json:"ids"`
	BatchID uint                    `json:"batch_id"`
	Filter  *CardSecretQueryRequest `json:"filter"`
	Format  string                  `json:"format" binding:"required"`
}

// ExportAvailableCardSecretRequest 可用卡密出库导出请求
type ExportAvailableCardSecretRequest struct {
	ProductID         uint            `json:"product_id" binding:"required"`
	SKUID             uint            `json:"sku_id"`
	BatchID           uint            `json:"batch_id"`
	Limit             int             `json:"limit" binding:"required"`
	Format            string          `json:"format" binding:"required"`
	DeleteAfterExport bool            `json:"delete_after_export"`
	OfflineSaleAmount json.RawMessage `json:"offline_sale_amount"`
}

func buildCardSecretListInput(filter *CardSecretQueryRequest) service.ListCardSecretInput {
	if filter == nil {
		return service.ListCardSecretInput{}
	}
	return service.ListCardSecretInput{
		ProductID: filter.ProductID,
		SKUID:     filter.SKUID,
		BatchID:   filter.BatchID,
		Status:    strings.TrimSpace(filter.Status),
		Secret:    strings.TrimSpace(filter.Secret),
		BatchNo:   strings.TrimSpace(filter.BatchNo),
	}
}

// CreateCardSecretBatch 批量录入卡密
func (h *Handler) CreateCardSecretBatch(c *gin.Context) {
	adminID, ok := shared.GetAdminID(c)
	if !ok {
		return
	}
	var req CreateCardSecretBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	unitCost := decimal.Zero
	if parsedCost, err := parseOptionalDecimalJSON(req.UnitCost); err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	} else if parsedCost != nil {
		unitCost = *parsedCost
	}

	batch, created, err := h.CardSecretService.CreateCardSecretBatch(service.CreateCardSecretBatchInput{
		ProductID:   req.ProductID,
		SKUID:       req.SKUID,
		Secrets:     req.Secrets,
		BatchNo:     req.BatchNo,
		Note:        req.Note,
		Source:      constants.CardSecretSourceManual,
		UnitCost:    unitCost,
		AdminID:     adminID,
		Deduplicate: req.Deduplicate,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrProductSKURequired):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductSKUInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.product_not_found", nil)
		case errors.Is(err, service.ErrProductFetchFailed):
			shared.RespondError(c, response.CodeInternal, "error.product_fetch_failed", err)
		case errors.Is(err, service.ErrCardSecretBatchCreateFailed):
			shared.RespondError(c, response.CodeInternal, "error.card_secret_batch_create_failed", err)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_create_failed", err)
		}
		return
	}

	response.Success(c, gin.H{
		"created":  created,
		"batch_id": batch.ID,
		"batch_no": batch.BatchNo,
	})
}

// ImportCardSecretCSV 导入 CSV 卡密
func (h *Handler) ImportCardSecretCSV(c *gin.Context) {
	adminID, ok := shared.GetAdminID(c)
	if !ok {
		return
	}
	productID, err := shared.ParseQueryUint(c.PostForm("product_id"), true)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	skuID, err := shared.ParseQueryUint(c.DefaultPostForm("sku_id", "0"), false)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	file, err := c.FormFile("file")
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	batchNo := strings.TrimSpace(c.PostForm("batch_no"))
	note := strings.TrimSpace(c.PostForm("note"))
	unitCost := decimal.Zero
	if rawUnitCost := strings.TrimSpace(c.PostForm("unit_cost")); rawUnitCost != "" {
		parsedCost, err := decimal.NewFromString(rawUnitCost)
		if err != nil {
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
			return
		}
		unitCost = parsedCost
	}
	deduplicate, err := shared.ParseOptionalBoolValue(c.PostForm("deduplicate"))
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}

	batch, created, err := h.CardSecretService.ImportCardSecretCSV(service.ImportCardSecretCSVInput{
		ProductID:   productID,
		SKUID:       skuID,
		File:        file,
		BatchNo:     batchNo,
		Note:        note,
		UnitCost:    unitCost,
		AdminID:     adminID,
		Deduplicate: deduplicate,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrProductSKURequired):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductSKUInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.product_not_found", nil)
		case errors.Is(err, service.ErrProductFetchFailed):
			shared.RespondError(c, response.CodeInternal, "error.product_fetch_failed", err)
		case errors.Is(err, service.ErrCardSecretBatchCreateFailed):
			shared.RespondError(c, response.CodeInternal, "error.card_secret_batch_create_failed", err)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_import_failed", err)
		}
		return
	}

	response.Success(c, gin.H{
		"created":  created,
		"batch_id": batch.ID,
		"batch_no": batch.BatchNo,
	})
}

// GetCardSecrets 获取卡密列表
func (h *Handler) GetCardSecrets(c *gin.Context) {
	var productID uint
	rawProductID := strings.TrimSpace(c.Query("product_id"))
	if rawProductID != "" {
		parsed, err := shared.ParseQueryUint(rawProductID, false)
		if err != nil {
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
			return
		}
		productID = parsed
	}
	var skuID uint
	rawSKUID := strings.TrimSpace(c.Query("sku_id"))
	if rawSKUID != "" {
		parsed, err := shared.ParseQueryUint(rawSKUID, false)
		if err != nil {
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
			return
		}
		skuID = parsed
	}
	var batchID uint
	rawBatchID := strings.TrimSpace(c.Query("batch_id"))
	if rawBatchID != "" {
		parsed, err := shared.ParseQueryUint(rawBatchID, false)
		if err != nil {
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
			return
		}
		batchID = parsed
	}
	page, pageSize := shared.ParsePagination(c)
	status := strings.TrimSpace(c.Query("status"))
	secret := strings.TrimSpace(c.Query("secret"))
	batchNo := strings.TrimSpace(c.Query("batch_no"))

	items, total, err := h.CardSecretService.ListCardSecrets(service.ListCardSecretInput{
		ProductID: productID,
		SKUID:     skuID,
		BatchID:   batchID,
		Status:    status,
		Secret:    secret,
		BatchNo:   batchNo,
		Page:      page,
		PageSize:  pageSize,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrProductSKURequired):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductSKUInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_fetch_failed", err)
		}
		return
	}

	pagination := response.BuildPagination(page, pageSize, total)
	response.SuccessWithPage(c, items, pagination)
}

// UpdateCardSecret 更新卡密
func (h *Handler) UpdateCardSecret(c *gin.Context) {
	rawID, err := shared.ParseParamUint(c, "id")
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}

	var req UpdateCardSecretRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	secret := ""
	if req.Secret != nil {
		secret = *req.Secret
	}
	status := ""
	if req.Status != nil {
		status = *req.Status
	}
	offlineSaleProvided := len(req.OfflineSaleAmount) > 0
	var offlineSaleAmount *decimal.Decimal
	if offlineSaleProvided {
		parsed, err := parseOptionalDecimalJSON(req.OfflineSaleAmount)
		if err != nil {
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
			return
		}
		offlineSaleAmount = parsed
	}
	if strings.TrimSpace(secret) == "" && strings.TrimSpace(status) == "" && !offlineSaleProvided {
		shared.RespondError(c, response.CodeBadRequest, "error.bad_request", nil)
		return
	}

	item, err := h.CardSecretService.UpdateCardSecretWithOfflineSale(rawID, secret, status, offlineSaleProvided, offlineSaleAmount)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.card_secret_not_found", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrCardSecretUpdateFailed):
			shared.RespondError(c, response.CodeInternal, "error.card_secret_update_failed", err)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_update_failed", err)
		}
		return
	}

	response.Success(c, item)
}

// BatchUpdateCardSecretStatus 批量更新卡密状态
func (h *Handler) BatchUpdateCardSecretStatus(c *gin.Context) {
	var req BatchUpdateCardSecretStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	offlineSaleAmount, err := parseOptionalDecimalJSON(req.OfflineSaleAmount)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}

	rows, err := h.CardSecretService.BatchUpdateCardSecretStatusWithOfflineSale(req.IDs, req.BatchID, buildCardSecretListInput(req.Filter), req.Status, offlineSaleAmount)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.card_secret_not_found", nil)
		case errors.Is(err, service.ErrCardSecretUpdateFailed):
			shared.RespondError(c, response.CodeInternal, "error.card_secret_update_failed", err)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_update_failed", err)
		}
		return
	}

	response.Success(c, gin.H{
		"affected": rows,
	})
}

// BatchDeleteCardSecrets 批量删除卡密
func (h *Handler) BatchDeleteCardSecrets(c *gin.Context) {
	var req BatchDeleteCardSecretRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	rows, err := h.CardSecretService.BatchDeleteCardSecrets(req.IDs, req.BatchID, buildCardSecretListInput(req.Filter))
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.card_secret_not_found", nil)
		case errors.Is(err, service.ErrCardSecretDeleteFailed):
			shared.RespondError(c, response.CodeInternal, "error.card_secret_delete_failed", err)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_delete_failed", err)
		}
		return
	}

	response.Success(c, gin.H{
		"affected": rows,
	})
}

// ExportCardSecrets 批量导出卡密
func (h *Handler) ExportCardSecrets(c *gin.Context) {
	var req ExportCardSecretRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	content, contentType, err := h.CardSecretService.ExportCardSecrets(req.IDs, req.BatchID, buildCardSecretListInput(req.Filter), req.Format)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.card_secret_not_found", nil)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_fetch_failed", err)
		}
		return
	}

	normalizedFormat := strings.ToLower(strings.TrimSpace(req.Format))
	filename := "card-secrets-" + time.Now().Format("20060102-150405") + "." + normalizedFormat
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", "attachment; filename=\""+filename+"\"")
	c.Data(200, contentType, content)
}

// ExportAvailableCardSecrets 从可用库存中导出卡密并出库
func (h *Handler) ExportAvailableCardSecrets(c *gin.Context) {
	var req ExportAvailableCardSecretRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}

	offlineSaleAmount, err := parseOptionalDecimalJSON(req.OfflineSaleAmount)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}

	result, err := h.CardSecretService.ExportAvailableCardSecrets(service.ExportAvailableCardSecretInput{
		ProductID:         req.ProductID,
		SKUID:             req.SKUID,
		BatchID:           req.BatchID,
		Limit:             req.Limit,
		Format:            req.Format,
		DeleteAfterExport: req.DeleteAfterExport,
		OfflineSaleAmount: offlineSaleAmount,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCardSecretInvalid),
			errors.Is(err, service.ErrProductSKUInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductNotFound),
			errors.Is(err, service.ErrNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.card_secret_not_found", nil)
		case errors.Is(err, service.ErrCardSecretInsufficient):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_insufficient", nil)
		case errors.Is(err, service.ErrCardSecretUpdateFailed):
			shared.RespondError(c, response.CodeInternal, "error.card_secret_update_failed", err)
		case errors.Is(err, service.ErrCardSecretDeleteFailed):
			shared.RespondError(c, response.CodeInternal, "error.card_secret_delete_failed", err)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_fetch_failed", err)
		}
		return
	}

	normalizedFormat := strings.ToLower(strings.TrimSpace(req.Format))
	filename := "card-secrets-available-" + time.Now().Format("20060102-150405") + "." + normalizedFormat
	c.Header("Content-Type", result.ContentType)
	c.Header("Content-Disposition", "attachment; filename=\""+filename+"\"")
	c.Header("X-Exported-Count", strconv.Itoa(result.Count))
	c.Data(200, result.ContentType, result.Content)
}

// GetCardSecretStats 获取库存统计
func (h *Handler) GetCardSecretStats(c *gin.Context) {
	productID, err := shared.ParseQueryUint(c.Query("product_id"), true)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	skuID, err := shared.ParseQueryUint(c.DefaultQuery("sku_id", "0"), false)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	stats, err := h.CardSecretService.GetStats(productID, skuID)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrProductSKURequired):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductSKUInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_stats_failed", err)
		}
		return
	}
	response.Success(c, stats)
}

// GetCardSecretBatches 获取卡密批次列表
func (h *Handler) GetCardSecretBatches(c *gin.Context) {
	productID, err := shared.ParseQueryUint(c.Query("product_id"), true)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	page, pageSize := shared.ParsePagination(c)
	skuID, err := shared.ParseQueryUint(c.DefaultQuery("sku_id", "0"), false)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}

	items, total, err := h.CardSecretService.ListBatches(productID, skuID, page, pageSize)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrProductSKURequired):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrProductSKUInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_batch_fetch_failed", err)
		}
		return
	}
	pagination := response.BuildPagination(page, pageSize, total)
	response.SuccessWithPage(c, items, pagination)
}

// GetCardSecretTemplate 下载导入模板
func (h *Handler) GetCardSecretTemplate(c *gin.Context) {
	content := "secret\nCARD-AAA-0001\nCARD-BBB-0002\n"
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", "attachment; filename=\"card-secrets-template.csv\"")
	c.String(200, content)
}

// UpdateCardSecretBatch 更新卡密批次（单张进货成本与备注）
func (h *Handler) UpdateCardSecretBatch(c *gin.Context) {
	batchID, err := shared.ParseParamUint(c, "id")
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	var req UpdateCardSecretBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	unitCost, err := parseOptionalDecimalJSON(req.UnitCost)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	if unitCost == nil && req.Note == nil {
		shared.RespondError(c, response.CodeBadRequest, "error.bad_request", nil)
		return
	}

	summary, err := h.CardSecretService.UpdateCardSecretBatch(service.UpdateCardSecretBatchInput{
		BatchID:  batchID,
		UnitCost: unitCost,
		Note:     req.Note,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.card_secret_not_found", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_update_failed", err)
		}
		return
	}
	response.Success(c, summary)
}

// GetCardSecretBatchProfits 跨商品获取卡密批次收益列表与汇总
func (h *Handler) GetCardSecretBatchProfits(c *gin.Context) {
	var productID uint
	if raw := strings.TrimSpace(c.Query("product_id")); raw != "" {
		parsed, err := shared.ParseQueryUint(raw, false)
		if err != nil {
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
			return
		}
		productID = parsed
	}
	var skuID uint
	if raw := strings.TrimSpace(c.Query("sku_id")); raw != "" {
		parsed, err := shared.ParseQueryUint(raw, false)
		if err != nil {
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
			return
		}
		skuID = parsed
	}
	batchNo := strings.TrimSpace(c.Query("batch_no"))
	status := strings.TrimSpace(c.Query("status"))
	page, pageSize := shared.ParsePagination(c)

	items, overview, total, err := h.CardSecretService.ListBatchProfits(service.CardSecretBatchProfitListInput{
		ProductID: productID,
		SKUID:     skuID,
		BatchNo:   batchNo,
		Status:    status,
		Page:      page,
		PageSize:  pageSize,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_batch_fetch_failed", err)
		}
		return
	}

	pagination := response.BuildPagination(page, pageSize, total)
	response.Success(c, gin.H{
		"items":      items,
		"overview":   overview,
		"pagination": pagination,
	})
}

// GetCardSecretBatchProfitSettings 获取批次收益全局手续费率设置
func (h *Handler) GetCardSecretBatchProfitSettings(c *gin.Context) {
	setting, err := h.SettingService.GetCardSecretBatchProfitSetting()
	if err != nil {
		shared.RespondError(c, response.CodeInternal, "error.settings_fetch_failed", err)
		return
	}
	response.Success(c, setting)
}

// UpdateCardSecretBatchProfitSettings 更新批次收益全局手续费率与小金库同步设置
func (h *Handler) UpdateCardSecretBatchProfitSettings(c *gin.Context) {
	var req UpdateCardSecretBatchProfitSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	rate, err := parseOptionalDecimalJSON(req.PlatformFeeRate)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	channelRates, err := parseOptionalChannelFeeRatesJSON(req.ChannelFeeRates)
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	setting, err := h.SettingService.UpdateCardSecretBatchProfitSettingWithVault(service.UpdateCardSecretBatchProfitSettingInput{
		PlatformFeeRate:    rate,
		ChannelFeeRates:    channelRates,
		VaultSyncEnabled:   req.VaultSyncEnabled,
		VaultEndpointURL:   req.VaultEndpointURL,
		VaultAPIToken:      req.VaultAPIToken,
		ClearVaultAPIToken: req.ClearVaultAPIToken,
		VaultSubCategory:   req.VaultSubCategory,
		VaultAccount:       req.VaultAccount,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		default:
			shared.RespondError(c, response.CodeInternal, "error.settings_save_failed", err)
		}
		return
	}
	response.Success(c, setting)
}

// SyncCardSecretBatchToVault 手动同步指定卡密批次的真实净利润到小金库
func (h *Handler) SyncCardSecretBatchToVault(c *gin.Context) {
	batchID, err := shared.ParseParamUint(c, "id")
	if err != nil {
		shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		return
	}
	result, err := h.CardSecretService.SyncBatchProfitToVault(c.Request.Context(), batchID)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrNotFound):
			shared.RespondError(c, response.CodeNotFound, "error.card_secret_not_found", nil)
		case errors.Is(err, service.ErrCardSecretInvalid):
			shared.RespondError(c, response.CodeBadRequest, "error.card_secret_invalid", nil)
		case errors.Is(err, service.ErrVaultSyncNotConfigured):
			response.Error(c, response.CodeBadRequest, "请先配置小金库同步地址与 API Token")
		case errors.Is(err, service.ErrVaultSyncFailed):
			response.Error(c, response.CodeInternal, err.Error())
		default:
			shared.RespondError(c, response.CodeInternal, "error.card_secret_update_failed", err)
		}
		return
	}
	response.Success(c, result)
}
