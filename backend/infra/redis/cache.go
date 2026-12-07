package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"time"

	"github.com/patrickmn/go-cache"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"tideflow/internal/models"
	"tideflow/internal/repository"
)

const (
	// L1 本地缓存 TTL，设计文档要求 5s
	L1TTL = 5 * time.Second
	// L2 Redis 缓存 TTL，视频实体 1h
	L2TTL = time.Hour
	// 软标记 TTL，防止击穿标记的过期时间
	sfLabelTTL         = 30 * time.Second
	videoDBConcurrency = 16
	videoDBWait        = 200 * time.Millisecond
	videoLoadTimeout   = 3 * time.Second
	// 关注流冷拉取缓存 TTL，设计文档要求 24h
	followCacheTTL = 24 * time.Hour
)

var ErrVideoCacheBusy = errors.New("video cache database fallback is busy")

type Cache struct {
	local        *cache.Cache
	rdb          *redis.Client
	sf           *singleflight.Group
	repo         *repository.Repository
	videoDBSlots chan struct{}
}

func NewCache(rdb *redis.Client) *Cache {
	return &Cache{
		local:        cache.New(L1TTL, 2*L1TTL),
		rdb:          rdb,
		sf:           &singleflight.Group{},
		videoDBSlots: make(chan struct{}, videoDBConcurrency),
	}
}

// SetRepo 设置 repository 引用（用于 DB 降级回填）
func (c *Cache) SetRepo(repo *repository.Repository) {
	c.repo = repo
}

// GetRedis returns the underlying redis client for low-level operations.
func (c *Cache) GetRedis() *redis.Client {
	return c.rdb
}

// ---------------------------------------------------------------
// 视频实体缓存（统一 L1 key 格式为 VideoEntity(id)）
// ---------------------------------------------------------------

func (c *Cache) GetVideoEntity(ctx context.Context, id uint) (*models.Video, error) {
	videos, err := c.GetVideoByIDs(ctx, []uint{id})
	if err != nil {
		return nil, err
	}
	return videos[0], nil
}

func (c *Cache) GetVideoByIDs(ctx context.Context, ids []uint) ([]*models.Video, error) {
	videos, err := c.getVideos(ctx, ids, "batch", c.getVideosFromDB)
	if err != nil {
		return nil, err
	}
	results := make([]*models.Video, len(ids))
	for i, id := range ids {
		if video := videos[id]; video != nil {
			// Feed callers enrich their own copy with account data.
			copy := *video
			results[i] = &copy
		}
	}
	return results, nil
}

func (c *Cache) getVideosFromDB(ctx context.Context, ids []uint) ([]*models.Video, error) {
	if c.repo == nil {
		return nil, errors.New("video cache repository not set")
	}
	return c.repo.GetVideosByIDs(ctx, ids)
}

func (c *Cache) getVideos(ctx context.Context, ids []uint, mode string, load func(context.Context, []uint) ([]*models.Video, error)) (map[uint]*models.Video, error) {
	videos := make(map[uint]*models.Video, len(ids))
	var misses []uint
	for _, id := range ids {
		if value, ok := c.local.Get(VideoEntity(id)); ok {
			videos[id] = value.(*models.Video)
		} else {
			misses = append(misses, id)
		}
	}
	if len(misses) == 0 {
		return videos, nil
	}
	slices.Sort(misses)
	misses = slices.Compact(misses)
	key := fmt.Sprintf("%s:%v", mode, misses)
	result := c.sf.DoChan(key, func() (any, error) {
		// One caller cancelling must not cancel work shared by other callers.
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), videoLoadTimeout)
		defer cancel()
		return c.loadVideos(loadCtx, misses, load)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case shared := <-result:
		if shared.Err != nil {
			return nil, shared.Err
		}
		for id, video := range shared.Val.(map[uint]*models.Video) {
			videos[id] = video
		}
		return videos, nil
	}
}

func (c *Cache) loadVideos(ctx context.Context, ids []uint, load func(context.Context, []uint) ([]*models.Video, error)) (map[uint]*models.Video, error) {
	videos := make(map[uint]*models.Video, len(ids))
	uncached := make([]uint, 0, len(ids))
	for _, id := range ids {
		if value, ok := c.local.Get(VideoEntity(id)); ok {
			videos[id] = value.(*models.Video)
		} else {
			uncached = append(uncached, id)
		}
	}
	if len(uncached) == 0 {
		return videos, nil
	}

	// Leave time for a bounded MySQL fallback when Redis is slow or offline.
	redisCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	if c.rdb != nil {
		values, err := c.rdb.MGet(redisCtx, makeRedisKeys(uncached, VideoEntity)...).Result()
		if err == nil {
			for i, value := range values {
				if raw, ok := value.(string); ok {
					var video models.Video
					if json.Unmarshal([]byte(raw), &video) == nil && video.ID == uncached[i] {
						videos[video.ID] = &video
						c.local.Set(VideoEntity(video.ID), &video, L1TTL)
					}
				}
			}
		}
	}
	misses := uncached[:0]
	for _, id := range uncached {
		if videos[id] == nil {
			misses = append(misses, id)
		}
	}
	misses = c.filterVideoIDs(redisCtx, misses)
	cancel()
	if len(misses) == 0 {
		return videos, nil
	}

	wait, stopWaiting := context.WithTimeout(ctx, videoDBWait)
	defer stopWaiting()
	select {
	case c.videoDBSlots <- struct{}{}:
	case <-wait.Done():
		return nil, ErrVideoCacheBusy
	}
	rows, err := load(ctx, misses)
	<-c.videoDBSlots
	if err != nil {
		return nil, err
	}
	refillCtx, cancelRefill := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancelRefill()
	var pipe redis.Pipeliner
	if c.rdb != nil {
		pipe = c.rdb.Pipeline()
	}
	for _, video := range rows {
		videos[video.ID] = video
		if video.DeletedAt.Valid {
			continue
		}
		key := VideoEntity(video.ID)
		c.local.Set(key, video, L1TTL)
		if pipe != nil {
			if data, err := json.Marshal(video); err == nil {
				pipe.Set(refillCtx, key, data, videoRedisTTL())
			}
		}
	}
	if pipe != nil && pipe.Len() > 0 {
		_, _ = pipe.Exec(refillCtx)
	}
	return videos, nil
}

func (c *Cache) SetVideoEntity(ctx context.Context, video *models.Video) error {
	if video == nil {
		return fmt.Errorf("video is nil")
	}
	key := VideoEntity(video.ID)
	data, err := json.Marshal(video)
	if err != nil {
		return err
	}
	c.local.Set(key, video, L1TTL)
	if c.rdb == nil {
		return nil
	}
	return c.rdb.Set(ctx, key, data, videoRedisTTL()).Err()
}

func videoRedisTTL() time.Duration {
	// Redis expiration uses millisecond precision.
	return L2TTL - 5*time.Minute + time.Duration(rand.Int64N(600_001))*time.Millisecond
}

func (c *Cache) InvalidateVideo(id uint) {
	key := VideoEntity(id)
	c.local.Delete(key)
	c.rdb.Del(context.Background(), key) // 同时删除 L2
}

// GetVideoDetail uses the caller's query so the API can still identify soft-deleted videos.
func (c *Cache) GetVideoDetail(ctx context.Context, id uint, dbQuery func(context.Context, uint) (*models.Video, error)) (*models.Video, error) {
	videos, err := c.getVideos(ctx, []uint{id}, "detail", func(ctx context.Context, ids []uint) ([]*models.Video, error) {
		video, err := dbQuery(ctx, ids[0])
		if err != nil || video == nil {
			return nil, err
		}
		return []*models.Video{video}, nil
	})
	if err != nil {
		return nil, err
	}
	return videos[id], nil
}

// SetVideoDetail 兼容旧调用，统一写入 VideoEntity。
func (c *Cache) SetVideoDetail(ctx context.Context, video *models.Video) error {
	return c.SetVideoEntity(ctx, video)
}

// InvalidateVideoDetail 兼容旧调用，统一用 InvalidateVideo。
func (c *Cache) InvalidateVideoDetail(id uint) {
	c.InvalidateVideo(id)
}

// InvalidateSubtitle deletes subtitle cache from L2 Redis.
func (c *Cache) InvalidateSubtitle(videoID uint) {
	key := VideoSubtitle(videoID)
	c.rdb.Del(context.Background(), key)
}

// InvalidateWordbank deletes wordbank cache from L2 Redis.
func (c *Cache) InvalidateWordbank(videoID uint) {
	key := VideoWordbank(videoID)
	c.rdb.Del(context.Background(), key)
}

// InvalidateVideoSubtitleAndWordbank deletes video entity, subtitle, and wordbank caches.
func (c *Cache) InvalidateVideoSubtitleAndWordbank(videoID uint) {
	c.InvalidateVideo(videoID)
	c.InvalidateSubtitle(videoID)
	c.InvalidateWordbank(videoID)
}

// ---------------------------------------------------------------
// 学习习惯 — Bitmap 打卡
// ---------------------------------------------------------------

// SetHabitBitmap sets the habit bitmap for the given day of year.
// The key expires at the end of the current year.
func (c *Cache) SetHabitBitmap(ctx context.Context, key string, dayOfYear int) {
	now := time.Now()
	yearEnd := time.Date(now.Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
	ttl := yearEnd.Sub(now) + 24*time.Hour // extra day buffer
	c.rdb.SetBit(ctx, key, int64(dayOfYear-1), 1)
	c.rdb.Expire(ctx, key, ttl)
}

// GetHabitStats returns total check-in days and current streak from the bitmap.
func (c *Cache) GetHabitStats(ctx context.Context, key string) (totalDays int, currentStreak int) {
	countCmd := c.rdb.BitCount(ctx, key, nil)
	totalDays = int(countCmd.Val())

	// Calculate current streak by scanning backward from today
	today := time.Now()
	dayOfYear := today.YearDay()
	streak := 0
	for d := dayOfYear; d >= 1; d-- {
		bit, err := c.rdb.GetBit(ctx, key, int64(d-1)).Result()
		if err != nil || bit != 1 {
			break
		}
		streak++
	}
	return totalDays, streak
}

// GetTodayWords returns cached today's words from Redis.
func (c *Cache) GetTodayWords(ctx context.Context, key string) (string, error) {
	return c.rdb.Get(ctx, key).Result()
}

// SetTodayWords caches today's words with TTL until end of day.
func (c *Cache) SetTodayWords(ctx context.Context, key string, data string) {
	now := time.Now()
	eod := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	ttl := eod.Sub(now) + time.Minute
	c.rdb.Set(ctx, key, data, ttl)
}

// InvalidateTodayWords removes the today's words cache entry.
func (c *Cache) InvalidateTodayWords(ctx context.Context, key string) {
	c.rdb.Del(ctx, key)
}

// ---------------------------------------------------------------
// 学习队列 & 批次管理
// ---------------------------------------------------------------

const batchTTL = 24 * time.Hour

// PushQueueHead pushes a word to the HEAD of the queue (for wrong answers → immediate retry).
func (c *Cache) PushQueueHead(ctx context.Context, key, word string) {
	c.rdb.LPush(ctx, key, word)
}

// PushQueueTail pushes multiple words to the TAIL of the queue (for batch construction).
func (c *Cache) PushQueueTail(ctx context.Context, key string, words []string) {
	if len(words) == 0 {
		return
	}
	vals := make([]interface{}, len(words))
	for i, w := range words {
		vals[i] = w
	}
	c.rdb.RPush(ctx, key, vals...)
}

// PopQueueWord pops a word from the TAIL of the queue (FIFO: first in, first out).
func (c *Cache) PopQueueWord(ctx context.Context, key string) (string, error) {
	return c.rdb.RPop(ctx, key).Result()
}

// RemoveQueueWord removes a specific word from the queue (used before re-push on wrong).
func (c *Cache) RemoveQueueWord(ctx context.Context, key, word string) int64 {
	n, _ := c.rdb.LRem(ctx, key, 1, word).Result()
	return n
}

// GetQueueLength returns the number of words remaining in the queue.
func (c *Cache) GetQueueLength(ctx context.Context, key string) (int64, error) {
	return c.rdb.LLen(ctx, key).Result()
}

// GetQueueWords returns all words currently in the queue (for response construction).
func (c *Cache) GetQueueWords(ctx context.Context, key string) ([]string, error) {
	return c.rdb.LRange(ctx, key, 0, -1).Result()
}

// SetBatchInfo stores batch metadata as a Redis Hash with 24h TTL.
func (c *Cache) SetBatchInfo(ctx context.Context, key string, info map[string]interface{}) {
	c.rdb.HSet(ctx, key, info)
	c.rdb.Expire(ctx, key, batchTTL)
}

// GetBatchInfo returns all fields of the batch hash. Returns nil if key doesn't exist.
func (c *Cache) GetBatchInfo(ctx context.Context, key string) (map[string]string, error) {
	result, err := c.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

// DeleteBatchAndQueue deletes both the batch hash and the queue list.
func (c *Cache) DeleteBatchAndQueue(ctx context.Context, batchKey, queueKey string) {
	c.rdb.Del(ctx, batchKey, queueKey)
}

// ---------------------------------------------------------------
// 冷拉取缓存重建
// ---------------------------------------------------------------

// RebuildFollowCache builds the cold follow cache for a user when they page past
// their Inbox boundary. fetchOutbox must return videoIDs and their publish timestamps
// (as unix seconds) for correct sorting.
func (c *Cache) RebuildFollowCache(ctx context.Context, uid uint, before time.Time, limit int, normalAuthors []uint, fetchOutbox func(ctx context.Context, authorID uint, before time.Time, limit int) ([]redis.Z, error)) error {
	// 软标记防多实例并发重建
	labelKey := SFLabel(fmt.Sprintf("fallback:followcache:%d", uid))
	set, err := c.rdb.SetNX(ctx, labelKey, "1", sfLabelTTL).Result()
	if err != nil {
		return err
	}
	if !set {
		// 已有其他实例在重建
		return nil
	}
	defer c.rdb.Del(ctx, labelKey)

	cacheKey := FeedCache(uid, before.Format(time.RFC3339Nano), limit)

	var allScores []redis.Z
	for _, authorID := range normalAuthors {
		scores, err := fetchOutbox(ctx, authorID, before, limit)
		if err != nil || len(scores) == 0 {
			continue
		}
		allScores = append(allScores, scores...)
	}

	if len(allScores) == 0 {
		return nil
	}

	// 按 Score（即发布时间戳）降序排序
	sort.Slice(allScores, func(i, j int) bool {
		return allScores[i].Score > allScores[j].Score
	})

	// 去重（按 member 即 videoID）
	seen := make(map[string]bool)
	deduped := make([]redis.Z, 0, len(allScores))
	for _, z := range allScores {
		memberStr, ok := z.Member.(string)
		if !ok {
			continue
		}
		if !seen[memberStr] {
			seen[memberStr] = true
			deduped = append(deduped, z)
		}
	}

	if len(deduped) > limit {
		deduped = deduped[:limit]
	}

	// 写入 ZSET，先清空再批量插入
	c.rdb.Del(ctx, cacheKey)
	if len(deduped) > 0 {
		c.rdb.ZAdd(ctx, cacheKey, deduped...)
	}
	c.rdb.Expire(ctx, cacheKey, followCacheTTL)
	return nil
}

// ---------------------------------------------------------------
// 内部辅助函数
// ---------------------------------------------------------------

func makeRedisKeys(ids []uint, fn func(uint) string) []string {
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = fn(id)
	}
	return keys
}
