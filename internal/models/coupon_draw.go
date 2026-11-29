package models

import "time"

// CouponDrawCampaign configures a scheduled checkout coupon draw.
type CouponDrawCampaign struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `gorm:"size:100;not null" json:"name"`
	IsActive  bool      `gorm:"not null;index:idx_coupon_draw_active,priority:1" json:"is_active"`
	StartsAt  time.Time `gorm:"not null;index:idx_coupon_draw_active,priority:2" json:"starts_at"`
	EndsAt    time.Time `gorm:"not null" json:"ends_at"`
	MinAmount Money     `gorm:"type:decimal(20,2);not null" json:"min_amount"`
	// Empty product IDs apply to all products.
	ProductIDs UintArray `gorm:"type:json" json:"product_ids"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// CouponDrawTier is the stock limit for one fixed discount amount.
type CouponDrawTier struct {
	ID         uint  `gorm:"primaryKey" json:"id"`
	CampaignID uint  `gorm:"not null;uniqueIndex:idx_coupon_draw_tier,priority:1" json:"-"`
	Amount     Money `gorm:"type:decimal(20,2);not null;uniqueIndex:idx_coupon_draw_tier,priority:2" json:"amount"`
	Quantity   int   `gorm:"not null" json:"quantity"`
}

// CouponDrawClaim stores a customer-bound discount and its reservation window.
// An order association is permanent so that canceled checkouts cannot be replayed.
type CouponDrawClaim struct {
	ID              uint      `gorm:"primaryKey"`
	CampaignID      uint      `gorm:"not null;index"`
	TierID          uint      `gorm:"not null;index"`
	OwnerKey        string    `gorm:"size:64;not null;uniqueIndex:idx_coupon_draw_checkout,priority:1"`
	CheckoutID      string    `gorm:"size:36;not null;uniqueIndex:idx_coupon_draw_checkout,priority:2"`
	GuestIPKey      string    `gorm:"size:64;not null;index:idx_coupon_draw_guest_ip,priority:1"`
	Token           string    `gorm:"size:64;not null;uniqueIndex"`
	CartFingerprint string    `gorm:"size:64;not null"`
	Amount          Money     `gorm:"type:decimal(20,2);not null"`
	MinAmount       Money     `gorm:"type:decimal(20,2);not null"`
	ScopeRefIDs     string    `gorm:"type:text;not null"`
	OrderID         *uint     `gorm:"uniqueIndex"`
	ExpiresAt       time.Time `gorm:"not null"`
	CreatedAt       time.Time `gorm:"index:idx_coupon_draw_guest_ip,priority:2"`
}
