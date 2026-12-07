package mq

import (
	"context"
	"strconv"
	"sync"

	"github.com/redis/go-redis/v9"

	infraredis "tideflow/infra/redis"
)

const notificationChannel = infraredis.Version + ":notifications:changed"

// SSEHub tracks the live connections on one API instance. Each channel only
// signals that the client needs to refresh, so one pending signal is enough.
type SSEHub struct {
	mu      sync.Mutex
	clients map[uint]map[chan struct{}]struct{}
	closed  bool
}

func NewSSEHub() *SSEHub {
	return &SSEHub{clients: make(map[uint]map[chan struct{}]struct{})}
}

func (h *SSEHub) Register(userID uint) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(ch)
		return ch, func() {}
	}

	if h.clients[userID] == nil {
		h.clients[userID] = make(map[chan struct{}]struct{})
	}
	h.clients[userID][ch] = struct{}{}
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.clients[userID], ch)
		if len(h.clients[userID]) == 0 {
			delete(h.clients, userID)
		}
	}
}

func (h *SSEHub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, clients := range h.clients {
		for ch := range clients {
			close(ch)
		}
	}
	clear(h.clients)
}

func signalClients(clients map[chan struct{}]struct{}) {
	for ch := range clients {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (h *SSEHub) Listen(ctx context.Context, rdb *redis.Client) {
	sub := rdb.Subscribe(ctx, notificationChannel)
	defer sub.Close()
	messages := sub.ChannelWithSubscriptions()
	for {
		select {
		case <-ctx.Done():
			return
		case message, ok := <-messages:
			if !ok {
				return
			}
			switch event := message.(type) {
			case *redis.Subscription:
				if event.Kind == "subscribe" {
					// Also fires when Redis reconnects. Refresh any clients
					// that might have missed messages during the outage.
					h.mu.Lock()
					for _, clients := range h.clients {
						signalClients(clients)
					}
					h.mu.Unlock()
				}
			case *redis.Message:
				id, err := strconv.ParseUint(event.Payload, 10, strconv.IntSize)
				if err == nil && id != 0 {
					h.mu.Lock()
					signalClients(h.clients[uint(id)])
					h.mu.Unlock()
				}
			}
		}
	}
}
