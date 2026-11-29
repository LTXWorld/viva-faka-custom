package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dujiao-next/internal/constants"
	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var (
	ErrCouponDrawUnavailable = errors.New("coupon draw unavailable")
	ErrCouponDrawToken       = errors.New("coupon draw checkout token invalid")
	ErrCouponDrawConflict    = errors.New("coupon draw cannot be combined with a coupon code")
	ErrCouponDrawRateLimit   = errors.New("coupon draw claim rate limit exceeded")
)

const (
	couponDrawHoldDuration = 10 * time.Minute
	couponDrawGuestIPLimit = 5
)

type CouponDrawResult struct {
	Token     string       `json:"token"`
	Amount    models.Money `json:"amount"`
	ExpiresAt time.Time    `json:"expires_at"`
}

type couponDrawSelection struct {
	claim   *models.CouponDrawClaim
	choices []repository.CouponDrawTierStock
}

type couponDrawCheckout struct {
	ownerKey   string
	checkoutID string
	guestIPKey string
}

func resolveCouponDrawCheckout(input orderCreateParams) (couponDrawCheckout, error) {
	id, err := uuid.Parse(strings.TrimSpace(input.CheckoutID))
	if err != nil || id == uuid.Nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
		return couponDrawCheckout{}, ErrCouponDrawToken
	}
	if !input.IsGuest && input.UserID != 0 {
		return couponDrawCheckout{
			ownerKey:   "member:" + strconv.FormatUint(uint64(input.UserID), 10),
			checkoutID: id.String(),
		}, nil
	}
	email, err := mail.ParseAddress(strings.TrimSpace(input.GuestEmail))
	if !input.IsGuest || err != nil {
		return couponDrawCheckout{}, ErrInvalidEmail
	}
	return couponDrawCheckout{
		ownerKey:   couponDrawHash("guest:" + strings.ToLower(email.Address)),
		checkoutID: id.String(),
		guestIPKey: couponDrawHash("ip:" + strings.TrimSpace(input.ClientIP)),
	}, nil
}

func (s *CouponDrawService) available(input orderCreateParams, items []models.OrderItem) (bool, error) {
	checkout, err := resolveCouponDrawCheckout(input)
	if err != nil {
		return false, nil
	}
	now := time.Now().UTC()
	claim, campaign, err := couponDrawCampaignForCheckout(s.repo, checkout, now)
	if campaign == nil || err != nil {
		return false, err
	}
	_, err = selectCouponDraw(s.repo, campaign, claim, checkout, items, now)
	if errors.Is(err, ErrCouponDrawUnavailable) || errors.Is(err, ErrCouponDrawRateLimit) {
		return false, nil
	}
	return err == nil, err
}

func (s *CouponDrawService) claim(input orderCreateParams, items []models.OrderItem) (*CouponDrawResult, error) {
	checkout, err := resolveCouponDrawCheckout(input)
	if err != nil {
		return nil, err
	}
	_, candidate, err := couponDrawCampaignForCheckout(s.repo, checkout, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if candidate == nil {
		return nil, ErrCouponDrawUnavailable
	}
	cartFingerprint := couponDrawCartFingerprint(items)
	var result CouponDrawResult
	err = s.repo.Transaction(func(repo *repository.CouponDrawRepository) error {
		locked, err := repo.LockCampaign(candidate.ID)
		if err != nil {
			return err
		}
		if !locked {
			return ErrCouponDrawUnavailable
		}
		now := time.Now().UTC()
		previousClaim, campaign, err := couponDrawCampaignForCheckout(repo, checkout, now)
		if err != nil {
			return err
		}
		if campaign == nil || campaign.ID != candidate.ID {
			return ErrCouponDrawUnavailable
		}
		selection, err := selectCouponDraw(repo, campaign, previousClaim, checkout, items, now)
		if err != nil {
			return err
		}
		claim := selection.claim
		if claim != nil && claim.ExpiresAt.After(now) && claim.CartFingerprint == cartFingerprint {
			result = CouponDrawResult{Token: claim.Token, Amount: claim.Amount, ExpiresAt: claim.ExpiresAt}
			return nil
		}
		token, err := generateRandomHex(32)
		if err != nil {
			return err
		}
		if claim == nil || !claim.ExpiresAt.After(now) {
			tier, err := pickCouponDrawTier(selection.choices)
			if err != nil {
				return err
			}
			scopeRefIDs, err := couponDrawScope(campaign.ProductIDs, items)
			if err != nil {
				return err
			}
			newClaim := &models.CouponDrawClaim{
				CampaignID:  campaign.ID,
				TierID:      tier.ID,
				OwnerKey:    checkout.ownerKey,
				CheckoutID:  checkout.checkoutID,
				GuestIPKey:  checkout.guestIPKey,
				Amount:      tier.Amount,
				MinAmount:   campaign.MinAmount,
				ScopeRefIDs: scopeRefIDs,
				ExpiresAt:   now.Add(couponDrawHoldDuration),
				CreatedAt:   now,
			}
			if claim != nil {
				newClaim.ID = claim.ID
			}
			if campaign.EndsAt.Before(newClaim.ExpiresAt) {
				newClaim.ExpiresAt = campaign.EndsAt
			}
			claim = newClaim
		}
		claim.Token = token
		claim.CartFingerprint = cartFingerprint
		if err := repo.SaveClaim(claim); err != nil {
			return err
		}
		result = CouponDrawResult{Token: claim.Token, Amount: claim.Amount, ExpiresAt: claim.ExpiresAt}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func couponDrawCampaignForCheckout(repo *repository.CouponDrawRepository, checkout couponDrawCheckout, now time.Time) (*models.CouponDrawClaim, *models.CouponDrawCampaign, error) {
	claim, err := repo.CheckoutClaim(checkout.ownerKey, checkout.checkoutID)
	if err != nil {
		return nil, nil, err
	}
	if claim != nil && claim.OrderID == nil && claim.ExpiresAt.After(now) {
		campaign, err := repo.GetCampaign(claim.CampaignID)
		return claim, campaign, err
	}
	campaign, err := repo.ActiveCampaign(now)
	return claim, campaign, err
}

func selectCouponDraw(repo *repository.CouponDrawRepository, campaign *models.CouponDrawCampaign, claim *models.CouponDrawClaim, checkout couponDrawCheckout, items []models.OrderItem, now time.Time) (couponDrawSelection, error) {
	if claim != nil {
		if claim.OrderID != nil || claim.CampaignID != campaign.ID {
			return couponDrawSelection{}, ErrCouponDrawUnavailable
		}
		if claim.ExpiresAt.After(now) {
			if !couponDrawFits(claim.ScopeRefIDs, claim.MinAmount.Decimal, claim.Amount.Decimal, items) {
				return couponDrawSelection{}, ErrCouponDrawUnavailable
			}
			return couponDrawSelection{claim: claim}, nil
		}
	}
	outstanding, err := repo.HasOutstandingClaim(checkout.ownerKey, checkout.checkoutID, now)
	if err != nil {
		return couponDrawSelection{}, err
	}
	if outstanding {
		return couponDrawSelection{}, ErrCouponDrawUnavailable
	}
	if checkout.guestIPKey != "" {
		count, err := repo.CountRecentGuestClaims(checkout.guestIPKey, now.Add(-couponDrawHoldDuration))
		if err != nil {
			return couponDrawSelection{}, err
		}
		if count >= couponDrawGuestIPLimit {
			return couponDrawSelection{}, ErrCouponDrawRateLimit
		}
	}
	scopeRefIDs, err := couponDrawScope(campaign.ProductIDs, items)
	if err != nil {
		return couponDrawSelection{}, err
	}
	eligibleSubtotal, total := couponDrawSubtotal(scopeRefIDs, items)
	if eligibleSubtotal.IsZero() || eligibleSubtotal.LessThan(campaign.MinAmount.Decimal) {
		return couponDrawSelection{}, ErrCouponDrawUnavailable
	}
	stock, err := repo.TierStock(campaign.ID, now)
	if err != nil {
		return couponDrawSelection{}, err
	}
	choices := make([]repository.CouponDrawTierStock, 0, len(stock))
	for _, tier := range stock {
		// After a hold expires, this checkout may reserve the same amount again.
		if claim != nil && claim.TierID != tier.ID {
			continue
		}
		if couponDrawRemaining(tier) > 0 && !tier.Amount.GreaterThan(eligibleSubtotal) && tier.Amount.LessThan(total) {
			choices = append(choices, tier)
		}
	}
	if len(choices) == 0 {
		return couponDrawSelection{}, ErrCouponDrawUnavailable
	}
	return couponDrawSelection{claim: claim, choices: choices}, nil
}

func pickCouponDrawTier(choices []repository.CouponDrawTierStock) (repository.CouponDrawTierStock, error) {
	var remaining int64
	for _, tier := range choices {
		remaining += int64(couponDrawRemaining(tier))
	}
	if remaining <= 0 {
		return repository.CouponDrawTierStock{}, ErrCouponDrawUnavailable
	}
	n, err := rand.Int(rand.Reader, big.NewInt(remaining))
	if err != nil {
		return repository.CouponDrawTierStock{}, err
	}
	position := n.Int64()
	for _, tier := range choices {
		position -= int64(couponDrawRemaining(tier))
		if position < 0 {
			return tier, nil
		}
	}
	return repository.CouponDrawTierStock{}, ErrCouponDrawUnavailable
}

func (s *CouponDrawService) resolveToken(input orderCreateParams, items []models.OrderItem) (*models.CouponDrawClaim, error) {
	checkout, err := resolveCouponDrawCheckout(input)
	token := strings.TrimSpace(input.CouponDrawToken)
	if err != nil || len(token) != 64 {
		return nil, ErrCouponDrawToken
	}
	claim, err := s.repo.TokenClaim(token, checkout.ownerKey, checkout.checkoutID)
	if err != nil {
		return nil, err
	}
	if claim == nil || claim.OrderID != nil || !claim.ExpiresAt.After(time.Now().UTC()) ||
		claim.CartFingerprint != couponDrawCartFingerprint(items) ||
		!couponDrawFits(claim.ScopeRefIDs, claim.MinAmount.Decimal, claim.Amount.Decimal, items) {
		return nil, ErrCouponDrawToken
	}
	return claim, nil
}

func couponDrawHash(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func couponDrawCartFingerprint(items []models.OrderItem) string {
	// Aggregate resolved SKU IDs so duplicate or omitted default SKU inputs
	// represent the same cart as the equivalent explicit SKU input.
	quantities := make(map[[2]uint]int, len(items))
	for _, item := range items {
		quantities[[2]uint{item.ProductID, item.SKUID}] += item.Quantity
	}
	keys := make([][2]uint, 0, len(quantities))
	for key := range quantities {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] == keys[j][0] {
			return keys[i][1] < keys[j][1]
		}
		return keys[i][0] < keys[j][0]
	})
	var serialized strings.Builder
	for _, key := range keys {
		serialized.WriteString(strconv.FormatUint(uint64(key[0]), 10))
		serialized.WriteByte(':')
		serialized.WriteString(strconv.FormatUint(uint64(key[1]), 10))
		serialized.WriteByte(':')
		serialized.WriteString(strconv.Itoa(quantities[key]))
		serialized.WriteByte(';')
	}
	return couponDrawHash(serialized.String())
}

func couponDrawScope(productIDs []uint, items []models.OrderItem) (string, error) {
	if len(productIDs) == 0 {
		productIDs = make([]uint, 0, len(items))
		seen := make(map[uint]bool, len(items))
		for _, item := range items {
			if !seen[item.ProductID] {
				seen[item.ProductID] = true
				productIDs = append(productIDs, item.ProductID)
			}
		}
	}
	raw, err := json.Marshal(productIDs)
	return string(raw), err
}

func couponDrawSubtotal(scopeRefIDs string, items []models.OrderItem) (decimal.Decimal, decimal.Decimal) {
	ids, _ := decodeScopeIDs(scopeRefIDs)
	eligibleSubtotal, total := decimal.Zero, decimal.Zero
	for _, item := range items {
		total = total.Add(item.TotalPrice.Decimal)
		if _, eligible := ids[item.ProductID]; eligible {
			eligibleSubtotal = eligibleSubtotal.Add(item.TotalPrice.Decimal)
		}
	}
	return eligibleSubtotal, total
}

func couponDrawFits(scopeRefIDs string, minimum, amount decimal.Decimal, items []models.OrderItem) bool {
	eligible, total := couponDrawSubtotal(scopeRefIDs, items)
	return !eligible.LessThan(minimum) && !eligible.LessThan(amount) && total.GreaterThan(amount)
}

func applyCouponDrawDiscount(plans []childOrderPlan, claim *models.CouponDrawClaim) error {
	coupon := &models.Coupon{ScopeType: constants.ScopeTypeProduct, ScopeRefIDs: claim.ScopeRefIDs}
	if err := applyCouponDiscountToItems(plans, coupon, claim.Amount.Decimal); err != nil {
		return err
	}
	// A proportional allocation can leave rounding cents after the last
	// eligible item is fully discounted. Allocate those cents to items that
	// still have room, so the customer's quoted discount is exact.
	remaining := claim.Amount.Decimal
	for _, plan := range plans {
		remaining = remaining.Sub(plan.CouponDiscount)
	}
	if remaining.IsZero() {
		return nil
	}
	ids, err := decodeScopeIDs(claim.ScopeRefIDs)
	if err != nil {
		return err
	}
	for i := range plans {
		plan := &plans[i]
		if _, eligible := ids[plan.Item.ProductID]; !eligible {
			continue
		}
		extra := decimal.Min(remaining, plan.TotalAmount.Sub(plan.CouponDiscount))
		plan.CouponDiscount = plan.CouponDiscount.Add(extra)
		remaining = remaining.Sub(extra)
		if remaining.IsZero() {
			return nil
		}
	}
	return ErrCouponDrawToken
}
