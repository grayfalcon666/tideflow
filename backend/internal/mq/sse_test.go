package mq

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"tideflow/internal/models"
	"tideflow/internal/repository"
)

func TestNotificationWorkerSignalsSeparateAPIHubs(t *testing.T) {
	addr := os.Getenv("TIDEFLOW_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TIDEFLOW_TEST_REDIS_ADDR is unset")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	workerRedis := redis.NewClient(&redis.Options{Addr: addr})
	defer workerRedis.Close()
	if err := workerRedis.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}

	api1 := NewSSEHub()
	api2 := NewSSEHub()
	defer api1.Close()
	defer api2.Close()
	firstTab, removeFirstTab := api1.Register(42)
	defer removeFirstTab()
	secondTab, removeSecondTab := api1.Register(42)
	defer removeSecondTab()
	otherInstance, removeOtherInstance := api2.Register(42)
	defer removeOtherInstance()
	otherUser, removeOtherUser := api2.Register(7)
	defer removeOtherUser()

	for _, hub := range []*SSEHub{api1, api2} {
		client := redis.NewClient(&redis.Options{Addr: addr})
		defer client.Close()
		go hub.Listen(ctx, client)
	}
	receive := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case _, ok := <-ch:
			if !ok {
				t.Fatal("SSE connection closed before refresh")
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for SSE refresh")
		}
	}
	// Drain the initial refresh sent when each API subscription is ready.
	for _, ch := range []<-chan struct{}{firstTab, secondTab, otherInstance, otherUser} {
		receive(ch)
	}
	removeFirstTab()

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	gormDB, err := gorm.Open(mysql.New(mysql.Config{Conn: db, SkipInitializeWithVersion: true}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `notifications`").WillReturnResult(sqlmock.NewResult(99, 1))
	mock.ExpectCommit()

	worker := NewNotificationWorker(nil, workerRedis, repository.New(gormDB))
	worker.saveAndSignal(ctx, &models.Notification{RecipientID: 42, SenderID: 12, Type: "like", CreatedAt: time.Now()})
	receive(secondTab)
	receive(otherInstance)
	select {
	case <-otherUser:
		t.Fatal("unrelated user received a refresh")
	case <-firstTab:
		t.Fatal("disconnected tab received a refresh")
	default:
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
