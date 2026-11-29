package public

import (
	"github.com/dujiao-next/internal/http/handlers/shared"
	"github.com/dujiao-next/internal/http/response"
	"github.com/dujiao-next/internal/service"
	"github.com/gin-gonic/gin"
)

type couponDrawClaimRequest struct {
	CheckoutID string             `json:"checkout_id" binding:"required"`
	Items      []OrderItemRequest `json:"items" binding:"required"`
}

type guestCouponDrawClaimRequest struct {
	couponDrawClaimRequest
	Email         string `json:"email" binding:"required"`
	OrderPassword string `json:"order_password" binding:"required"`
}

func (h *Handler) ClaimCouponDraw(c *gin.Context) {
	userID, ok := shared.GetUserID(c)
	if !ok {
		return
	}
	var req couponDrawClaimRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	result, err := h.OrderService.ClaimCouponDraw(service.CreateOrderInput{
		UserID: userID, CheckoutID: req.CheckoutID, Items: couponDrawOrderItems(req.Items), ClientIP: c.ClientIP(),
	})
	if err != nil {
		respondUserOrderPreviewError(c, err)
		return
	}
	response.Success(c, result)
}

func (h *Handler) ClaimGuestCouponDraw(c *gin.Context) {
	var req guestCouponDrawClaimRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.RespondBindError(c, err)
		return
	}
	result, err := h.OrderService.ClaimGuestCouponDraw(service.CreateGuestOrderInput{
		Email: req.Email, OrderPassword: req.OrderPassword, CheckoutID: req.CheckoutID,
		Items: couponDrawOrderItems(req.Items), ClientIP: c.ClientIP(),
	})
	if err != nil {
		respondGuestOrderPreviewError(c, err)
		return
	}
	response.Success(c, result)
}

func couponDrawOrderItems(request []OrderItemRequest) []service.CreateOrderItem {
	items := make([]service.CreateOrderItem, 0, len(request))
	for _, item := range request {
		items = append(items, service.CreateOrderItem{
			ProductID:       item.ProductID,
			SKUID:           item.SKUID,
			Quantity:        item.Quantity,
			FulfillmentType: item.FulfillmentType,
		})
	}
	return items
}
