package service

import (
	"context"
	"strconv"

	goredis "github.com/redis/go-redis/v9"

	infraredis "tideflow/infra/redis"
	"tideflow/internal/models"
	"tideflow/internal/repository"
)

// Refresh mutable counters on request-owned video copies, leaving the entity cache intact.
func refreshVideoCounters(ctx context.Context, repo *repository.Repository, rdb *goredis.Client, videos []*models.Video) {
	ids := make([]uint, 0, len(videos))
	byID := make(map[uint][]*models.Video, len(videos))
	for _, video := range videos {
		if video == nil {
			continue
		}
		if len(byID[video.ID]) == 0 {
			ids = append(ids, video.ID)
		}
		byID[video.ID] = append(byID[video.ID], video)
	}
	if len(ids) == 0 {
		return
	}
	if counters, err := repo.GetVideoCounters(ctx, ids); err == nil {
		for _, row := range counters {
			for _, video := range byID[row.ID] {
				video.LikesCount = row.LikesCount
				video.CommentCount = row.CommentCount
				video.ViewCount = row.ViewCount
			}
		}
	}
	applyLiveViewCounts(ctx, rdb, videos)
}

func applyLiveViewCounts(ctx context.Context, rdb *goredis.Client, videos []*models.Video) {
	keys := make([]string, 0, len(videos))
	items := make([]*models.Video, 0, len(videos))
	for _, video := range videos {
		if video != nil {
			keys = append(keys, infraredis.ViewCount(video.ID))
			items = append(items, video)
		}
	}
	if rdb == nil || len(keys) == 0 {
		return
	}
	values, err := rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return
	}
	for i, value := range values {
		if raw, ok := value.(string); ok {
			if count, err := strconv.ParseInt(raw, 10, 64); err == nil {
				items[i].ViewCount = max(items[i].ViewCount, count)
			}
		}
	}
}
