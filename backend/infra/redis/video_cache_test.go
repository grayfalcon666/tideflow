package redis

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	goredis "github.com/redis/go-redis/v9"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"tideflow/internal/models"
	"tideflow/internal/repository"
)

func TestVideoDetailCoalescesDatabaseFallback(t *testing.T) {
	cache := NewCache(nil)
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	query := func(_ context.Context, id uint) (*models.Video, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return &models.Video{ID: id}, nil
	}

	var requests sync.WaitGroup
	for range 24 {
		requests.Go(func() {
			video, err := cache.GetVideoDetail(context.Background(), 42, query)
			if err != nil || video == nil || video.ID != 42 {
				t.Errorf("video = %v, error = %v", video, err)
			}
		})
	}
	<-entered
	close(release)
	requests.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("database queries = %d, want 1", got)
	}
}

func TestVideoDatabaseFallbackSharesLimit(t *testing.T) {
	cache := NewCache(nil)
	for range videoDBConcurrency {
		cache.videoDBSlots <- struct{}{}
	}
	video, err := cache.GetVideoDetail(context.Background(), 42, func(context.Context, uint) (*models.Video, error) {
		return nil, errors.New("database called after fallback slots were exhausted")
	})
	if video != nil || !errors.Is(err, ErrVideoCacheBusy) {
		t.Fatalf("video = %v, error = %v, want busy", video, err)
	}
	_, err = cache.GetVideoByIDs(context.Background(), []uint{1, 2})
	if !errors.Is(err, ErrVideoCacheBusy) {
		t.Fatalf("batch error = %v, want busy", err)
	}
}

func TestVideoBloomAndRedisTTL(t *testing.T) {
	addr := os.Getenv("TIDEFLOW_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TIDEFLOW_TEST_REDIS_ADDR is unset")
	}
	ctx := context.Background()
	client := goredis.NewClient(&goredis.Options{Addr: addr, DB: 15})
	t.Cleanup(func() { _ = client.Close() })
	const seededID, newID, liveID, absentID = 42, 43, 44, 9999
	keys := []string{videoBloomKey, videoBloomReady, videoBloomSeed, VideoEntity(seededID), VideoEntity(newID)}
	if err := client.Del(ctx, keys...).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Del(ctx, keys...).Err() })

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gormDB, err := gorm.Open(mysql.New(mysql.Config{Conn: db, SkipInitializeWithVersion: true}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	const selectIDs = "SELECT .* FROM `videos` WHERE id > .* ORDER BY id LIMIT"
	mock.ExpectQuery(selectIDs).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(seededID))
	mock.ExpectQuery(selectIDs).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	cache := NewCache(client)
	cache.SetRepo(repository.New(gormDB))
	if err := cache.RegisterVideoID(ctx, liveID); err != nil {
		t.Fatal(err)
	}
	if got := cache.filterVideoIDs(ctx, []uint{absentID}); len(got) != 1 {
		t.Fatalf("uninitialized filter rejected %v", absentID)
	}
	if err := cache.InitVideoBloom(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cache.RegisterVideoID(ctx, newID); err != nil {
		t.Fatal(err)
	}
	if got := cache.filterVideoIDs(ctx, []uint{liveID, absentID}); len(got) != 1 || got[0] != liveID {
		t.Fatalf("initialized filter returned %v, want [%d]", got, liveID)
	}
	var calls int
	query := func(_ context.Context, id uint) (*models.Video, error) {
		calls++
		return &models.Video{ID: id}, nil
	}
	for range 3 {
		if video, err := cache.GetVideoDetail(ctx, absentID, query); err != nil || video != nil {
			t.Fatalf("absent video = %v, error = %v", video, err)
		}
	}
	if calls != 0 {
		t.Fatalf("absent video made %d database calls", calls)
	}
	ttls := make(map[time.Duration]bool)
	for _, id := range []uint{seededID, newID} {
		video, err := cache.GetVideoDetail(ctx, id, query)
		if err != nil || video == nil || video.ID != id {
			t.Fatalf("video = %v, error = %v, want ID %d", video, err, id)
		}
		ttl := client.PTTL(ctx, VideoEntity(id)).Val()
		if ttl < 55*time.Minute-time.Second || ttl > 65*time.Minute {
			t.Fatalf("Redis TTL = %v, want 55–65 minutes", ttl)
		}
		ttls[ttl] = true
	}
	if len(ttls) != 2 {
		t.Fatal("both Redis expirations were the same")
	}
	if err := client.Set(ctx, videoBloomReady, "old-server-run", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if got := cache.filterVideoIDs(ctx, []uint{absentID}); len(got) != 1 {
		t.Fatal("filter from an older Redis run rejected a video")
	}
	runID, err := videoBloomServerRun.Run(ctx, client, nil).Text()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Set(ctx, videoBloomReady, runID, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.Del(ctx, videoBloomKey).Err(); err != nil {
		t.Fatal(err)
	}
	if err := cache.RegisterVideoID(ctx, newID); err != nil {
		t.Fatal(err)
	}
	if got := cache.filterVideoIDs(ctx, []uint{seededID}); len(got) != 1 {
		t.Fatal("partially rebuilt filter rejected an existing video")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestVideoRegistrationFailureRollsBackCreate(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gormDB, err := gorm.Open(mysql.New(mysql.Config{Conn: db, SkipInitializeWithVersion: true}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `videos`").WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectRollback()
	registrationErr := errors.New("Redis unavailable")
	err = repository.New(gormDB).CreateVideoWithRegistration(context.Background(), &models.Video{}, func(_ context.Context, id uint) error {
		if id != 42 {
			t.Errorf("registered video ID = %d, want 42", id)
		}
		return registrationErr
	})
	if !errors.Is(err, registrationErr) {
		t.Fatalf("error = %v, want registration failure", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
