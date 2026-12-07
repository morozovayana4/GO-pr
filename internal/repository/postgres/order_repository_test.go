package postgres_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestPostgresOrderTransactions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db := openTestDB(t, ctx)
	repo := postgres.NewOrderRepository(db)
	orders := service.NewOrderService(repo)
	input := order.CreateOrderInput{Items: []order.Item{{Name: "Pen", Quantity: 2, Price: 150}}}

	t.Run("create rolls back on history error", func(t *testing.T) {
		now := time.Now().UTC()
		_, err := repo.Create(ctx, order.Order{
			Items:      input.Items,
			TotalPrice: 300,
			Status:     order.StatusNew,
			CreatedAt:  now,
			History: []order.StatusChange{
				{Status: order.StatusNew, ChangedAt: now},
				{Status: "invalid", ChangedAt: now},
			},
		})
		requireCheckViolation(t, err)
		var hasRows bool
		err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM orders) OR EXISTS (SELECT 1 FROM order_items) OR EXISTS (SELECT 1 FROM order_status_history)`).Scan(&hasRows)
		require.NoError(t, err)
		require.False(t, hasRows, "rollback left rows in the database")
	})

	t.Run("status change rolls back on history error", func(t *testing.T) {
		created, err := orders.Create(ctx, input)
		require.NoError(t, err)
		_, err = repo.Update(ctx, created.ID, func(value *order.Order) error {
			value.Status = order.StatusProcessing
			value.History = append(value.History, order.StatusChange{Status: "invalid", ChangedAt: time.Now().UTC()})
			return nil
		})
		requireCheckViolation(t, err)

		stored, err := repo.GetByID(ctx, created.ID)
		require.NoError(t, err)
		require.Equal(t, order.StatusNew, stored.Status)
		require.Len(t, stored.History, 1)
		require.Equal(t, order.StatusNew, stored.History[0].Status)
	})

	t.Run("only one concurrent PATCH succeeds", func(t *testing.T) {
		created, err := orders.Create(ctx, input)
		require.NoError(t, err)

		hold, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer hold.Rollback()
		var lockedID int64
		err = hold.QueryRowContext(ctx, `SELECT id FROM orders WHERE id = $1 FOR UPDATE`, created.ID).Scan(&lockedID)
		require.NoError(t, err)

		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		router := handler.NewRouter(orders, logger)
		path := fmt.Sprintf("/api/v1/orders/%d/status", lockedID)
		responses := make(chan int, 2)
		for range 2 {
			go func() {
				req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"status":"processing"}`)).WithContext(ctx)
				req.Header.Set("Content-Type", "application/json")
				res := httptest.NewRecorder()
				router.ServeHTTP(res, req)
				responses <- res.Code
			}()
		}
		require.Eventually(t, func() bool {
			var bothWaiting bool
			err := db.QueryRowContext(ctx, `SELECT count(*) = 2 FROM pg_stat_activity WHERE application_name = current_setting('application_name') AND wait_event_type = 'Lock'`).Scan(&bothWaiting)
			return err == nil && bothWaiting
		}, 5*time.Second, 20*time.Millisecond)
		require.NoError(t, hold.Commit())

		codes := make([]int, 2)
		for i := range codes {
			select {
			case codes[i] = <-responses:
			case <-ctx.Done():
				t.Fatalf("waiting for PATCH responses: %v", ctx.Err())
			}
		}
		require.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, codes)

		stored, err := repo.GetByID(ctx, created.ID)
		require.NoError(t, err)
		require.Equal(t, order.StatusProcessing, stored.Status)
		require.Len(t, stored.History, 2)
		require.Equal(t, order.StatusNew, stored.History[0].Status)
		require.Equal(t, order.StatusProcessing, stored.History[1].Status)
	})
}

func requireCheckViolation(t *testing.T, err error) {
	t.Helper()
	var pgErr *pq.Error
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "23514", string(pgErr.Code))
}

func openTestDB(t *testing.T, ctx context.Context) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	connectionURL, err := url.Parse(dsn)
	if err != nil || (connectionURL.Scheme != "postgres" && connectionURL.Scheme != "postgresql") {
		t.Fatal("TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	migration, err := os.ReadFile("../../../migrations/000001_create_orders.up.sql")
	require.NoError(t, err)

	var suffix [8]byte
	_, err = rand.Read(suffix[:])
	require.NoError(t, err)
	schema := fmt.Sprintf("orders_test_%x", suffix)
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	_, err = admin.ExecContext(ctx, `CREATE SCHEMA `+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := admin.ExecContext(cleanupCtx, `DROP SCHEMA `+schema+` CASCADE`)
		require.NoError(t, err)
	})

	params := connectionURL.Query()
	params.Set("search_path", schema)
	params.Set("application_name", schema)
	connectionURL.RawQuery = params.Encode()
	db, err := sql.Open("postgres", connectionURL.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var currentSchema string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&currentSchema))
	require.Equal(t, schema, currentSchema)
	_, err = db.ExecContext(ctx, string(migration))
	require.NoError(t, err)
	return db
}
