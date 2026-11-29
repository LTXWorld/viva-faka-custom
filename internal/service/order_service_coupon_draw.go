package service

import "strings"

func (s *OrderService) ClaimCouponDraw(input CreateOrderInput) (*CouponDrawResult, error) {
	if input.UserID == 0 {
		return nil, ErrInvalidOrderItem
	}
	return s.claimCouponDraw(orderCreateParams{
		UserID:              input.UserID,
		Items:               input.Items,
		CheckoutID:          input.CheckoutID,
		ClientIP:            input.ClientIP,
		SkipManualFormCheck: true,
	})
}

func (s *OrderService) ClaimGuestCouponDraw(input CreateGuestOrderInput) (*CouponDrawResult, error) {
	email, err := normalizeGuestEmail(input.Email)
	if err != nil {
		return nil, err
	}
	password := strings.TrimSpace(input.OrderPassword)
	if password == "" {
		return nil, ErrGuestPasswordRequired
	}
	return s.claimCouponDraw(orderCreateParams{
		GuestEmail:          email,
		GuestPassword:       password,
		Items:               input.Items,
		CheckoutID:          input.CheckoutID,
		ClientIP:            input.ClientIP,
		IsGuest:             true,
		SkipManualFormCheck: true,
	})
}

func (s *OrderService) claimCouponDraw(input orderCreateParams) (*CouponDrawResult, error) {
	if s.couponDrawService == nil {
		return nil, ErrCouponDrawUnavailable
	}
	result, err := s.buildOrderResult(input)
	if err != nil {
		return nil, err
	}
	return s.couponDrawService.claim(input, result.OrderItems)
}
