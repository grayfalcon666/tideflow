package service

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	infraredis "tideflow/infra/redis"
	"tideflow/internal/models"
	"tideflow/internal/repository"
)

func TestPopularAndDetailReadTheSameVideoCounters(t *testing.T) {
	addr := os.Getenv("TIDEFLOW_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set TIDEFLOW_TEST_REDIS_ADDR to an isolated Redis instance")
	}
	ctx := context.Background()
	rdb := redis.NewClient(&redis.Options{Addr: addr, DB: 15})
	defer rdb.Close()

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	gormDB, err := gorm.Open(mysql.New(mysql.Config{Conn: db, SkipInitializeWithVersion: true}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.New(gormDB)
	cache := infraredis.NewCache(rdb)
	cache.SetRepo(repo)
	const videoID = uint(87501)
	cached := &models.Video{ID: videoID, AuthorID: 41, ViewCount: 2, LikesCount: 1, CommentCount: 1}
	if err := cache.SetVideoEntity(ctx, cached); err != nil {
		t.Fatal(err)
	}
	if err := rdb.Set(ctx, infraredis.ViewCount(videoID), 17, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, at := range []time.Time{now, now.Add(time.Minute)} {
		hot := infraredis.HotMerge("1m", at.Format("200601021504"))
		if err := rdb.ZAdd(ctx, hot, redis.Z{Score: 100, Member: videoID}).Err(); err != nil {
			t.Fatal(err)
		}
		defer rdb.Del(ctx, hot)
	}
	defer rdb.Del(ctx, infraredis.VideoEntity(videoID), infraredis.ViewCount(videoID))

	expectCounts := func() {
		mock.ExpectQuery("SELECT .*likes_count.*comment_count.*view_count.* FROM `videos`").
			WithArgs(videoID).
			WillReturnRows(sqlmock.NewRows([]string{"id", "likes_count", "comment_count", "view_count"}).
				AddRow(videoID, 3, 4, 8))
	}
	expectCounts()
	mock.ExpectQuery("SELECT .* FROM `accounts`").WithArgs(uint(41)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	feed := NewFeedService(repo, cache, rdb, 1000)
	items, _, _, err := feed.ListPopular(ctx, 0, 10, "1m")
	if err != nil || len(items) != 1 {
		t.Fatalf("popular items = %v, err = %v", items, err)
	}
	expectCounts()
	videoService := NewVideoService(repo, cache, 1000, "", nil)
	detail, err := videoService.GetVideoByID(ctx, videoID)
	if err != nil {
		t.Fatal(err)
	}
	for name, item := range map[string]*models.Video{"popular": items[0], "detail": detail} {
		if item.ViewCount != 17 || item.LikesCount != 3 || item.CommentCount != 4 {
			t.Errorf("%s shows views=%d likes=%d comments=%d", name, item.ViewCount, item.LikesCount, item.CommentCount)
		}
	}
	if err := rdb.Del(ctx, infraredis.ViewCount(videoID)).Err(); err != nil {
		t.Fatal(err)
	}
	expectCounts()
	detail, err = videoService.GetVideoByID(ctx, videoID)
	if err != nil || detail.ViewCount != 8 {
		t.Fatalf("missing Redis key: detail = %v, error = %v, want database view count 8", detail, err)
	}
	const viewerID = uint(98223)
	defer rdb.Del(ctx, infraredis.ViewLimit(viewerID, videoID))
	mock.ExpectQuery("SELECT .* FROM `videos`").
		WillReturnRows(sqlmock.NewRows([]string{"id", "view_count"}).AddRow(videoID, 8))
	for range 2 {
		count, err := videoService.RecordView(ctx, videoID, viewerID)
		if err != nil || count != 9 {
			t.Fatalf("recorded count = %d, error = %v, want 9 (one view after a missing key)", count, err)
		}
	}
	if cached.ViewCount != 2 || cached.LikesCount != 1 || cached.CommentCount != 1 {
		t.Error("refresh mutated the cached video")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
