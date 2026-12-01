package repository

import (
	"errors"
	"strings"
	"time"

	"github.com/dujiao-next/internal/models"

	"gorm.io/gorm"
)

// CardSecretBatchListFilter 卡密批次查询条件
type CardSecretBatchListFilter struct {
	ProductID uint
	SKUID     uint
	BatchNo   string
	Page      int
	PageSize  int
}

// CardSecretBatchRepository 卡密批次数据访问接口
type CardSecretBatchRepository interface {
	Create(batch *models.CardSecretBatch) error
	GetByID(id uint) (*models.CardSecretBatch, error)
	Update(batch *models.CardSecretBatch) error
	MarkSoldOutNotified(batchID uint, notifiedAt time.Time) (bool, error)
	List(filter CardSecretBatchListFilter) ([]models.CardSecretBatch, int64, error)
	ListByProduct(productID, skuID uint, page, pageSize int) ([]models.CardSecretBatch, int64, error)
	DeleteByProduct(productID uint) error
	WithTx(tx *gorm.DB) *GormCardSecretBatchRepository
}

// GormCardSecretBatchRepository GORM 实现
type GormCardSecretBatchRepository struct {
	db *gorm.DB
}

// NewCardSecretBatchRepository 创建卡密批次仓库
func NewCardSecretBatchRepository(db *gorm.DB) *GormCardSecretBatchRepository {
	return &GormCardSecretBatchRepository{db: db}
}

// WithTx 绑定事务
func (r *GormCardSecretBatchRepository) WithTx(tx *gorm.DB) *GormCardSecretBatchRepository {
	if tx == nil {
		return r
	}
	return &GormCardSecretBatchRepository{db: tx}
}

// Create 创建批次
func (r *GormCardSecretBatchRepository) Create(batch *models.CardSecretBatch) error {
	if batch == nil {
		return errors.New("batch is nil")
	}
	return r.db.Create(batch).Error
}

// GetByID 获取批次
func (r *GormCardSecretBatchRepository) GetByID(id uint) (*models.CardSecretBatch, error) {
	if id == 0 {
		return nil, errors.New("invalid batch id")
	}
	var batch models.CardSecretBatch
	if err := r.db.First(&batch, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &batch, nil
}

// Update 更新批次信息（单张进货成本、备注等）
func (r *GormCardSecretBatchRepository) Update(batch *models.CardSecretBatch) error {
	if batch == nil || batch.ID == 0 {
		return errors.New("invalid batch")
	}
	return r.db.Save(batch).Error
}

// MarkSoldOutNotified 原子标记批次售罄通知已发送，仅首次返回 true
func (r *GormCardSecretBatchRepository) MarkSoldOutNotified(batchID uint, notifiedAt time.Time) (bool, error) {
	if batchID == 0 {
		return false, errors.New("invalid batch id")
	}
	result := r.db.Model(&models.CardSecretBatch{}).
		Where("id = ? AND sold_out_notified_at IS NULL", batchID).
		Updates(map[string]interface{}{
			"sold_out_notified_at": notifiedAt,
			"updated_at":           notifiedAt,
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// List 按条件查询批次列表（支持跨商品）
func (r *GormCardSecretBatchRepository) List(filter CardSecretBatchListFilter) ([]models.CardSecretBatch, int64, error) {
	query := r.db.Model(&models.CardSecretBatch{})
	if filter.ProductID > 0 {
		query = query.Where("product_id = ?", filter.ProductID)
	}
	if filter.SKUID > 0 {
		query = query.Where("sku_id = ?", filter.SKUID)
	}
	if batchNo := strings.TrimSpace(filter.BatchNo); batchNo != "" {
		query = query.Where("LOWER(batch_no) LIKE LOWER(?)", "%"+batchNo+"%")
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if filter.PageSize > 0 {
		page := filter.Page
		if page < 1 {
			page = 1
		}
		offset := (page - 1) * filter.PageSize
		query = query.Limit(filter.PageSize).Offset(offset)
	}

	var items []models.CardSecretBatch
	if err := query.Order("id desc").Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// ListByProduct 按商品获取批次列表
func (r *GormCardSecretBatchRepository) ListByProduct(productID, skuID uint, page, pageSize int) ([]models.CardSecretBatch, int64, error) {
	if productID == 0 {
		return nil, 0, errors.New("invalid product id")
	}
	query := r.db.Model(&models.CardSecretBatch{}).Where("product_id = ?", productID)
	if skuID > 0 {
		query = query.Where("sku_id = ?", skuID)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if pageSize > 0 {
		offset := (page - 1) * pageSize
		query = query.Limit(pageSize).Offset(offset)
	}

	var items []models.CardSecretBatch
	if err := query.Order("id desc").Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// DeleteByProduct 删除指定商品下的所有卡密批次
func (r *GormCardSecretBatchRepository) DeleteByProduct(productID uint) error {
	if productID == 0 {
		return errors.New("invalid product id")
	}
	return r.db.Where("product_id = ?", productID).Delete(&models.CardSecretBatch{}).Error
}
