package service

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"

	"github.com/shopspring/decimal"
)

const (
	// DefaultCardSecretBatchPlatformFeeRate 默认支付平台手续费率（百分比）
	DefaultCardSecretBatchPlatformFeeRate = "1.58"
)

// CardSecretBatchProfitSetting 卡密批次收益核算全局设置
type CardSecretBatchProfitSetting struct {
	PlatformFeeRate models.Money `json:"platform_fee_rate"`
}

// CardSecretBatchProfitDefaultSetting 默认批次收益核算设置
func CardSecretBatchProfitDefaultSetting() CardSecretBatchProfitSetting {
	rate, _ := decimal.NewFromString(DefaultCardSecretBatchPlatformFeeRate)
	return CardSecretBatchProfitSetting{
		PlatformFeeRate: models.NewMoneyFromDecimal(rate.Round(2)),
	}
}

// GetCardSecretBatchProfitSetting 获取卡密批次收益核算全局设置
func (s *SettingService) GetCardSecretBatchProfitSetting() (CardSecretBatchProfitSetting, error) {
	fallback := CardSecretBatchProfitDefaultSetting()
	if s == nil {
		return fallback, nil
	}
	value, err := s.GetByKey(constants.SettingKeyCardSecretBatchProfitConfig)
	if err != nil {
		return fallback, err
	}
	if value == nil {
		return fallback, nil
	}
	return cardSecretBatchProfitSettingFromJSON(value, fallback), nil
}

// UpdateCardSecretBatchProfitSetting 更新卡密批次收益核算全局设置
func (s *SettingService) UpdateCardSecretBatchProfitSetting(platformFeeRate decimal.Decimal) (CardSecretBatchProfitSetting, error) {
	normalized := platformFeeRate.Round(2)
	if normalized.LessThan(decimal.Zero) || normalized.GreaterThan(decimal.NewFromInt(100)) {
		return CardSecretBatchProfitSetting{}, ErrCardSecretInvalid
	}
	setting := CardSecretBatchProfitSetting{
		PlatformFeeRate: models.NewMoneyFromDecimal(normalized),
	}
	if s == nil {
		return setting, nil
	}
	if _, err := s.Update(constants.SettingKeyCardSecretBatchProfitConfig, map[string]interface{}{
		"platform_fee_rate": normalized.StringFixed(2),
	}); err != nil {
		return CardSecretBatchProfitSetting{}, err
	}
	return setting, nil
}

func cardSecretBatchProfitSettingFromJSON(raw models.JSON, fallback CardSecretBatchProfitSetting) CardSecretBatchProfitSetting {
	if raw == nil {
		return fallback
	}
	rateRaw, ok := raw["platform_fee_rate"]
	if !ok || rateRaw == nil {
		return fallback
	}
	parsed, err := parseDecimalValue(rateRaw)
	if err != nil {
		return fallback
	}
	parsed = parsed.Round(2)
	if parsed.LessThan(decimal.Zero) || parsed.GreaterThan(decimal.NewFromInt(100)) {
		return fallback
	}
	return CardSecretBatchProfitSetting{
		PlatformFeeRate: models.NewMoneyFromDecimal(parsed),
	}
}

func parseDecimalValue(raw interface{}) (decimal.Decimal, error) {
	switch v := raw.(type) {
	case decimal.Decimal:
		return v, nil
	case models.Money:
		return v.Decimal, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return decimal.Zero, fmt.Errorf("empty decimal")
		}
		return decimal.NewFromString(trimmed)
	case float64:
		return decimal.NewFromString(strconv.FormatFloat(v, 'f', -1, 64))
	case float32:
		return decimal.NewFromString(strconv.FormatFloat(float64(v), 'f', -1, 32))
	case int:
		return decimal.NewFromInt(int64(v)), nil
	case int64:
		return decimal.NewFromInt(v), nil
	case uint:
		return decimal.NewFromInt(int64(v)), nil
	case uint64:
		return decimal.NewFromString(strconv.FormatUint(v, 10))
	default:
		return decimal.NewFromString(strings.TrimSpace(fmt.Sprintf("%v", v)))
	}
}
