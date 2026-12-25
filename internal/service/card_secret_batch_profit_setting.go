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
	// DefaultCardSecretBatchPlatformFeeRate 默认支付平台手续费率（百分比，用于未单独配置费率的渠道兜底）
	DefaultCardSecretBatchPlatformFeeRate = "0.00"
	// DefaultVaultSyncEndpointURL 默认小金库同步接口地址
	DefaultVaultSyncEndpointURL = "https://vault.bfsmlt.com/api/integrations/viva/batch-profit"
	// DefaultVaultSyncSubCategory 默认小金库副业子分类
	DefaultVaultSyncSubCategory = "Viva小铺"
	// DefaultVaultSyncAccount 默认小金库入账账户
	DefaultVaultSyncAccount = "微信支付"
)

// CardSecretBatchProfitSetting 卡密批次收益核算与小金库同步全局设置
type CardSecretBatchProfitSetting struct {
	PlatformFeeRate  models.Money            `json:"platform_fee_rate"`
	ChannelFeeRates  map[string]models.Money `json:"channel_fee_rates"`
	VaultSyncEnabled bool                    `json:"vault_sync_enabled"`
	VaultEndpointURL string                  `json:"vault_endpoint_url"`
	VaultAPIToken    string                  `json:"-"`
	HasVaultAPIToken bool                    `json:"has_vault_api_token"`
	VaultSubCategory string                  `json:"vault_sub_category"`
	VaultAccount     string                  `json:"vault_account"`
}

// UpdateCardSecretBatchProfitSettingInput 更新批次收益与小金库同步设置输入
type UpdateCardSecretBatchProfitSettingInput struct {
	PlatformFeeRate    *decimal.Decimal
	ChannelFeeRates    *map[uint]decimal.Decimal
	VaultSyncEnabled   *bool
	VaultEndpointURL   *string
	VaultAPIToken      *string
	ClearVaultAPIToken bool
	VaultSubCategory   *string
	VaultAccount       *string
}

// CardSecretBatchProfitDefaultSetting 默认批次收益核算设置
func CardSecretBatchProfitDefaultSetting() CardSecretBatchProfitSetting {
	rate, _ := decimal.NewFromString(DefaultCardSecretBatchPlatformFeeRate)
	return CardSecretBatchProfitSetting{
		PlatformFeeRate:  models.NewMoneyFromDecimal(rate.Round(2)),
		ChannelFeeRates:  map[string]models.Money{},
		VaultSyncEnabled: false,
		VaultEndpointURL: DefaultVaultSyncEndpointURL,
		VaultSubCategory: DefaultVaultSyncSubCategory,
		VaultAccount:     DefaultVaultSyncAccount,
	}
}

// ChannelFeeRateMap 返回按渠道 ID 索引的费率映射表
func (s CardSecretBatchProfitSetting) ChannelFeeRateMap() map[uint]decimal.Decimal {
	res := make(map[uint]decimal.Decimal, len(s.ChannelFeeRates))
	for key, val := range s.ChannelFeeRates {
		id, err := strconv.ParseUint(strings.TrimSpace(key), 10, 64)
		if err != nil || id == 0 {
			continue
		}
		rate := val.Decimal.Round(2)
		if rate.LessThan(decimal.Zero) || rate.GreaterThan(decimal.NewFromInt(100)) {
			continue
		}
		res[uint(id)] = rate
	}
	return res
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

// UpdateCardSecretBatchProfitSetting 更新卡密批次收益核算全局手续费率（向后兼容）
func (s *SettingService) UpdateCardSecretBatchProfitSetting(platformFeeRate decimal.Decimal) (CardSecretBatchProfitSetting, error) {
	return s.UpdateCardSecretBatchProfitSettingWithVault(UpdateCardSecretBatchProfitSettingInput{
		PlatformFeeRate: &platformFeeRate,
	})
}

// UpdateCardSecretBatchProfitSettingWithVault 更新批次收益手续费率与小金库同步配置
func (s *SettingService) UpdateCardSecretBatchProfitSettingWithVault(input UpdateCardSecretBatchProfitSettingInput) (CardSecretBatchProfitSetting, error) {
	current, err := s.GetCardSecretBatchProfitSetting()
	if err != nil {
		return CardSecretBatchProfitSetting{}, err
	}
	if current.ChannelFeeRates == nil {
		current.ChannelFeeRates = map[string]models.Money{}
	}

	if input.PlatformFeeRate != nil {
		normalized := input.PlatformFeeRate.Round(2)
		if normalized.LessThan(decimal.Zero) || normalized.GreaterThan(decimal.NewFromInt(100)) {
			return CardSecretBatchProfitSetting{}, ErrCardSecretInvalid
		}
		current.PlatformFeeRate = models.NewMoneyFromDecimal(normalized)
	}
	if input.ChannelFeeRates != nil {
		nextChannelRates := make(map[string]models.Money, len(*input.ChannelFeeRates))
		for channelID, rawRate := range *input.ChannelFeeRates {
			if channelID == 0 {
				return CardSecretBatchProfitSetting{}, ErrCardSecretInvalid
			}
			normalized := rawRate.Round(2)
			if normalized.LessThan(decimal.Zero) || normalized.GreaterThan(decimal.NewFromInt(100)) {
				return CardSecretBatchProfitSetting{}, ErrCardSecretInvalid
			}
			nextChannelRates[strconv.FormatUint(uint64(channelID), 10)] = models.NewMoneyFromDecimal(normalized)
		}
		current.ChannelFeeRates = nextChannelRates
	}
	if input.VaultSyncEnabled != nil {
		current.VaultSyncEnabled = *input.VaultSyncEnabled
	}
	if input.VaultEndpointURL != nil {
		endpoint := strings.TrimSpace(*input.VaultEndpointURL)
		if endpoint == "" {
			endpoint = DefaultVaultSyncEndpointURL
		}
		lower := strings.ToLower(endpoint)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			return CardSecretBatchProfitSetting{}, ErrCardSecretInvalid
		}
		current.VaultEndpointURL = endpoint
	}
	if input.ClearVaultAPIToken {
		current.VaultAPIToken = ""
	} else if input.VaultAPIToken != nil {
		token := strings.TrimSpace(*input.VaultAPIToken)
		if token != "" {
			current.VaultAPIToken = token
		}
	}
	if input.VaultSubCategory != nil {
		subCategory := strings.TrimSpace(*input.VaultSubCategory)
		if subCategory == "" {
			subCategory = DefaultVaultSyncSubCategory
		}
		current.VaultSubCategory = subCategory
	}
	if input.VaultAccount != nil {
		account := strings.TrimSpace(*input.VaultAccount)
		if account == "" {
			account = DefaultVaultSyncAccount
		}
		current.VaultAccount = account
	}
	current.HasVaultAPIToken = strings.TrimSpace(current.VaultAPIToken) != ""

	if s == nil {
		return current, nil
	}
	channelRatesJSON := make(map[string]string, len(current.ChannelFeeRates))
	for k, v := range current.ChannelFeeRates {
		channelRatesJSON[k] = v.Decimal.Round(2).StringFixed(2)
	}
	if _, err := s.Update(constants.SettingKeyCardSecretBatchProfitConfig, map[string]interface{}{
		"platform_fee_rate":  current.PlatformFeeRate.Decimal.Round(2).StringFixed(2),
		"channel_fee_rates":  channelRatesJSON,
		"vault_sync_enabled": current.VaultSyncEnabled,
		"vault_endpoint_url": current.VaultEndpointURL,
		"vault_api_token":    current.VaultAPIToken,
		"vault_sub_category": current.VaultSubCategory,
		"vault_account":      current.VaultAccount,
	}); err != nil {
		return CardSecretBatchProfitSetting{}, err
	}
	return current, nil
}

func cardSecretBatchProfitSettingFromJSON(raw models.JSON, fallback CardSecretBatchProfitSetting) CardSecretBatchProfitSetting {
	if raw == nil {
		return fallback
	}
	setting := fallback
	setting.ChannelFeeRates = map[string]models.Money{}
	if rateRaw, ok := raw["platform_fee_rate"]; ok && rateRaw != nil {
		if parsed, err := parseDecimalValue(rateRaw); err == nil {
			parsed = parsed.Round(2)
			if !parsed.LessThan(decimal.Zero) && !parsed.GreaterThan(decimal.NewFromInt(100)) {
				setting.PlatformFeeRate = models.NewMoneyFromDecimal(parsed)
			}
		}
	}
	if channelRatesRaw, ok := raw["channel_fee_rates"]; ok && channelRatesRaw != nil {
		if rawMap, ok := channelRatesRaw.(map[string]interface{}); ok {
			for key, val := range rawMap {
				id, err := strconv.ParseUint(strings.TrimSpace(key), 10, 64)
				if err != nil || id == 0 || val == nil {
					continue
				}
				parsed, err := parseDecimalValue(val)
				if err != nil {
					continue
				}
				parsed = parsed.Round(2)
				if parsed.LessThan(decimal.Zero) || parsed.GreaterThan(decimal.NewFromInt(100)) {
					continue
				}
				setting.ChannelFeeRates[strconv.FormatUint(id, 10)] = models.NewMoneyFromDecimal(parsed)
			}
		}
	}
	if enabledRaw, ok := raw["vault_sync_enabled"]; ok && enabledRaw != nil {
		switch v := enabledRaw.(type) {
		case bool:
			setting.VaultSyncEnabled = v
		case string:
			setting.VaultSyncEnabled = strings.EqualFold(strings.TrimSpace(v), "true")
		}
	}
	if endpointRaw, ok := raw["vault_endpoint_url"]; ok && endpointRaw != nil {
		if endpoint := strings.TrimSpace(fmt.Sprintf("%v", endpointRaw)); endpoint != "" {
			setting.VaultEndpointURL = endpoint
		}
	}
	if tokenRaw, ok := raw["vault_api_token"]; ok && tokenRaw != nil {
		setting.VaultAPIToken = strings.TrimSpace(fmt.Sprintf("%v", tokenRaw))
	}
	if subRaw, ok := raw["vault_sub_category"]; ok && subRaw != nil {
		if sub := strings.TrimSpace(fmt.Sprintf("%v", subRaw)); sub != "" {
			setting.VaultSubCategory = sub
		}
	}
	if accRaw, ok := raw["vault_account"]; ok && accRaw != nil {
		if acc := strings.TrimSpace(fmt.Sprintf("%v", accRaw)); acc != "" {
			setting.VaultAccount = acc
		}
	}
	setting.HasVaultAPIToken = setting.VaultAPIToken != ""
	return setting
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
