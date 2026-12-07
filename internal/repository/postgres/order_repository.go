package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"example.com/order-service/internal/order"
)

type OrderRepository struct {
	db *sql.DB
}

func NewOrderRepository(db *sql.DB) *OrderRepository {
	return &OrderRepository{db: db}
}

const selectOrders = `
SELECT o.id, o.total_price, o.status, o.created_at,
    COALESCE((SELECT json_agg(json_build_object(
        'name', i.name, 'quantity', i.quantity, 'price', i.price
    ) ORDER BY i.position) FROM order_items i WHERE i.order_id = o.id), '[]'::json),
    COALESCE((SELECT json_agg(json_build_object(
        'status', h.status, 'changed_at', h.changed_at
    ) ORDER BY h.changed_at, h.id) FROM order_status_history h WHERE h.order_id = o.id), '[]'::json)
FROM orders o`

const selectOrderByID = selectOrders + ` WHERE o.id = $1`

func (r *OrderRepository) Create(ctx context.Context, value order.Order) (order.Order, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return order.Order{}, err
	}
	defer tx.Rollback()

	err = tx.QueryRowContext(ctx, `
        INSERT INTO orders (total_price, status, created_at)
        VALUES ($1, $2, $3) RETURNING id, created_at`,
		value.TotalPrice, value.Status, value.CreatedAt,
	).Scan(&value.ID, &value.CreatedAt)
	if err != nil {
		return order.Order{}, err
	}
	if err := insertItems(ctx, tx, value.ID, value.Items); err != nil {
		return order.Order{}, err
	}
	if err := insertHistory(ctx, tx, value.ID, value.History); err != nil {
		return order.Order{}, err
	}
	if err := tx.Commit(); err != nil {
		return order.Order{}, err
	}
	value.CreatedAt = value.CreatedAt.UTC()
	return value, nil
}

func (r *OrderRepository) GetByID(ctx context.Context, id int64) (order.Order, error) {
	return scanOrder(r.db.QueryRowContext(ctx, selectOrderByID, id))
}

func (r *OrderRepository) List(ctx context.Context) ([]order.Order, error) {
	rows, err := r.db.QueryContext(ctx, selectOrders+` ORDER BY o.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]order.Order, 0)
	for rows.Next() {
		value, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *OrderRepository) Update(ctx context.Context, id int64, change func(*order.Order) error) (order.Order, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return order.Order{}, err
	}
	defer tx.Rollback()

	if err := tx.QueryRowContext(ctx, `SELECT id FROM orders WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return order.Order{}, order.ErrOrderNotFound
		}
		return order.Order{}, err
	}
	current, err := scanOrder(tx.QueryRowContext(ctx, selectOrderByID, id))
	if err != nil {
		return order.Order{}, err
	}
	value := current
	value.Items = slices.Clone(current.Items)
	value.History = slices.Clone(current.History)
	if err := change(&value); err != nil {
		return order.Order{}, err
	}
	value.ID = id
	err = tx.QueryRowContext(ctx, `
        UPDATE orders SET total_price = $1, status = $2, created_at = $3
        WHERE id = $4 RETURNING created_at`,
		value.TotalPrice, value.Status, value.CreatedAt, id,
	).Scan(&value.CreatedAt)
	if err != nil {
		return order.Order{}, err
	}

	if !slices.Equal(current.Items, value.Items) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM order_items WHERE order_id = $1`, id); err != nil {
			return order.Order{}, err
		}
		if err := insertItems(ctx, tx, id, value.Items); err != nil {
			return order.Order{}, err
		}
	}

	historyToInsert := value.History
	storedCount := len(current.History)
	if len(historyToInsert) >= storedCount && slices.Equal(historyToInsert[:storedCount], current.History) {
		historyToInsert = historyToInsert[storedCount:]
	} else if _, err := tx.ExecContext(ctx, `DELETE FROM order_status_history WHERE order_id = $1`, id); err != nil {
		return order.Order{}, err
	}
	if err := insertHistory(ctx, tx, id, historyToInsert); err != nil {
		return order.Order{}, err
	}
	if err := tx.Commit(); err != nil {
		return order.Order{}, err
	}
	value.CreatedAt = value.CreatedAt.UTC()
	return value, nil
}

func insertItems(ctx context.Context, tx *sql.Tx, id int64, items []order.Item) error {
	for index, item := range items {
		_, err := tx.ExecContext(ctx, `
            INSERT INTO order_items (order_id, position, name, quantity, price)
            VALUES ($1, $2, $3, $4, $5)`, id, index+1, item.Name, item.Quantity, item.Price)
		if err != nil {
			return err
		}
	}
	return nil
}

func insertHistory(ctx context.Context, tx *sql.Tx, id int64, history []order.StatusChange) error {
	for _, change := range history {
		_, err := tx.ExecContext(ctx, `
            INSERT INTO order_status_history (order_id, status, changed_at)
            VALUES ($1, $2, $3)`, id, change.Status, change.ChangedAt)
		if err != nil {
			return err
		}
	}
	return nil
}

func scanOrder(row interface{ Scan(...any) error }) (order.Order, error) {
	var value order.Order
	var items, history []byte
	err := row.Scan(&value.ID, &value.TotalPrice, &value.Status, &value.CreatedAt, &items, &history)
	if errors.Is(err, sql.ErrNoRows) {
		return order.Order{}, order.ErrOrderNotFound
	}
	if err != nil {
		return order.Order{}, err
	}
	if err := json.Unmarshal(items, &value.Items); err != nil {
		return order.Order{}, err
	}
	if err := json.Unmarshal(history, &value.History); err != nil {
		return order.Order{}, err
	}
	value.CreatedAt = value.CreatedAt.UTC()
	for i := range value.History {
		value.History[i].ChangedAt = value.History[i].ChangedAt.UTC()
	}
	return value, nil
}
