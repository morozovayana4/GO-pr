package service

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"example.com/order-service/internal/order"
)

var knownStatuses = []order.Status{
	order.StatusNew,
	order.StatusProcessing,
	order.StatusCompleted,
	order.StatusCancelled,
}

type OrderService struct {
	repository order.Repository
}

func NewOrderService(repository order.Repository) *OrderService {
	return &OrderService{repository: repository}
}

func (s *OrderService) Create(ctx context.Context, input order.CreateOrderInput) (order.Order, error) {
	// TODO: validate input, calculate total, set initial status and history,
	// then save the order through the repository interface.
	if len(input.Items) == 0 {
		return order.Order{}, order.ErrInvalidOrder
	}
	var total int64
	for _, item := range input.Items {
		if strings.TrimSpace(item.Name) == "" || item.Quantity <= 0 || item.Price <= 0 {
			return order.Order{}, order.ErrInvalidOrder
		}

		quantity := int64(item.Quantity)
		if item.Price > (math.MaxInt64-total)/quantity {
			return order.Order{}, order.ErrInvalidOrder
		}
		total += item.Price * quantity
	}

	now := time.Now().UTC()
	value := order.Order{
		Items:      input.Items,
		TotalPrice: total,
		Status:     order.StatusNew,
		CreatedAt:  now,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: now}},
	}

	return s.repository.Create(ctx, value)
}

func (s *OrderService) GetByID(ctx context.Context, id int64) (order.Order, error) {
	// TODO: implement the scenario through the repository interface.
	return s.repository.GetByID(ctx, id)
}

func (s *OrderService) List(ctx context.Context) ([]order.Order, error) {
	// TODO: implement the scenario through the repository interface.
	return s.repository.List(ctx)
}

func (s *OrderService) UpdateStatus(ctx context.Context, id int64, status order.Status) (order.Order, error) {
	// TODO: validate the requested transition, update current status and history,
	// then persist the changed order.
	if !slices.Contains(knownStatuses, status) {
		return order.Order{}, order.ErrInvalidStatus
	}
	value, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return order.Order{}, err
	}
	fromNew := value.Status == order.StatusNew &&
		(status == order.StatusProcessing || status == order.StatusCancelled)
	fromProcessing := value.Status == order.StatusProcessing &&
		(status == order.StatusCompleted || status == order.StatusCancelled)
	if !fromNew && !fromProcessing {
		return order.Order{}, order.ErrInvalidStatusTransition
	}
	value.Status = status
	value.History = append(value.History, order.StatusChange{
		Status:    status,
		ChangedAt: time.Now().UTC(),
	})
	return s.repository.Update(ctx, value)
}

func (s *OrderService) History(ctx context.Context, id int64) ([]order.StatusChange, error) {
	// TODO: return status changes in chronological order.

	value, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(value.History, func(a, b order.StatusChange) int {
		return a.ChangedAt.Compare(b.ChangedAt)
	})
	return value.History, nil
}
