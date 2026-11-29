package service

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupCouponDraw(t *testing.T) (*gorm.DB, *CouponDrawService) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "coupon-draw.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(
		&models.CouponDrawCampaign{}, &models.CouponDrawTier{}, &models.CouponDrawClaim{},
		&models.Order{}, &models.Category{}, &models.Product{}, &models.ProductSKU{}, &models.Promotion{},
	))
	return db, NewCouponDrawService(repository.NewCouponDrawRepository(db), repository.NewProductRepository(db))
}

func couponDrawTestInput(quantity int) CouponDrawCampaignInput {
	now := time.Now().UTC()
	return CouponDrawCampaignInput{
		Name: "Test draw", IsActive: true, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour),
		Tiers: []CouponDrawTierInput{{Amount: models.NewMoneyFromDecimal(decimal.NewFromInt(3)), Quantity: quantity}},
	}
}

func couponDrawTestCart() []models.OrderItem {
	return []models.OrderItem{{ProductID: 1, SKUID: 2, Quantity: 1, TotalPrice: models.NewMoneyFromDecimal(decimal.NewFromInt(10))}}
}

func TestCouponDrawCheckoutBindingAndCancellation(t *testing.T) {
	db, svc := setupCouponDraw(t)
	config := couponDrawTestInput(1)
	campaign, err := svc.SaveCampaign(0, config)
	require.NoError(t, err)
	require.Equal(t, 1, campaign.Tiers[0].Remaining)
	cart := couponDrawTestCart()
	first := orderCreateParams{UserID: 5, CheckoutID: uuid.NewString()}
	second := orderCreateParams{UserID: 6, CheckoutID: uuid.NewString()}
	claim, err := svc.claim(first, cart)
	require.NoError(t, err)
	require.Equal(t, "3.00", claim.Amount.String())
	duplicate, err := svc.claim(first, cart)
	require.NoError(t, err)
	require.Equal(t, claim, duplicate)

	_, err = svc.claim(second, cart)
	require.ErrorIs(t, err, ErrCouponDrawUnavailable)
	first.CouponDrawToken, second.CouponDrawToken = claim.Token, claim.Token
	_, err = svc.resolveToken(second, cart)
	require.ErrorIs(t, err, ErrCouponDrawToken)
	changed := couponDrawTestCart()
	changed[0].Quantity = 2
	_, err = svc.resolveToken(first, changed)
	require.ErrorIs(t, err, ErrCouponDrawToken)
	stored, err := svc.resolveToken(first, cart)
	require.NoError(t, err)

	order := models.Order{OrderNo: "draw-test-order", Status: constants.OrderStatusPendingPayment}
	require.NoError(t, db.Create(&order).Error)
	bound, err := svc.repo.BindClaim(stored.ID, stored.Token, order.ID, time.Now().UTC())
	require.NoError(t, err)
	require.True(t, bound)
	bound, err = svc.repo.BindClaim(stored.ID, stored.Token, order.ID, time.Now().UTC())
	require.NoError(t, err)
	require.False(t, bound)
	_, err = svc.resolveToken(first, cart)
	require.ErrorIs(t, err, ErrCouponDrawToken)
	campaigns, err := svc.ListCampaigns()
	require.NoError(t, err)
	require.Equal(t, 1, campaigns[0].Tiers[0].UsedCount)

	require.NoError(t, db.Model(&order).Update("status", constants.OrderStatusCanceled).Error)
	_, err = svc.claim(first, cart)
	require.ErrorIs(t, err, ErrCouponDrawUnavailable)
	_, err = svc.claim(second, cart)
	require.NoError(t, err)
	campaigns, err = svc.ListCampaigns()
	require.NoError(t, err)
	require.Equal(t, 0, campaigns[0].Tiers[0].UsedCount)
	require.Equal(t, 1, campaigns[0].Tiers[0].Reserved)
}

func TestCouponDrawStockConcurrentAndExpiredReservations(t *testing.T) {
	db, svc := setupCouponDraw(t)
	campaign, err := svc.SaveCampaign(0, couponDrawTestInput(1))
	require.NoError(t, err)
	cart := couponDrawTestCart()
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(userID uint) {
			defer wg.Done()
			_, err := svc.claim(orderCreateParams{UserID: userID, CheckoutID: uuid.NewString()}, cart)
			results <- err
		}(uint(i + 1))
	}
	wg.Wait()
	close(results)
	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, err, ErrCouponDrawUnavailable)
	}
	require.Equal(t, 1, succeeded)
	require.NoError(t, db.Model(&models.CouponDrawClaim{}).
		Where("campaign_id = ?", campaign.ID).Update("expires_at", time.Now().UTC().Add(-time.Second)).Error)
	newCheckout := orderCreateParams{UserID: 101, CheckoutID: uuid.NewString()}
	_, err = svc.claim(newCheckout, cart)
	require.NoError(t, err)
	stock, err := svc.repo.TierStock(campaign.ID, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, 1, stock[0].Reserved)
}

func TestCouponDrawGuestIdentityAndTierUpdates(t *testing.T) {
	_, svc := setupCouponDraw(t)
	config := couponDrawTestInput(2)
	campaign, err := svc.SaveCampaign(0, config)
	require.NoError(t, err)
	cart := couponDrawTestCart()
	guest := orderCreateParams{IsGuest: true, GuestEmail: "Test@Example.com", ClientIP: "192.0.2.1", CheckoutID: uuid.NewString()}
	claim, err := svc.claim(guest, cart)
	require.NoError(t, err)
	alternate := guest
	alternate.GuestEmail, alternate.CheckoutID = "Shopping <test@example.com>", uuid.NewString()
	_, err = svc.claim(alternate, cart)
	require.ErrorIs(t, err, ErrCouponDrawUnavailable)
	guest.GuestEmail, guest.CouponDrawToken = "test@example.com", claim.Token
	_, err = svc.resolveToken(guest, cart)
	require.NoError(t, err)

	config.Tiers[0].Amount = models.NewMoneyFromDecimal(decimal.NewFromInt(5))
	_, err = svc.SaveCampaign(campaign.ID, config)
	require.ErrorIs(t, err, ErrCouponDrawTierLocked)
	config.Tiers[0].Amount = claim.Amount
	config.IsActive = false
	saved, err := svc.SaveCampaign(campaign.ID, config)
	require.NoError(t, err)
	require.False(t, saved.IsActive)
	require.True(t, saved.Tiers[0].Locked)
	require.Equal(t, 1, saved.Tiers[0].Remaining)
	_, err = svc.resolveToken(guest, cart)
	require.NoError(t, err)
	available, err := svc.available(guest, cart)
	require.NoError(t, err)
	require.True(t, available)
	recovered, err := svc.claim(guest, cart)
	require.NoError(t, err)
	require.Equal(t, claim, recovered)
	otherCheckout := orderCreateParams{UserID: 1, CheckoutID: uuid.NewString()}
	available, err = svc.available(otherCheckout, cart)
	require.NoError(t, err)
	require.False(t, available)
}

func TestCouponDrawParticipatesInOrderPricing(t *testing.T) {
	db, draw := setupCouponDraw(t)
	category := models.Category{Slug: "draw", NameJSON: models.JSON{"zh-CN": "抽券"}}
	require.NoError(t, db.Create(&category).Error)
	product := models.Product{
		CategoryID: category.ID, Slug: "draw-product", TitleJSON: models.JSON{"zh-CN": "抽券商品"},
		PriceAmount: models.NewMoneyFromDecimal(decimal.NewFromInt(10)), PurchaseType: constants.ProductPurchaseGuest,
		FulfillmentType: constants.FulfillmentTypeManual, IsActive: true,
	}
	require.NoError(t, db.Create(&product).Error)
	sku := models.ProductSKU{
		ProductID: product.ID, SKUCode: models.DefaultSKUCode, PriceAmount: product.PriceAmount,
		IsActive: true, ManualStockTotal: constants.ManualStockUnlimited,
	}
	require.NoError(t, db.Create(&sku).Error)
	config := couponDrawTestInput(3)
	config.ProductIDs = []uint{product.ID}
	_, err := draw.SaveCampaign(0, config)
	require.NoError(t, err)
	outOfScope := couponDrawTestCart()
	outOfScope[0].ProductID = product.ID + 1
	available, err := draw.available(orderCreateParams{UserID: 3, CheckoutID: uuid.NewString()}, outOfScope)
	require.NoError(t, err)
	require.False(t, available)
	order := NewOrderService(OrderServiceOptions{
		ProductRepo: repository.NewProductRepository(db), ProductSKURepo: repository.NewProductSKURepository(db),
		PromotionRepo: repository.NewPromotionRepository(db), CouponDrawService: draw,
	})
	for _, isGuest := range []bool{false, true} {
		t.Run(fmt.Sprintf("guest=%t", isGuest), func(t *testing.T) {
			items := []CreateOrderItem{{ProductID: product.ID, SKUID: sku.ID, Quantity: 1}}
			input := CreateOrderInput{CheckoutID: uuid.NewString(), UserID: 3, Items: items}
			guest := CreateGuestOrderInput{CheckoutID: input.CheckoutID, Items: items, Email: "draw@example.test", OrderPassword: "test"}
			var claim *CouponDrawResult
			var preview *OrderPreview
			var err error
			if isGuest {
				preview, err = order.PreviewGuestOrder(guest)
				require.NoError(t, err)
				require.True(t, preview.CouponDrawAvailable)
				claim, err = order.ClaimGuestCouponDraw(guest)
				require.NoError(t, err)
				guest.CouponDrawToken = claim.Token
				preview, err = order.PreviewGuestOrder(guest)
			} else {
				preview, err = order.PreviewOrder(input)
				require.NoError(t, err)
				require.True(t, preview.CouponDrawAvailable)
				claim, err = order.ClaimCouponDraw(input)
				require.NoError(t, err)
				input.CouponDrawToken = claim.Token
				preview, err = order.PreviewOrder(input)
			}
			require.NoError(t, err)
			require.Equal(t, "3.00", preview.DiscountAmount.String())
			require.Equal(t, "3.00", preview.Items[0].CouponDiscount.String())
			require.Equal(t, "7.00", preview.TotalAmount.String())
		})
	}
}
