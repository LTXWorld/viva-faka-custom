package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/logger"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/queue"
	"github.com/dujiao-next/internal/repository"

	"github.com/shopspring/decimal"
)

// CardSecretBatchProfitListInput 跨商品批次收益列表查询输入
type CardSecretBatchProfitListInput struct {
	ProductID uint
	SKUID     uint
	BatchNo   string
	Status    string // all | selling | sold_out
	Page      int
	PageSize  int
}

// CardSecretBatchProfitOverview 批次收益汇总统计
type CardSecretBatchProfitOverview struct {
	TotalBatches      int64        `json:"total_batches"`
	SoldOutBatches    int64        `json:"sold_out_batches"`
	TotalCards        int64        `json:"total_cards"`
	SoldCards         int64        `json:"sold_cards"`
	OfflineSoldCards  int64        `json:"offline_sold_cards"`
	AvailableCards    int64        `json:"available_cards"`
	TotalCost         models.Money `json:"total_cost"`
	GrossAmount       models.Money `json:"gross_amount"`
	DiscountAmount    models.Money `json:"discount_amount"`
	PaidAmount        models.Money `json:"paid_amount"`
	RefundedAmount    models.Money `json:"refunded_amount"`
	OfflineRevenue    models.Money `json:"offline_revenue"`
	NetRevenue        models.Money `json:"net_revenue"`
	PlatformFeeRate   models.Money `json:"platform_fee_rate"`
	EffectiveFeeRate  models.Money `json:"effective_fee_rate"`
	PlatformFeeAmount models.Money `json:"platform_fee_amount"`
	RealProfit        models.Money `json:"real_profit"`
	Currency          string       `json:"currency"`
}

// UpdateCardSecretBatchInput 更新卡密批次输入
type UpdateCardSecretBatchInput struct {
	BatchID  uint
	UnitCost *decimal.Decimal
	Note     *string
}

// UpdateCardSecretBatch 更新批次的单张进货成本或备注
func (s *CardSecretService) UpdateCardSecretBatch(input UpdateCardSecretBatchInput) (*CardSecretBatchSummary, error) {
	if input.BatchID == 0 || s.batchRepo == nil {
		return nil, ErrCardSecretInvalid
	}
	batch, err := s.batchRepo.GetByID(input.BatchID)
	if err != nil {
		return nil, ErrCardSecretBatchFetchFailed
	}
	if batch == nil {
		return nil, ErrNotFound
	}
	if input.UnitCost != nil {
		cost := input.UnitCost.Round(2)
		if cost.LessThan(decimal.Zero) {
			return nil, ErrCardSecretInvalid
		}
		batch.UnitCost = models.NewMoneyFromDecimal(cost)
	}
	if input.Note != nil {
		batch.Note = strings.TrimSpace(*input.Note)
	}
	batch.UpdatedAt = time.Now()
	if err := s.batchRepo.Update(batch); err != nil {
		return nil, ErrCardSecretUpdateFailed
	}

	summaries, err := s.buildBatchSummaries([]models.CardSecretBatch{*batch})
	if err != nil || len(summaries) == 0 {
		return nil, ErrCardSecretBatchFetchFailed
	}
	return &summaries[0], nil
}

// ListBatchProfits 跨商品查询批次收益明细与汇总
func (s *CardSecretService) ListBatchProfits(input CardSecretBatchProfitListInput) ([]CardSecretBatchSummary, CardSecretBatchProfitOverview, int64, error) {
	if s.batchRepo == nil {
		return nil, CardSecretBatchProfitOverview{}, 0, ErrCardSecretBatchFetchFailed
	}
	statusFilter := strings.ToLower(strings.TrimSpace(input.Status))
	if statusFilter != "" && statusFilter != "all" && statusFilter != "selling" && statusFilter != "sold_out" {
		return nil, CardSecretBatchProfitOverview{}, 0, ErrCardSecretInvalid
	}

	allBatches, _, err := s.batchRepo.List(repository.CardSecretBatchListFilter{
		ProductID: input.ProductID,
		SKUID:     input.SKUID,
		BatchNo:   strings.TrimSpace(input.BatchNo),
	})
	if err != nil {
		return nil, CardSecretBatchProfitOverview{}, 0, ErrCardSecretBatchFetchFailed
	}

	feeRate := s.resolvePlatformFeeRate()
	defaultCurrency := s.resolveDefaultCurrency()
	overview := CardSecretBatchProfitOverview{
		PlatformFeeRate:  models.NewMoneyFromDecimal(feeRate),
		EffectiveFeeRate: models.NewMoneyFromDecimal(feeRate),
		Currency:         defaultCurrency,
	}
	if len(allBatches) == 0 {
		return []CardSecretBatchSummary{}, overview, 0, nil
	}

	allSummaries, err := s.buildBatchSummaries(allBatches)
	if err != nil {
		return nil, overview, 0, ErrCardSecretBatchFetchFailed
	}

	filtered := make([]CardSecretBatchSummary, 0, len(allSummaries))
	for _, item := range allSummaries {
		if statusFilter == "sold_out" && !item.IsSoldOut {
			continue
		}
		if statusFilter == "selling" && item.IsSoldOut {
			continue
		}
		filtered = append(filtered, item)
	}

	var (
		totalCost      = decimal.Zero
		grossAmount    = decimal.Zero
		discountAmount = decimal.Zero
		paidAmount     = decimal.Zero
		refundedAmount = decimal.Zero
		offlineRevenue = decimal.Zero
		netRevenue     = decimal.Zero
		platformFee    = decimal.Zero
		realProfit     = decimal.Zero
	)
	for _, item := range filtered {
		overview.TotalBatches++
		if item.IsSoldOut {
			overview.SoldOutBatches++
		}
		overview.TotalCards += item.TotalCount
		overview.SoldCards += item.SoldCardCount
		overview.OfflineSoldCards += item.OfflineSoldCount
		overview.AvailableCards += item.AvailableCount
		totalCost = totalCost.Add(item.TotalCost.Decimal)
		grossAmount = grossAmount.Add(item.GrossAmount.Decimal)
		discountAmount = discountAmount.Add(item.DiscountAmount.Decimal)
		paidAmount = paidAmount.Add(item.PaidAmount.Decimal)
		refundedAmount = refundedAmount.Add(item.RefundedAmount.Decimal)
		offlineRevenue = offlineRevenue.Add(item.OfflineRevenue.Decimal)
		netRevenue = netRevenue.Add(item.NetRevenue.Decimal)
		platformFee = platformFee.Add(item.PlatformFeeAmount.Decimal)
		realProfit = realProfit.Add(item.RealProfit.Decimal)
		if overview.Currency == "" && item.Currency != "" {
			overview.Currency = item.Currency
		}
	}
	overview.TotalCost = models.NewMoneyFromDecimal(totalCost.Round(2))
	overview.GrossAmount = models.NewMoneyFromDecimal(grossAmount.Round(2))
	overview.DiscountAmount = models.NewMoneyFromDecimal(discountAmount.Round(2))
	overview.PaidAmount = models.NewMoneyFromDecimal(paidAmount.Round(2))
	overview.RefundedAmount = models.NewMoneyFromDecimal(refundedAmount.Round(2))
	overview.OfflineRevenue = models.NewMoneyFromDecimal(offlineRevenue.Round(2))
	overview.NetRevenue = models.NewMoneyFromDecimal(netRevenue.Round(2))
	overview.PlatformFeeAmount = models.NewMoneyFromDecimal(platformFee.Round(2))
	if paidAmount.GreaterThan(decimal.Zero) {
		overview.EffectiveFeeRate = models.NewMoneyFromDecimal(platformFee.Mul(decimal.NewFromInt(100)).Div(paidAmount).Round(2))
	} else {
		overview.EffectiveFeeRate = models.NewMoneyFromDecimal(feeRate)
	}
	overview.RealProfit = models.NewMoneyFromDecimal(realProfit.Round(2))

	total := int64(len(filtered))
	page := input.Page
	if page < 1 {
		page = 1
	}
	pageSize := input.PageSize
	if pageSize <= 0 {
		return filtered, overview, total, nil
	}
	start := (page - 1) * pageSize
	if start >= len(filtered) {
		return []CardSecretBatchSummary{}, overview, total, nil
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[start:end], overview, total, nil
}

// CheckAndNotifySoldOutBatches 检查交付涉及的批次是否已售罄，若售罄且未发送过通知则发送 Telegram/通知中心推送
func (s *CardSecretService) CheckAndNotifySoldOutBatches(batchIDs []uint) {
	if s == nil || s.batchRepo == nil || s.secretRepo == nil || len(batchIDs) == 0 {
		return
	}
	uniqueIDs := normalizeCardSecretIDs(batchIDs)
	if len(uniqueIDs) == 0 {
		return
	}

	countRows, err := s.secretRepo.CountByBatchIDs(uniqueIDs)
	if err != nil {
		logger.Warnw("card_secret_batch_sold_out_count_failed", "batch_ids", uniqueIDs, "error", err)
		return
	}
	type counter struct {
		available int64
		reserved  int64
		used      int64
	}
	counts := make(map[uint]counter, len(uniqueIDs))
	for _, row := range countRows {
		c := counts[row.BatchID]
		switch row.Status {
		case models.CardSecretStatusAvailable:
			c.available = row.Total
		case models.CardSecretStatusReserved:
			c.reserved = row.Total
		case models.CardSecretStatusUsed:
			c.used = row.Total
		}
		counts[row.BatchID] = c
	}

	now := time.Now()
	for _, batchID := range uniqueIDs {
		c := counts[batchID]
		// 仅当该批次存在已使用卡密且无剩余可用/占用库存时视为售罄
		if c.available > 0 || c.reserved > 0 || c.used <= 0 {
			continue
		}
		batch, err := s.batchRepo.GetByID(batchID)
		if err != nil || batch == nil || batch.SoldOutNotifiedAt != nil {
			continue
		}
		claimed, err := s.batchRepo.MarkSoldOutNotified(batchID, now)
		if err != nil {
			logger.Warnw("card_secret_batch_mark_notified_failed", "batch_id", batchID, "error", err)
			continue
		}
		if !claimed {
			continue
		}
		batch.SoldOutNotifiedAt = &now
		s.notifyBatchSoldOut(*batch)
		s.tryAutoSyncSoldOutBatchToVault(*batch)
	}
}

func (s *CardSecretService) notifyBatchSoldOut(batch models.CardSecretBatch) {
	if s.notificationService == nil {
		return
	}
	summaries, err := s.buildBatchSummaries([]models.CardSecretBatch{batch})
	if err != nil || len(summaries) == 0 {
		logger.Warnw("card_secret_batch_sold_out_summary_failed", "batch_id", batch.ID, "error", err)
		return
	}
	summary := summaries[0]

	locale := constants.LocaleZhCN
	if s.settingService != nil {
		if setting, err := s.settingService.GetNotificationCenterSetting(); err == nil && strings.TrimSpace(setting.DefaultLocale) != "" {
			locale = setting.DefaultLocale
		}
	}

	productName := pickLocalizedJSONText(summary.ProductTitle, locale)
	if productName == "" {
		productName = fmt.Sprintf("#%d", summary.ProductID)
	}
	skuLabel := formatBatchSKULabel(summary.SKUCode, summary.SKUSpecValues, summary.SKUID)

	onlineSoldCount := summary.SoldCardCount - summary.OfflineSoldCount
	if onlineSoldCount < 0 {
		onlineSoldCount = 0
	}

	data := models.JSON{
		"product_id":          summary.ProductID,
		"product_name":        productName,
		"sku_id":              summary.SKUID,
		"sku_label":           skuLabel,
		"batch_id":            summary.ID,
		"batch_no":            summary.BatchNo,
		"total_count":         summary.TotalCount,
		"sold_count":          summary.SoldCardCount,
		"online_sold_count":   onlineSoldCount,
		"offline_sold_count":  summary.OfflineSoldCount,
		"used_count":          summary.UsedCount,
		"sold_order_count":    summary.SoldOrderCount,
		"unit_cost":           summary.UnitCost.String(),
		"total_cost":          summary.TotalCost.String(),
		"gross_amount":        summary.GrossAmount.String(),
		"discount_amount":     summary.DiscountAmount.String(),
		"paid_amount":         summary.PaidAmount.String(),
		"refunded_amount":     summary.RefundedAmount.String(),
		"offline_revenue":     summary.OfflineRevenue.String(),
		"net_revenue":         summary.NetRevenue.String(),
		"platform_fee_rate":   summary.PlatformFeeRate.String(),
		"platform_fee_amount": summary.PlatformFeeAmount.String(),
		"real_profit":         summary.RealProfit.String(),
		"profit_margin":       summary.ProfitMargin,
		"currency":            summary.Currency,
		"note":                summary.Note,
	}

	if s.notificationService.HasQueue() {
		if err := s.notificationService.Enqueue(NotificationEnqueueInput{
			EventType: constants.NotificationEventCardSecretBatchSoldOut,
			BizType:   "card_secret_batch",
			BizID:     summary.ID,
			Locale:    locale,
			Data:      data,
		}); err != nil {
			logger.Warnw("card_secret_batch_sold_out_enqueue_failed", "batch_id", summary.ID, "error", err)
		}
		return
	}

	if err := s.notificationService.Dispatch(context.Background(), queue.NotificationDispatchPayload{
		EventType: constants.NotificationEventCardSecretBatchSoldOut,
		BizType:   "card_secret_batch",
		BizID:     summary.ID,
		Locale:    locale,
		Data:      notificationJSONToMap(data),
	}); err != nil {
		logger.Warnw("card_secret_batch_sold_out_dispatch_failed", "batch_id", summary.ID, "error", err)
	}
}

func (s *CardSecretService) buildBatchSummaries(batches []models.CardSecretBatch) ([]CardSecretBatchSummary, error) {
	if len(batches) == 0 {
		return []CardSecretBatchSummary{}, nil
	}

	batchIDs := make([]uint, 0, len(batches))
	productIDSet := make(map[uint]struct{}, len(batches))
	skuIDSet := make(map[uint]struct{}, len(batches))
	for _, b := range batches {
		batchIDs = append(batchIDs, b.ID)
		if b.ProductID > 0 {
			productIDSet[b.ProductID] = struct{}{}
		}
		if b.SKUID > 0 {
			skuIDSet[b.SKUID] = struct{}{}
		}
	}

	countRows, err := s.secretRepo.CountByBatchIDs(batchIDs)
	if err != nil {
		return nil, err
	}
	type batchCounter struct {
		available int64
		reserved  int64
		used      int64
	}
	counterMap := make(map[uint]batchCounter, len(batchIDs))
	for _, row := range countRows {
		c := counterMap[row.BatchID]
		switch row.Status {
		case models.CardSecretStatusAvailable:
			c.available = row.Total
		case models.CardSecretStatusReserved:
			c.reserved = row.Total
		case models.CardSecretStatusUsed:
			c.used = row.Total
		}
		counterMap[row.BatchID] = c
	}

	// 批量查询商品与 SKU 元信息
	productMap := make(map[uint]models.Product, len(productIDSet))
	if s.productRepo != nil && len(productIDSet) > 0 {
		pids := make([]uint, 0, len(productIDSet))
		for id := range productIDSet {
			pids = append(pids, id)
		}
		if products, err := s.productRepo.ListByIDs(pids); err == nil {
			for _, p := range products {
				productMap[p.ID] = p
			}
		}
	}
	skuMap := make(map[uint]models.ProductSKU, len(skuIDSet))
	if s.productSKURepo != nil && len(skuIDSet) > 0 {
		sids := make([]uint, 0, len(skuIDSet))
		for id := range skuIDSet {
			sids = append(sids, id)
		}
		if skus, err := s.productSKURepo.ListByIDs(sids); err == nil {
			for _, sku := range skus {
				skuMap[sku.ID] = sku
			}
		}
	}

	profitSetting := s.resolveBatchProfitSetting()
	defaultFeeRate := profitSetting.PlatformFeeRate.Decimal.Round(2)
	channelFeeRates := profitSetting.ChannelFeeRateMap()
	hundred := decimal.NewFromInt(100)

	// 计算每个批次的订单销售与私下售卖收益分摊
	type batchFinancial struct {
		soldOrders   map[uint]struct{}
		soldCards    int64
		offlineCards int64
		offlineRev   decimal.Decimal
		gross        decimal.Decimal
		discount     decimal.Decimal
		paid         decimal.Decimal
		refunded     decimal.Decimal
		platformFee  decimal.Decimal
		feeRates     map[string]struct{}
		currency     string
	}
	financialMap := make(map[uint]*batchFinancial, len(batchIDs))
	getFin := func(batchID uint) *batchFinancial {
		f, ok := financialMap[batchID]
		if !ok {
			f = &batchFinancial{
				soldOrders:  make(map[uint]struct{}),
				offlineRev:  decimal.Zero,
				gross:       decimal.Zero,
				discount:    decimal.Zero,
				paid:        decimal.Zero,
				refunded:    decimal.Zero,
				platformFee: decimal.Zero,
				feeRates:    make(map[string]struct{}),
			}
			financialMap[batchID] = f
		}
		return f
	}

	resolveFallbackUnitPrice := func(productID, skuID uint) decimal.Decimal {
		if skuID > 0 {
			if sku, ok := skuMap[skuID]; ok && sku.PriceAmount.Decimal.GreaterThan(decimal.Zero) {
				return sku.PriceAmount.Decimal.Round(2)
			}
		}
		if p, ok := productMap[productID]; ok && p.PriceAmount.Decimal.GreaterThan(decimal.Zero) {
			return p.PriceAmount.Decimal.Round(2)
		}
		return decimal.Zero
	}

	usedSecrets, err := s.secretRepo.ListUsedByBatchIDs(batchIDs)
	if err != nil {
		return nil, err
	}
	if len(usedSecrets) > 0 {
		orderIDSet := make(map[uint]struct{})
		for _, sec := range usedSecrets {
			if sec.OrderID != nil && *sec.OrderID > 0 {
				orderIDSet[*sec.OrderID] = struct{}{}
				continue
			}
			// 无关联订单的已使用卡密按私下售卖核算（0 手续费）
			if sec.BatchID == nil || *sec.BatchID == 0 {
				continue
			}
			fin := getFin(*sec.BatchID)
			fin.soldCards++
			fin.offlineCards++
			fallbackPrice := resolveFallbackUnitPrice(sec.ProductID, sec.SKUID)
			saleAmount := fallbackPrice
			if sec.OfflineSaleAmount != nil {
				saleAmount = sec.OfflineSaleAmount.Decimal.Round(2)
				if saleAmount.LessThan(decimal.Zero) {
					saleAmount = decimal.Zero
				}
			}
			grossUnit := fallbackPrice
			if grossUnit.LessThan(saleAmount) {
				grossUnit = saleAmount
			}
			fin.offlineRev = fin.offlineRev.Add(saleAmount)
			fin.gross = fin.gross.Add(grossUnit)
			if disc := grossUnit.Sub(saleAmount); disc.GreaterThan(decimal.Zero) {
				fin.discount = fin.discount.Add(disc)
			}
		}
		if len(orderIDSet) > 0 && s.orderRepo != nil {
			orderIDs := make([]uint, 0, len(orderIDSet))
			for oid := range orderIDSet {
				orderIDs = append(orderIDs, oid)
			}
			orders, err := s.orderRepo.GetByIDsWithItems(orderIDs)
			if err != nil {
				return nil, err
			}
			orderMap := make(map[uint]models.Order, len(orders))
			paymentLookupOrderIDSet := make(map[uint]struct{}, len(orders))
			for _, o := range orders {
				orderMap[o.ID] = o
				paymentLookupOrderIDSet[o.ID] = struct{}{}
				if o.ParentID != nil && *o.ParentID > 0 {
					paymentLookupOrderIDSet[*o.ParentID] = struct{}{}
				}
			}

			paymentChannelByOrderID := make(map[uint]uint)
			if s.paymentRepo != nil && len(paymentLookupOrderIDSet) > 0 {
				lookupIDs := make([]uint, 0, len(paymentLookupOrderIDSet))
				for oid := range paymentLookupOrderIDSet {
					lookupIDs = append(lookupIDs, oid)
				}
				if payments, err := s.paymentRepo.ListSuccessByOrderIDs(lookupIDs); err == nil {
					for _, p := range payments {
						if p.ChannelID > 0 {
							paymentChannelByOrderID[p.OrderID] = p.ChannelID
						}
					}
				} else {
					logger.Warnw("card_secret_batch_profit_list_payments_failed", "error", err)
				}
			}

			resolveOrderFeeRate := func(order models.Order) decimal.Decimal {
				var channelID uint
				if order.ParentID != nil && *order.ParentID > 0 {
					channelID = paymentChannelByOrderID[*order.ParentID]
				}
				if channelID == 0 {
					channelID = paymentChannelByOrderID[order.ID]
				}
				if channelID > 0 {
					if rate, ok := channelFeeRates[channelID]; ok {
						return rate
					}
					return defaultFeeRate
				}
				// 纯钱包支付（无在线实付）不产生第三方支付渠道手续费
				if order.WalletPaidAmount.Decimal.GreaterThan(decimal.Zero) && order.OnlinePaidAmount.Decimal.LessThanOrEqual(decimal.Zero) {
					return decimal.Zero
				}
				return defaultFeeRate
			}

			// 查询涉及订单下的所有已售卡密，用于准确确定每个订单每个 (product_id, sku_id) 的卡密分母
			allOrderUsedSecrets, err := s.secretRepo.ListUsedByOrderIDs(orderIDs)
			if err != nil {
				return nil, err
			}
			orderItemTotalSecrets := make(map[string]int64)
			for _, sec := range allOrderUsedSecrets {
				if sec.OrderID == nil || *sec.OrderID == 0 {
					continue
				}
				key := fmt.Sprintf("%d:%d:%d", *sec.OrderID, sec.ProductID, sec.SKUID)
				orderItemTotalSecrets[key]++
			}

			// 按 (batchID, orderID, productID, skuID) 聚合本批次在该订单中贡献的卡密数量
			type batchOrderItemKey struct {
				batchID   uint
				orderID   uint
				productID uint
				skuID     uint
			}
			batchOrderCounts := make(map[batchOrderItemKey]int64)
			for _, sec := range usedSecrets {
				if sec.BatchID == nil || *sec.BatchID == 0 || sec.OrderID == nil || *sec.OrderID == 0 {
					continue
				}
				k := batchOrderItemKey{
					batchID:   *sec.BatchID,
					orderID:   *sec.OrderID,
					productID: sec.ProductID,
					skuID:     sec.SKUID,
				}
				batchOrderCounts[k]++
			}

			for k, cardCount := range batchOrderCounts {
				order, ok := orderMap[k.orderID]
				if !ok || !isOrderCountableForBatchProfit(order) {
					continue
				}
				fin := getFin(k.batchID)
				fin.soldOrders[order.ID] = struct{}{}
				fin.soldCards += cardCount
				if fin.currency == "" && strings.TrimSpace(order.Currency) != "" {
					fin.currency = strings.TrimSpace(order.Currency)
				}

				allocGross, allocDiscount, allocPaid, allocRefund := allocateOrderAmountsForBatch(
					order,
					k.productID,
					k.skuID,
					cardCount,
					orderItemTotalSecrets[fmt.Sprintf("%d:%d:%d", k.orderID, k.productID, k.skuID)],
				)
				fin.gross = fin.gross.Add(allocGross)
				fin.discount = fin.discount.Add(allocDiscount)
				fin.paid = fin.paid.Add(allocPaid)
				fin.refunded = fin.refunded.Add(allocRefund)

				if allocPaid.GreaterThan(decimal.Zero) {
					orderFeeRate := resolveOrderFeeRate(order)
					feeBase := allocPaid
					// 若为钱包+在线混合支付，仅对在线实付部分计提渠道手续费
					if order.WalletPaidAmount.Decimal.GreaterThan(decimal.Zero) &&
						order.OnlinePaidAmount.Decimal.GreaterThan(decimal.Zero) &&
						order.TotalAmount.Decimal.GreaterThan(decimal.Zero) {
						feeBase = allocPaid.Mul(order.OnlinePaidAmount.Decimal).Div(order.TotalAmount.Decimal)
						if feeBase.GreaterThan(allocPaid) {
							feeBase = allocPaid
						}
					}
					fin.feeRates[orderFeeRate.Round(2).StringFixed(2)] = struct{}{}
					if orderFeeRate.GreaterThan(decimal.Zero) && feeBase.GreaterThan(decimal.Zero) {
						fin.platformFee = fin.platformFee.Add(feeBase.Mul(orderFeeRate).Div(hundred))
					}
				}
			}
		}
	}

	defaultCurrency := s.resolveDefaultCurrency()

	result := make([]CardSecretBatchSummary, 0, len(batches))
	for _, item := range batches {
		c := counterMap[item.ID]
		currentCount := c.available + c.reserved + c.used
		// 批次总成本按批次总卡密数（入库总数，若为 0 则回退当前统计数）× 单张进货成本计算
		costQuantity := int64(item.TotalCount)
		if costQuantity <= 0 {
			costQuantity = currentCount
		}
		unitCost := item.UnitCost.Decimal.Round(2)
		totalCost := unitCost.Mul(decimal.NewFromInt(costQuantity)).Round(2)

		fin := financialMap[item.ID]
		gross := decimal.Zero
		discount := decimal.Zero
		paid := decimal.Zero
		refunded := decimal.Zero
		offlineRev := decimal.Zero
		platformFee := decimal.Zero
		effectiveFeeRate := defaultFeeRate
		soldOrderCount := int64(0)
		soldCardCount := int64(0)
		offlineSoldCount := int64(0)
		currency := defaultCurrency
		if fin != nil {
			gross = fin.gross.Round(2)
			discount = fin.discount.Round(2)
			paid = fin.paid.Round(2)
			refunded = fin.refunded.Round(2)
			offlineRev = fin.offlineRev.Round(2)
			platformFee = fin.platformFee.Round(2)
			soldOrderCount = int64(len(fin.soldOrders))
			soldCardCount = fin.soldCards
			offlineSoldCount = fin.offlineCards
			if fin.currency != "" {
				currency = fin.currency
			}
			if paid.GreaterThan(decimal.Zero) {
				if len(fin.feeRates) == 1 {
					for rateStr := range fin.feeRates {
						if parsed, err := decimal.NewFromString(rateStr); err == nil {
							effectiveFeeRate = parsed.Round(2)
						}
					}
				} else if len(fin.feeRates) > 1 {
					effectiveFeeRate = platformFee.Mul(hundred).Div(paid).Round(2)
				}
			}
		}
		// 有效实收 = (线上订单实付 - 退款) + 私下售卖实收（0手续费）
		netRevenue := paid.Sub(refunded).Add(offlineRev).Round(2)
		realProfit := netRevenue.Sub(platformFee).Sub(totalCost).Round(2)

		profitMargin := "0.00"
		if netRevenue.GreaterThan(decimal.Zero) {
			profitMargin = realProfit.Mul(hundred).Div(netRevenue).Round(2).StringFixed(2)
		}

		var productTitle models.JSON
		if p, ok := productMap[item.ProductID]; ok {
			productTitle = p.TitleJSON
		}
		var skuCode string
		var skuSpec models.JSON
		if sku, ok := skuMap[item.SKUID]; ok {
			skuCode = sku.SKUCode
			skuSpec = sku.SpecValuesJSON
		}

		isSoldOut := currentCount > 0 && c.available == 0 && c.reserved == 0

		result = append(result, CardSecretBatchSummary{
			ID:                item.ID,
			ProductID:         item.ProductID,
			ProductTitle:      productTitle,
			SKUID:             item.SKUID,
			SKUCode:           skuCode,
			SKUSpecValues:     skuSpec,
			Name:              "",
			BatchNo:           item.BatchNo,
			Source:            item.Source,
			Note:              item.Note,
			TotalCount:        currentCount,
			BatchTotalCount:   item.TotalCount,
			AvailableCount:    c.available,
			ReservedCount:     c.reserved,
			UsedCount:         c.used,
			SoldOrderCount:    soldOrderCount,
			SoldCardCount:     soldCardCount,
			OfflineSoldCount:  offlineSoldCount,
			OfflineRevenue:    models.NewMoneyFromDecimal(offlineRev),
			UnitCost:          models.NewMoneyFromDecimal(unitCost),
			TotalCost:         models.NewMoneyFromDecimal(totalCost),
			GrossAmount:       models.NewMoneyFromDecimal(gross),
			DiscountAmount:    models.NewMoneyFromDecimal(discount),
			PaidAmount:        models.NewMoneyFromDecimal(paid),
			RefundedAmount:    models.NewMoneyFromDecimal(refunded),
			NetRevenue:        models.NewMoneyFromDecimal(netRevenue),
			PlatformFeeRate:   models.NewMoneyFromDecimal(effectiveFeeRate),
			PlatformFeeAmount: models.NewMoneyFromDecimal(platformFee),
			RealProfit:        models.NewMoneyFromDecimal(realProfit),
			ProfitMargin:      profitMargin,
			Currency:          currency,
			IsSoldOut:          isSoldOut,
			SoldOutNotifiedAt:  item.SoldOutNotifiedAt,
			VaultSyncedAt:      item.VaultSyncedAt,
			VaultSyncedAmount:  item.VaultSyncedAmount,
			VaultTransactionID: item.VaultTransactionID,
			VaultSyncError:     item.VaultSyncError,
			CreatedAt:          item.CreatedAt,
		})
	}
	return result, nil
}

func isOrderCountableForBatchProfit(order models.Order) bool {
	if order.PaidAt != nil {
		return true
	}
	switch strings.TrimSpace(order.Status) {
	case constants.OrderStatusPaid,
		constants.OrderStatusFulfilling,
		constants.OrderStatusPartiallyDelivered,
		constants.OrderStatusDelivered,
		constants.OrderStatusCompleted,
		constants.OrderStatusPartiallyRefunded,
		constants.OrderStatusRefunded:
		return true
	default:
		return false
	}
}

// allocateOrderAmountsForBatch 将订单的原价、优惠、实付和退款按商品项权重与卡密份数精确分摊到批次
func allocateOrderAmountsForBatch(
	order models.Order,
	productID uint,
	skuID uint,
	batchCardCount int64,
	orderItemSecretCount int64,
) (gross, discount, paid, refunded decimal.Decimal) {
	if batchCardCount <= 0 {
		return decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
	}

	orderPaid := order.TotalAmount.Decimal
	if orderPaid.LessThan(decimal.Zero) {
		orderPaid = decimal.Zero
	}
	orderRefunded := order.RefundedAmount.Decimal
	if orderRefunded.LessThan(decimal.Zero) {
		orderRefunded = decimal.Zero
	}
	orderOriginal := order.OriginalAmount.Decimal
	if orderOriginal.LessThanOrEqual(decimal.Zero) {
		orderOriginal = orderPaid
	}

	// 若订单无明细项，按卡密份数兜底分摊整单
	if len(order.Items) == 0 {
		denom := orderItemSecretCount
		if denom < batchCardCount {
			denom = batchCardCount
		}
		ratio := decimal.NewFromInt(batchCardCount).Div(decimal.NewFromInt(denom))
		gross = orderOriginal.Mul(ratio)
		paid = orderPaid.Mul(ratio)
		refunded = orderRefunded.Mul(ratio)
		discount = gross.Sub(paid)
		if discount.LessThan(decimal.Zero) {
			discount = decimal.Zero
		}
		return gross, discount, paid, refunded
	}

	// 计算所有订单项的原价和净小计，以及匹配 (productID, skuID) 的订单项聚合值
	var (
		totalItemsNet    = decimal.Zero
		totalItemsGross  = decimal.Zero
		matchedNet       = decimal.Zero
		matchedGross     = decimal.Zero
		matchedQuantity  int64
		matchedItemCount int
	)
	for _, it := range order.Items {
		itemGross := it.OriginalTotalPrice.Decimal
		if itemGross.LessThanOrEqual(decimal.Zero) {
			itemGross = it.TotalPrice.Decimal
		}
		itemNet := it.TotalPrice.Decimal.
			Sub(it.CouponDiscount.Decimal).
			Sub(it.MemberDiscount.Decimal).
			Sub(it.PromotionDiscount.Decimal).
			Sub(it.WholesaleDiscount.Decimal)
		if itemNet.LessThan(decimal.Zero) {
			itemNet = decimal.Zero
		}
		totalItemsGross = totalItemsGross.Add(itemGross)
		totalItemsNet = totalItemsNet.Add(itemNet)

		if it.ProductID == productID && (skuID == 0 || it.SKUID == skuID || it.SKUID == 0) {
			matchedItemCount++
			matchedQuantity += int64(it.Quantity)
			matchedGross = matchedGross.Add(itemGross)
			matchedNet = matchedNet.Add(itemNet)
		}
	}

	var itemAllocatedGross, itemAllocatedPaid, itemAllocatedRefund decimal.Decimal
	if matchedItemCount == 0 || matchedItemCount == len(order.Items) {
		// 单商品订单（绝大多数情况）直接取整单金额，零舍入误差
		itemAllocatedGross = orderOriginal
		if matchedGross.GreaterThan(decimal.Zero) && len(order.Items) == matchedItemCount {
			itemAllocatedGross = matchedGross
		}
		itemAllocatedPaid = orderPaid
		itemAllocatedRefund = orderRefunded
	} else {
		itemAllocatedGross = matchedGross
		var weight decimal.Decimal
		if totalItemsNet.GreaterThan(decimal.Zero) {
			weight = matchedNet.Div(totalItemsNet)
		} else if totalItemsGross.GreaterThan(decimal.Zero) {
			weight = matchedGross.Div(totalItemsGross)
		} else {
			weight = decimal.NewFromInt(int64(matchedItemCount)).Div(decimal.NewFromInt(int64(len(order.Items))))
		}
		itemAllocatedPaid = orderPaid.Mul(weight)
		itemAllocatedRefund = orderRefunded.Mul(weight)
	}

	denom := matchedQuantity
	if orderItemSecretCount > denom {
		denom = orderItemSecretCount
	}
	if batchCardCount > denom {
		denom = batchCardCount
	}
	ratio := decimal.NewFromInt(batchCardCount).Div(decimal.NewFromInt(denom))
	gross = itemAllocatedGross.Mul(ratio)
	paid = itemAllocatedPaid.Mul(ratio)
	refunded = itemAllocatedRefund.Mul(ratio)
	discount = gross.Sub(paid)
	if discount.LessThan(decimal.Zero) {
		discount = decimal.Zero
	}
	return gross, discount, paid, refunded
}

func (s *CardSecretService) resolveBatchProfitSetting() CardSecretBatchProfitSetting {
	fallback := CardSecretBatchProfitDefaultSetting()
	if s.settingService == nil {
		return fallback
	}
	setting, err := s.settingService.GetCardSecretBatchProfitSetting()
	if err != nil {
		return fallback
	}
	return setting
}

func (s *CardSecretService) resolvePlatformFeeRate() decimal.Decimal {
	return s.resolveBatchProfitSetting().PlatformFeeRate.Decimal.Round(2)
}

func (s *CardSecretService) resolveDefaultCurrency() string {
	if s.settingService == nil {
		return constants.SiteCurrencyDefault
	}
	currency, err := s.settingService.GetSiteCurrency(constants.SiteCurrencyDefault)
	if err != nil || strings.TrimSpace(currency) == "" {
		return constants.SiteCurrencyDefault
	}
	return strings.TrimSpace(currency)
}

func pickLocalizedJSONText(raw models.JSON, locale string) string {
	if len(raw) == 0 {
		return ""
	}
	candidates := []string{
		strings.TrimSpace(locale),
		constants.LocaleZhCN,
		constants.LocaleZhTW,
		constants.LocaleEnUS,
	}
	for _, key := range candidates {
		if key == "" {
			continue
		}
		if val, ok := raw[key]; ok {
			if text := strings.TrimSpace(fmt.Sprintf("%v", val)); text != "" {
				return text
			}
		}
	}
	for _, val := range raw {
		if text := strings.TrimSpace(fmt.Sprintf("%v", val)); text != "" {
			return text
		}
	}
	return ""
}

func formatBatchSKULabel(skuCode string, specValues models.JSON, skuID uint) string {
	code := strings.TrimSpace(skuCode)
	parts := make([]string, 0, len(specValues))
	if len(specValues) > 0 {
		keys := make([]string, 0, len(specValues))
		for k := range specValues {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			val := strings.TrimSpace(fmt.Sprintf("%v", specValues[k]))
			if val == "" {
				continue
			}
			parts = append(parts, fmt.Sprintf("%s:%s", strings.TrimSpace(k), val))
		}
	}
	spec := strings.Join(parts, " / ")
	if code != "" && spec != "" {
		return code + " · " + spec
	}
	if code != "" {
		return code
	}
	if spec != "" {
		return spec
	}
	if skuID > 0 {
		return fmt.Sprintf("#%d", skuID)
	}
	return "-"
}
