package service

import (
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dujiao-next/internal/models"
	"github.com/dujiao-next/internal/repository"
	"github.com/shopspring/decimal"
)

var (
	ErrCouponDrawCampaignInvalid  = errors.New("invalid coupon draw campaign")
	ErrCouponDrawCampaignNotFound = errors.New("coupon draw campaign not found")
	ErrCouponDrawTierLocked       = errors.New("coupon draw tier has claim history")
	ErrCouponDrawQuantityTooLow   = errors.New("coupon draw quantity is below committed stock")
)

type CouponDrawCampaignInput struct {
	Name       string                `json:"name"`
	IsActive   bool                  `json:"is_active"`
	StartsAt   time.Time             `json:"starts_at"`
	EndsAt     time.Time             `json:"ends_at"`
	MinAmount  models.Money          `json:"min_amount"`
	ProductIDs []uint                `json:"product_ids"`
	Tiers      []CouponDrawTierInput `json:"tiers"`
}

type CouponDrawTierInput struct {
	Amount   models.Money `json:"amount"`
	Quantity int          `json:"quantity"`
}

type CouponDrawCampaignView struct {
	models.CouponDrawCampaign
	Tiers []CouponDrawTierView `json:"tiers"`
}

type CouponDrawTierView struct {
	repository.CouponDrawTierStock
	Remaining int `json:"remaining"`
}

type CouponDrawService struct {
	repo        *repository.CouponDrawRepository
	productRepo repository.ProductRepository
}

func NewCouponDrawService(repo *repository.CouponDrawRepository, productRepo repository.ProductRepository) *CouponDrawService {
	return &CouponDrawService{repo: repo, productRepo: productRepo}
}

func (s *CouponDrawService) ListCampaigns() ([]CouponDrawCampaignView, error) {
	campaigns, err := s.repo.ListCampaigns()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	views := make([]CouponDrawCampaignView, 0, len(campaigns))
	for _, campaign := range campaigns {
		view, err := couponDrawCampaignView(s.repo, campaign, now)
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *CouponDrawService) SaveCampaign(id uint, input CouponDrawCampaignInput) (*CouponDrawCampaignView, error) {
	campaign, err := s.validateCampaign(input)
	if err != nil {
		return nil, err
	}
	var view CouponDrawCampaignView
	err = s.repo.Transaction(func(repo *repository.CouponDrawRepository) error {
		var existing []repository.CouponDrawTierStock
		if id != 0 {
			locked, err := repo.LockCampaign(id)
			if err != nil {
				return err
			}
			if !locked {
				return ErrCouponDrawCampaignNotFound
			}
			current, err := repo.GetCampaign(id)
			if err != nil {
				return err
			}
			campaign.ID, campaign.CreatedAt = id, current.CreatedAt
			existing, err = repo.TierStock(id, time.Now().UTC())
			if err != nil {
				return err
			}
		}
		if err := repo.SaveCampaign(&campaign); err != nil {
			return err
		}
		existingByAmount := make(map[string]repository.CouponDrawTierStock, len(existing))
		for _, tier := range existing {
			existingByAmount[tier.Amount.String()] = tier
		}
		for _, tierInput := range input.Tiers {
			tier := existingByAmount[tierInput.Amount.String()]
			if tierInput.Quantity < tier.UsedCount+tier.Reserved {
				return ErrCouponDrawQuantityTooLow
			}
			tier.CampaignID, tier.Amount, tier.Quantity = campaign.ID, tierInput.Amount, tierInput.Quantity
			if err := repo.SaveTier(&tier.CouponDrawTier); err != nil {
				return err
			}
			delete(existingByAmount, tierInput.Amount.String())
		}
		for _, removed := range existingByAmount {
			if removed.Locked {
				return ErrCouponDrawTierLocked
			}
			if err := repo.DeleteTier(removed.ID); err != nil {
				return err
			}
		}
		var err error
		view, err = couponDrawCampaignView(repo, campaign, time.Now().UTC())
		return err
	})
	if err != nil {
		return nil, err
	}
	return &view, nil
}

func (s *CouponDrawService) validateCampaign(input CouponDrawCampaignInput) (models.CouponDrawCampaign, error) {
	name := strings.TrimSpace(input.Name)
	maxAmount := decimal.New(99999999, -2)
	if name == "" || utf8.RuneCountInString(name) > 100 ||
		input.StartsAt.IsZero() || !input.EndsAt.After(input.StartsAt) ||
		input.MinAmount.IsNegative() || input.MinAmount.GreaterThan(maxAmount) ||
		len(input.Tiers) == 0 || len(input.Tiers) > 20 {
		return models.CouponDrawCampaign{}, ErrCouponDrawCampaignInvalid
	}
	amounts := make(map[string]bool, len(input.Tiers))
	for _, tier := range input.Tiers {
		if !tier.Amount.IsPositive() || tier.Amount.GreaterThan(maxAmount) ||
			tier.Quantity < 1 || tier.Quantity > 1_000_000 || amounts[tier.Amount.String()] {
			return models.CouponDrawCampaign{}, ErrCouponDrawCampaignInvalid
		}
		amounts[tier.Amount.String()] = true
	}
	productIDs := make(models.UintArray, 0, len(input.ProductIDs))
	seen := make(map[uint]bool, len(input.ProductIDs))
	for _, id := range input.ProductIDs {
		if id == 0 {
			return models.CouponDrawCampaign{}, ErrCouponDrawCampaignInvalid
		}
		if !seen[id] {
			seen[id] = true
			productIDs = append(productIDs, id)
		}
	}
	if len(productIDs) > 0 {
		products, err := s.productRepo.ListByIDs(productIDs)
		if err != nil {
			return models.CouponDrawCampaign{}, err
		}
		if len(products) != len(productIDs) {
			return models.CouponDrawCampaign{}, ErrCouponDrawCampaignInvalid
		}
	}
	sort.Slice(productIDs, func(i, j int) bool { return productIDs[i] < productIDs[j] })
	return models.CouponDrawCampaign{
		Name:       name,
		IsActive:   input.IsActive,
		StartsAt:   input.StartsAt.UTC(),
		EndsAt:     input.EndsAt.UTC(),
		MinAmount:  input.MinAmount,
		ProductIDs: productIDs,
	}, nil
}

func couponDrawCampaignView(repo *repository.CouponDrawRepository, campaign models.CouponDrawCampaign, now time.Time) (CouponDrawCampaignView, error) {
	stock, err := repo.TierStock(campaign.ID, now)
	if err != nil {
		return CouponDrawCampaignView{}, err
	}
	tiers := make([]CouponDrawTierView, 0, len(stock))
	for _, tier := range stock {
		tiers = append(tiers, CouponDrawTierView{CouponDrawTierStock: tier, Remaining: couponDrawRemaining(tier)})
	}
	return CouponDrawCampaignView{CouponDrawCampaign: campaign, Tiers: tiers}, nil
}

func couponDrawRemaining(tier repository.CouponDrawTierStock) int {
	return max(0, tier.Quantity-tier.UsedCount-tier.Reserved)
}
