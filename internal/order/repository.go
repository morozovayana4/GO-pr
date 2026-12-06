package order

import "context"

// Repository describes the storage operations required by the business layer.
// The current-control implementation must keep data in memory.
type Repository interface {
	Create(ctx context.Context, value Order) (Order, error)
	GetByID(ctx context.Context, id int64) (Order, error)
	List(ctx context.Context) ([]Order, error)
	// Update applies change to the current order atomically and saves it only on success.
	// The callback runs synchronously and must not call the repository.
	Update(ctx context.Context, id int64, change func(*Order) error) (Order, error)
}
