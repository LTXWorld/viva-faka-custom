package models

import (
	"time"

	"gorm.io/gorm"
)

// CardSecretBatch 卡密批次表
type CardSecretBatch struct {
	ID                uint           `gorm:"primarykey" json:"id"`                                     // 主键
	ProductID         uint           `gorm:"index;not null" json:"product_id"`                         // 商品ID
	SKUID             uint           `gorm:"column:sku_id;index;not null;default:0" json:"sku_id"`     // SKU ID
	BatchNo           string         `gorm:"uniqueIndex;not null" json:"batch_no"`                     // 批次号
	Source            string         `gorm:"not null" json:"source"`                                   // 来源（manual/csv）
	TotalCount        int            `gorm:"not null" json:"total_count"`                              // 总数量
	UnitCost           Money          `gorm:"type:decimal(20,2);not null;default:0" json:"unit_cost"`                       // 单张进货成本
	SoldOutNotifiedAt  *time.Time     `gorm:"index" json:"sold_out_notified_at,omitempty"`                                  // 批次售罄通知发送时间
	VaultSyncedAt      *time.Time     `gorm:"index" json:"vault_synced_at,omitempty"`                                       // 最近同步到小金库时间
	VaultSyncedAmount  *Money         `gorm:"type:decimal(20,2)" json:"vault_synced_amount,omitempty"`                      // 最近同步到小金库的净利润金额
	VaultTransactionID string         `gorm:"type:varchar(128);not null;default:''" json:"vault_transaction_id,omitempty"`  // 小金库流水ID
	VaultSyncError     string         `gorm:"type:text" json:"vault_sync_error,omitempty"`                                  // 最近同步到小金库失败信息
	Note               string         `gorm:"type:text" json:"note"`                                                        // 备注
	CreatedBy         *uint          `gorm:"index" json:"created_by,omitempty"`                        // 创建管理员ID
	CreatedAt         time.Time      `gorm:"index" json:"created_at"`                                  // 创建时间
	UpdatedAt         time.Time      `gorm:"index" json:"updated_at"`                                  // 更新时间
	DeletedAt         gorm.DeletedAt `gorm:"index" json:"-"`                                           // 软删除时间
}

// TableName 指定表名
func (CardSecretBatch) TableName() string {
	return "card_secret_batches"
}
