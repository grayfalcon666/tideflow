package handler

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"tideflow/internal/mq"
)

func TestSSEFlushesAndStreamsRefresh(t *testing.T) {
	addr := os.Getenv("TIDEFLOW_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TIDEFLOW_TEST_REDIS_ADDR is unset")
	}
	hub := mq.NewSSEHub()
	defer hub.Close()
	router := gin.New()
	router.GET("/stream", func(c *gin.Context) {
		c.Set("user_id", uint(42))
		NewSSEHandler(hub).Stream(c)
	})
	server := httptest.NewServer(router)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("stream did not send its headers before a notification: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("response status = %d, headers = %v", resp.StatusCode, resp.Header)
	}

	// A Redis subscription confirmation signals clients to reload anything
	// they might have missed, including when Redis reconnects.
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	go hub.Listen(ctx, rdb)
	reader := bufio.NewReader(resp.Body)
	event, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(event) != "event:message" {
		t.Fatalf("event = %q, error = %v", event, err)
	}
	data, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(data) != "data:refresh" {
		t.Fatalf("data = %q, error = %v", data, err)
	}
}
