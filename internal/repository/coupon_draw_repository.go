package repository

import (
	"errors"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type CouponDrawRepository struct {
	db *gorm.DB
}

func NewCouponDrawRepository(db *gorm.DB) *CouponDrawRepository {
	// The default database logger prints interpolated SQL. Do not log claim
	// tokens, even when the global SQL logger runs at info level.
	return &CouponDrawRepository{db: db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})}
}

func (r *CouponDrawRepository) Transaction(fn func(*CouponDrawRepository) error) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		return fn(r.WithTx(tx))
	})
}

func (r *CouponDrawRepository) WithTx(tx *gorm.DB) *CouponDrawRepository {
	return NewCouponDrawRepository(tx)
}

// LockCampaign is the first statement in write transactions that allocate
// inventory. The write takes SQLite's writer lock or PostgreSQL's row lock
// before the transaction reads any stock.
func (r *CouponDrawRepository) LockCampaign(id uint) (bool, error) {
	result := r.db.Model(&models.CouponDrawCampaign{}).Where("id = ?", id).
		UpdateColumn("updated_at", gorm.Expr("updated_at"))
	return result.RowsAffected == 1, result.Error
}

func (r *CouponDrawRepository) GetCampaign(id uint) (*models.CouponDrawCampaign, error) {
	var campaign models.CouponDrawCampaign
	err := r.db.First(&campaign, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &campaign, err
}

func (r *CouponDrawRepository) ActiveCampaign(now time.Time) (*models.CouponDrawCampaign, error) {
	var campaign models.CouponDrawCampaign
	err := r.db.Where("is_active = ? AND starts_at <= ? AND ends_at > ?", true, now, now).
		Order("starts_at DESC, id DESC").First(&campaign).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &campaign, err
}

func (r *CouponDrawRepository) ListCampaigns() ([]models.CouponDrawCampaign, error) {
	campaigns := make([]models.CouponDrawCampaign, 0)
	err := r.db.Order("starts_at DESC, id DESC").Find(&campaigns).Error
	return campaigns, err
}

func (r *CouponDrawRepository) SaveCampaign(campaign *models.CouponDrawCampaign) error {
	return r.db.Save(campaign).Error
}

func (r *CouponDrawRepository) SaveTier(tier *models.CouponDrawTier) error {
	return r.db.Save(tier).Error
}

func (r *CouponDrawRepository) DeleteTier(id uint) error {
	return r.db.Delete(&models.CouponDrawTier{}, id).Error
}

type CouponDrawTierStock struct {
	models.CouponDrawTier
	UsedCount int  `json:"used_count"`
	Reserved  int  `json:"reserved"`
	Locked    bool `json:"locked"`
}

func (r *CouponDrawRepository) TierStock(campaignID uint, now time.Time) ([]CouponDrawTierStock, error) {
	stock := make([]CouponDrawTierStock, 0)
	// Counts derive from current reservations and order status, so expiration
	// and cancellation return inventory without an asynchronous counter repair.
	err := r.db.Model(&models.CouponDrawTier{}).
		Select(`coupon_draw_tiers.*,
			SUM(CASE WHEN c.id IS NOT NULL AND c.order_id IS NULL AND c.expires_at > ? THEN 1 ELSE 0 END) AS reserved,
			SUM(CASE WHEN c.order_id IS NOT NULL AND (o.id IS NULL OR o.status <> ? OR o.paid_at IS NOT NULL) THEN 1 ELSE 0 END) AS used_count,
			COUNT(c.id) > 0 AS locked`, now, constants.OrderStatusCanceled).
		Joins("LEFT JOIN coupon_draw_claims c ON c.tier_id = coupon_draw_tiers.id").
		Joins("LEFT JOIN orders o ON o.id = c.order_id").
		Where("coupon_draw_tiers.campaign_id = ?", campaignID).
		Group("coupon_draw_tiers.id").Order("coupon_draw_tiers.amount ASC").
		Scan(&stock).Error
	return stock, err
}

func (r *CouponDrawRepository) CheckoutClaim(ownerKey, checkoutID string) (*models.CouponDrawClaim, error) {
	return r.findClaim("owner_key = ? AND checkout_id = ?", ownerKey, checkoutID)
}

func (r *CouponDrawRepository) TokenClaim(token, ownerKey, checkoutID string) (*models.CouponDrawClaim, error) {
	return r.findClaim("token = ? AND owner_key = ? AND checkout_id = ?", token, ownerKey, checkoutID)
}

func (r *CouponDrawRepository) findClaim(where string, args ...any) (*models.CouponDrawClaim, error) {
	var claim models.CouponDrawClaim
	err := r.db.Where(where, args...).First(&claim).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &claim, err
}

func (r *CouponDrawRepository) HasOutstandingClaim(ownerKey, checkoutID string, now time.Time) (bool, error) {
	var count int64
	err := r.db.Model(&models.CouponDrawClaim{}).
		Joins("LEFT JOIN orders o ON o.id = coupon_draw_claims.order_id").
		Where("coupon_draw_claims.owner_key = ? AND coupon_draw_claims.checkout_id <> ?", ownerKey, checkoutID).
		Where(`((coupon_draw_claims.order_id IS NULL AND coupon_draw_claims.expires_at > ?) OR
			o.status = ? OR (o.status = ? AND coupon_draw_claims.expires_at > ?))`,
			now, constants.OrderStatusPendingPayment, constants.OrderStatusCanceled, now).
		Count(&count).Error
	return count > 0, err
}

func (r *CouponDrawRepository) CountRecentGuestClaims(guestIPKey string, since time.Time) (int64, error) {
	var count int64
	err := r.db.Model(&models.CouponDrawClaim{}).
		Where("guest_ip_key = ? AND created_at >= ?", guestIPKey, since).
		Count(&count).Error
	return count, err
}

func (r *CouponDrawRepository) SaveClaim(claim *models.CouponDrawClaim) error {
	return r.db.Save(claim).Error
}

func (r *CouponDrawRepository) BindClaim(id uint, token string, orderID uint, now time.Time) (bool, error) {
	result := r.db.Model(&models.CouponDrawClaim{}).
		Where("id = ? AND token = ? AND order_id IS NULL AND expires_at > ?", id, token, now).
		UpdateColumn("order_id", orderID)
	return result.RowsAffected == 1, result.Error
}
