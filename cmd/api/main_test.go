package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRunServerFinishesActiveRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	serverCtx, stop := context.WithCancel(context.Background())
	defer stop()
	address := make(chan string, 1)
	started := make(chan struct{})
	finish := make(chan struct{})
	server := &http.Server{
		Addr: "127.0.0.1:0",
		BaseContext: func(listener net.Listener) context.Context {
			address <- listener.Addr().String()
			return context.Background()
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-finish:
				w.WriteHeader(http.StatusNoContent)
			case <-r.Context().Done():
			}
		}),
	}
	t.Cleanup(func() { _ = server.Close() })
	stopping := make(chan struct{})
	server.RegisterOnShutdown(func() { close(stopping) })
	stopped := make(chan error, 1)
	go func() { stopped <- runServer(serverCtx, server) }()
	addr := waitFor(t, ctx, address, "HTTP listener")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr, nil)
	require.NoError(t, err)
	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport}
	type result struct {
		status int
		err    error
	}
	response := make(chan result, 1)
	go func() {
		res, err := client.Do(req)
		if err != nil {
			response <- result{err: err}
			return
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		response <- result{status: res.StatusCode, err: err}
	}()
	select {
	case <-started:
	case got := <-response:
		t.Fatalf("request returned before the handler started: status %d, error %v", got.status, got.err)
	case <-ctx.Done():
		t.Fatalf("waiting for active request: %v", ctx.Err())
	}
	stop()
	waitFor(t, ctx, stopping, "shutdown")

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatal("server accepted a new connection during shutdown")
	}
	select {
	case err := <-stopped:
		t.Fatalf("server stopped before the request finished: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(finish)
	got := waitFor(t, ctx, response, "HTTP response")
	require.NoError(t, got.err)
	require.Equal(t, http.StatusNoContent, got.status)
	require.NoError(t, waitFor(t, ctx, stopped, "server stop"))
}

func waitFor[T any](t *testing.T, ctx context.Context, ch <-chan T, name string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatalf("waiting for %s: %v", name, ctx.Err())
		var zero T
		return zero
	}
}
