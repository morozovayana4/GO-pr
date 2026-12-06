package memory_test

import (
	"context"
	"errors"
	"testing"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/memory"
	"github.com/stretchr/testify/require"
)

func TestRepositoryCopiesOrders(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewOrderRepository()
	item := order.Item{Name: "Pen", Quantity: 1, Price: 100}
	initialChange := order.StatusChange{Status: order.StatusNew}
	input := order.Order{
		Items:   []order.Item{item},
		Status:  order.StatusNew,
		History: []order.StatusChange{initialChange},
	}
	created, err := repo.Create(ctx, input)
	require.NoError(t, err)
	input.Items[0].Name = "changed input"
	created.History[0].Status = order.StatusCancelled

	got, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, []order.Item{item}, got.Items)
	require.Equal(t, []order.StatusChange{initialChange}, got.History)
	got.Items[0].Name = "changed lookup"

	listed, err := repo.List(ctx)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, []order.Item{item}, listed[0].Items)
	listed[0].History[0].Status = order.StatusCompleted

	got, err = repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, []order.StatusChange{initialChange}, got.History)
}

func TestRepositoryUpdate(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewOrderRepository()
	created, err := repo.Create(ctx, order.Order{
		Status:  order.StatusNew,
		History: []order.StatusChange{{Status: order.StatusNew}},
	})
	require.NoError(t, err)

	updateErr := errors.New("reject change")
	_, err = repo.Update(ctx, created.ID, func(value *order.Order) error {
		value.History[0].Status = order.StatusCancelled
		return updateErr
	})
	require.ErrorIs(t, err, updateErr)
	afterFailure, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, created, afterFailure)

	updated, err := repo.Update(ctx, created.ID, func(value *order.Order) error {
		value.ID = 99
		value.Status = order.StatusProcessing
		value.History = append(value.History, order.StatusChange{Status: order.StatusProcessing})
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, created.ID, updated.ID)
	require.Equal(t, order.StatusProcessing, updated.Status)
	require.Len(t, updated.History, 2)
	updated.History[1].Status = order.StatusCancelled
	stored, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, order.StatusProcessing, stored.History[1].Status)

	_, err = repo.GetByID(ctx, 99)
	require.ErrorIs(t, err, order.ErrOrderNotFound)
	_, err = repo.Update(ctx, 99, func(*order.Order) error {
		t.Fatal("update callback ran for a missing order")
		return nil
	})
	require.ErrorIs(t, err, order.ErrOrderNotFound)
}

func TestRepositoryConcurrentCreate(t *testing.T) {
	const count = 200
	ctx := context.Background()
	repo := memory.NewOrderRepository()
	start := make(chan struct{})
	type result struct {
		id  int64
		err error
	}
	results := make(chan result, count)
	for range count {
		go func() {
			<-start
			created, err := repo.Create(ctx, order.Order{Status: order.StatusNew})
			results <- result{id: created.ID, err: err}
		}()
	}
	close(start)

	ids := make(map[int64]struct{}, count)
	for range count {
		created := <-results
		require.NoError(t, created.err)
		ids[created.id] = struct{}{}
	}
	require.Len(t, ids, count)
	listed, err := repo.List(ctx)
	require.NoError(t, err)
	require.Len(t, listed, count)
	for i, stored := range listed {
		require.Equal(t, int64(i+1), stored.ID)
		require.Contains(t, ids, stored.ID)
	}
}
