package service_test

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/service"
	"github.com/stretchr/testify/require"
)

func TestCreate(t *testing.T) {
	cases := []struct {
		name  string
		items []order.Item
		total int64
		err   error
	}{
		{
			name: "calculates the total for two items",
			items: []order.Item{
				{Name: "Notebook", Quantity: 3, Price: 400},
				{Name: "Pen", Quantity: 2, Price: 150},
			},
			total: 1500,
		},
		{name: "empty order", err: order.ErrInvalidOrder},
		{name: "empty name", items: []order.Item{{Name: "", Quantity: 1, Price: 100}}, err: order.ErrInvalidOrder},
		{name: "blank name", items: []order.Item{{Name: " ", Quantity: 1, Price: 100}}, err: order.ErrInvalidOrder},
		{name: "zero quantity", items: []order.Item{{Name: "Pen", Quantity: 0, Price: 100}}, err: order.ErrInvalidOrder},
		{name: "negative quantity", items: []order.Item{{Name: "Pen", Quantity: -1, Price: 100}}, err: order.ErrInvalidOrder},
		{name: "zero price", items: []order.Item{{Name: "Pen", Quantity: 1, Price: 0}}, err: order.ErrInvalidOrder},
		{name: "negative price", items: []order.Item{{Name: "Pen", Quantity: 1, Price: -100}}, err: order.ErrInvalidOrder},
		{name: "total overflows int64", items: []order.Item{{Name: "Pen", Quantity: 2, Price: math.MaxInt64}}, err: order.ErrInvalidOrder},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := fakeRepository{}
			svc := service.NewOrderService(repo)
			got, err := svc.Create(context.Background(), order.CreateOrderInput{Items: tc.items})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.Empty(t, repo)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(1), got.ID)
			require.Equal(t, tc.items, got.Items)
			require.Equal(t, tc.total, got.TotalPrice)
			require.Equal(t, order.StatusNew, got.Status)
			require.False(t, got.CreatedAt.IsZero())
			require.Equal(t, []order.StatusChange{
				{Status: order.StatusNew, ChangedAt: got.CreatedAt},
			}, got.History)
			require.Equal(t, got, repo[got.ID])
		})
	}
}

func TestGetByID(t *testing.T) {
	stored := order.Order{ID: 4, Status: order.StatusNew}
	cases := []struct {
		name string
		id   int64
		err  error
	}{
		{name: "order exists", id: 4},
		{name: "order is missing", id: 99, err: order.ErrOrderNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := service.NewOrderService(fakeRepository{stored.ID: stored})
			got, err := svc.GetByID(context.Background(), tc.id)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, stored, got)
		})
	}
}

func TestList(t *testing.T) {
	first := order.Order{ID: 1, Status: order.StatusNew}
	second := order.Order{ID: 2, Status: order.StatusProcessing}
	cases := []struct {
		name string
		repo fakeRepository
		want []order.Order
	}{
		{name: "empty list", repo: fakeRepository{}, want: []order.Order{}},
		{name: "two orders", repo: fakeRepository{2: second, 1: first}, want: []order.Order{first, second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := service.NewOrderService(tc.repo)
			got, err := svc.List(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestUpdateStatus(t *testing.T) {
	cases := []struct {
		name string
		from order.Status
		to   order.Status
		err  error
	}{
		{name: "starts processing", from: order.StatusNew, to: order.StatusProcessing},
		{name: "cancels a new order", from: order.StatusNew, to: order.StatusCancelled},
		{name: "completes a processing order", from: order.StatusProcessing, to: order.StatusCompleted},
		{name: "cancels a processing order", from: order.StatusProcessing, to: order.StatusCancelled},
		{name: "cannot skip processing", from: order.StatusNew, to: order.StatusCompleted, err: order.ErrInvalidStatusTransition},
		{name: "cannot repeat the same status", from: order.StatusNew, to: order.StatusNew, err: order.ErrInvalidStatusTransition},
		{name: "completed is final", from: order.StatusCompleted, to: order.StatusProcessing, err: order.ErrInvalidStatusTransition},
		{name: "cancelled is final", from: order.StatusCancelled, to: order.StatusProcessing, err: order.ErrInvalidStatusTransition},
		{name: "unknown status", from: order.StatusNew, to: "shipped", err: order.ErrInvalidStatus},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			firstChange := order.StatusChange{Status: tc.from, ChangedAt: time.Unix(100, 0).UTC()}
			before := order.Order{ID: 1, Status: tc.from, History: []order.StatusChange{firstChange}}
			repo := fakeRepository{before.ID: before}
			svc := service.NewOrderService(repo)
			got, err := svc.UpdateStatus(context.Background(), before.ID, tc.to)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.Equal(t, before, repo[before.ID])
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.to, got.Status)
			require.Len(t, got.History, 2)
			require.Equal(t, firstChange, got.History[0])
			require.Equal(t, tc.to, got.History[1].Status)
			require.True(t, got.History[1].ChangedAt.After(firstChange.ChangedAt))
			require.Equal(t, got, repo[before.ID])
		})
	}
}

func TestUpdateStatusMissingOrder(t *testing.T) {
	svc := service.NewOrderService(fakeRepository{})
	_, err := svc.UpdateStatus(context.Background(), 99, order.StatusProcessing)
	require.ErrorIs(t, err, order.ErrOrderNotFound)
}

func TestHistory(t *testing.T) {
	early := order.StatusChange{Status: order.StatusNew, ChangedAt: time.Unix(100, 0).UTC()}
	late := order.StatusChange{Status: order.StatusProcessing, ChangedAt: time.Unix(200, 0).UTC()}
	cases := []struct {
		name string
		id   int64
		want []order.StatusChange
		err  error
	}{
		{name: "oldest change first", id: 1, want: []order.StatusChange{early, late}},
		{name: "missing order", id: 99, err: order.ErrOrderNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := fakeRepository{1: {ID: 1, History: []order.StatusChange{late, early}}}
			svc := service.NewOrderService(repo)
			got, err := svc.History(context.Background(), tc.id)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

type fakeRepository map[int64]order.Order

func (r fakeRepository) Create(_ context.Context, value order.Order) (order.Order, error) {
	var lastID int64
	for id := range r {
		lastID = max(lastID, id)
	}

	value.ID = lastID + 1
	r[value.ID] = value
	return value, nil
}

func (r fakeRepository) GetByID(_ context.Context, id int64) (order.Order, error) {
	value, exists := r[id]
	if !exists {
		return order.Order{}, order.ErrOrderNotFound
	}
	value.History = slices.Clone(value.History)
	return value, nil
}

func (r fakeRepository) List(_ context.Context) ([]order.Order, error) {
	ids := make([]int64, 0, len(r))
	for id := range r {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	result := make([]order.Order, 0, len(ids))
	for _, id := range ids {
		result = append(result, r[id])
	}
	return result, nil
}

func (r fakeRepository) Update(ctx context.Context, id int64, change func(*order.Order) error) (order.Order, error) {
	value, err := r.GetByID(ctx, id)
	if err != nil {
		return order.Order{}, err
	}
	value.Items = slices.Clone(value.Items)
	if err := change(&value); err != nil {
		return order.Order{}, err
	}
	value.ID = id
	r[id] = value
	return value, nil
}
