package admin

import (
	"errors"

	"github.com/dujiao-next/internal/http/handlers/shared"
	"github.com/dujiao-next/internal/http/response"
	"github.com/dujiao-next/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *Handler) ListCouponDrawCampaigns(c *gin.Context) {
	campaigns, err := h.CouponDrawService.ListCampaigns()
	if err != nil {
		shared.RespondError(c, response.CodeInternal, "error.coupon_draw_campaign_load_failed", err)
		return
	}
	response.Success(c, campaigns)
}

func (h *Handler) CreateCouponDrawCampaign(c *gin.Context) {
	h.saveCouponDrawCampaign(c, 0)
}

func (h *Handler) UpdateCouponDrawCampaign(c *gin.Context) {
	id, err := shared.ParseParamUint(c, "id")
	if err != nil || id == 0 {
		shared.RespondError(c, response.CodeBadRequest, "error.bad_request", err)
		return
	}
	h.saveCouponDrawCampaign(c, id)
}

func (h *Handler) saveCouponDrawCampaign(c *gin.Context, id uint) {
	var req service.CouponDrawCampaignInput
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	campaign, err := h.CouponDrawService.SaveCampaign(id, req)
	switch {
	case err == nil:
		response.Success(c, campaign)
	case errors.Is(err, service.ErrCouponDrawCampaignInvalid):
		shared.RespondError(c, response.CodeBadRequest, "error.coupon_draw_campaign_invalid", nil)
	case errors.Is(err, service.ErrCouponDrawCampaignNotFound):
		shared.RespondError(c, response.CodeNotFound, "error.coupon_draw_campaign_not_found", nil)
	case errors.Is(err, service.ErrCouponDrawTierLocked):
		shared.RespondError(c, response.CodeBadRequest, "error.coupon_draw_tier_locked", nil)
	case errors.Is(err, service.ErrCouponDrawQuantityTooLow):
		shared.RespondError(c, response.CodeBadRequest, "error.coupon_draw_quantity_too_low", nil)
	default:
		shared.RespondError(c, response.CodeInternal, "error.coupon_draw_campaign_save_failed", err)
	}
}
