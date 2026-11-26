package memory

import (
	"context"

	"example.com/order-service/internal/order"
)

type OrderRepository struct {
	items  []order.Order
	nextID int64
}

func NewOrderRepository() *OrderRepository {
	return &OrderRepository{
		items:  make([]order.Order, 0),
		nextID: 1,
	}
}

func (r *OrderRepository) Create(_ context.Context, value order.Order) (order.Order, error) {
	// TODO: assign an ID and store the order.
	value.ID = r.nextID
	r.nextID++
	r.items = append(r.items, cloneOrder(value))
	return value, nil
}

func (r *OrderRepository) GetByID(_ context.Context, id int64) (order.Order, error) {
	// TODO: return ErrOrderNotFound when the order does not exist.
	for _, stored := range r.items {
		if stored.ID == id {
			return cloneOrder(stored), nil
		}
	}
	return order.Order{}, order.ErrOrderNotFound
}

func (r *OrderRepository) List(_ context.Context) ([]order.Order, error) {
	// TODO: return all stored orders in creation order without exposing mutable internal state.
	result := make([]order.Order, len(r.items))
	for i, stored := range r.items {
		result[i] = cloneOrder(stored)
	}

	return result, nil
}

func (r *OrderRepository) Update(_ context.Context, value order.Order) (order.Order, error) {
	// TODO: replace an existing order or return ErrOrderNotFound.
	for i, stored := range r.items {
		if stored.ID == value.ID {
			r.items[i] = cloneOrder(value)
			return value, nil
		}
	}

	return order.Order{}, order.ErrOrderNotFound
}

func cloneOrder(value order.Order) order.Order {
	value.Items = append([]order.Item(nil), value.Items...)
	value.History = append([]order.StatusChange(nil), value.History...)
	return value
}
