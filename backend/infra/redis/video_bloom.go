package redis

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	videoBloomBits   = 1 << 23
	videoBloomHashes = 7
	videoBloomKey    = Version + ":video:bloom"
	videoBloomReady  = videoBloomKey + ":ready"
	videoBloomSeed   = videoBloomKey + ":seed"
)

// Redis can restart from an older snapshot. Readiness applies only to the
// server run in which the bitmap was fully seeded.
const redisRunID = `local run_id = string.match(redis.call('INFO', 'server'), 'run_id:([a-f0-9]+)')`

var videoBloomServerRun = redis.NewScript(redisRunID + `return run_id`)

var seedVideoBloom = redis.NewScript(redisRunID + `
	if run_id ~= ARGV[2] then
		return redis.error_reply('Redis restarted during video Bloom filter initialization')
	end
	redis.call('SET', KEYS[3], ARGV[1], 'EX', 60)
	redis.call('BITOP', 'OR', KEYS[1], KEYS[1], KEYS[3])
	redis.call('DEL', KEYS[3])
	redis.call('SETBIT', KEYS[1], ARGV[3], 1)
	redis.call('SET', KEYS[2], run_id)
	return 1
`)

var checkVideoBloom = redis.NewScript(redisRunID + `
	if redis.call('GET', KEYS[2]) ~= run_id or redis.call('GETBIT', KEYS[1], ARGV[1]) == 0 then
		return {}
	end
	local matches = {}
	for i = 2, #ARGV, 7 do
		local matched = 1
		for j = i, i + 6 do
			if redis.call('GETBIT', KEYS[1], ARGV[j]) == 0 then
				matched = 0
				break
			end
		end
		table.insert(matches, matched)
	end
	return matches
`)

// Use stable hashes so different API instances write and check the same bits.
func videoBloomOffsets(id uint) [videoBloomHashes]int64 {
	mix := func(x uint64) uint64 {
		x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
		x = (x ^ (x >> 27)) * 0x94d049bb133111eb
		return x ^ (x >> 31)
	}
	first := mix(uint64(id))
	step := mix(uint64(id)+0x9e3779b97f4a7c15) | 1
	var offsets [videoBloomHashes]int64
	for i := range offsets {
		offsets[i] = int64((first + uint64(i)*step) % videoBloomBits)
	}
	return offsets
}

// InitVideoBloom seeds all existing IDs, including soft-deleted videos whose
// details can still be requested. Live registrations are merged into the seed.
func (c *Cache) InitVideoBloom(ctx context.Context) error {
	runID, err := videoBloomServerRun.Run(ctx, c.rdb, nil).Text()
	if err != nil {
		return err
	}
	bitmap := make([]byte, videoBloomBits/8)
	var after uint
	for {
		ids, err := c.repo.ListVideoIDs(ctx, after, 1000)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			for _, bit := range videoBloomOffsets(id) {
				bitmap[bit/8] |= 1 << (7 - bit%8)
			}
		}
		after = ids[len(ids)-1]
	}
	return seedVideoBloom.Run(ctx, c.rdb, []string{videoBloomKey, videoBloomReady, videoBloomSeed}, bitmap, runID, videoBloomBits).Err()
}

func (c *Cache) RegisterVideoID(ctx context.Context, id uint) error {
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	args := make([]any, 0, videoBloomHashes*4)
	for _, offset := range videoBloomOffsets(id) {
		args = append(args, "SET", "u1", offset, 1)
	}
	if err := c.rdb.BitField(ctx, videoBloomKey, args...).Err(); err != nil {
		return fmt.Errorf("register video %d in Bloom filter: %w", id, err)
	}
	return nil
}

func (c *Cache) filterVideoIDs(ctx context.Context, ids []uint) []uint {
	if c.rdb == nil || len(ids) == 0 {
		return ids
	}
	args := make([]any, 1, 1+len(ids)*videoBloomHashes)
	args[0] = videoBloomBits
	for _, id := range ids {
		for _, offset := range videoBloomOffsets(id) {
			args = append(args, offset)
		}
	}
	matches, err := checkVideoBloom.Run(ctx, c.rdb, []string{videoBloomKey, videoBloomReady}, args...).Int64Slice()
	if err != nil || len(matches) != len(ids) {
		return ids
	}
	candidates := ids[:0]
	for i, id := range ids {
		if matches[i] == 1 {
			candidates = append(candidates, id)
		}
	}
	return candidates
}
