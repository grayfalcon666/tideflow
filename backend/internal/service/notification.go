package service

import (
	"context"
	"strconv"
	"time"

	"tideflow/internal/models"
	"tideflow/internal/repository"
)

type NotificationService struct {
	repo *repository.Repository
}

func NewNotificationService(repo *repository.Repository) *NotificationService {
	return &NotificationService{repo: repo}
}

func (s *NotificationService) CreateNotification(ctx context.Context, recipientID, senderID uint, notifType string, targetID uint, content string) error {
	notif := &models.Notification{
		RecipientID: recipientID,
		SenderID:    senderID,
		Type:        notifType,
		TargetID:    targetID,
		Content:     content,
		IsRead:      false,
		CreatedAt:   time.Now(),
	}
	return s.repo.CreateNotification(ctx, notif)
}

func (s *NotificationService) GetNotifications(ctx context.Context, userID uint, cursor string, limit int) ([]*NotificationItem, *string, bool, error) {
	var before time.Time
	if cursor != "" {
		ts, err := strconv.ParseInt(cursor, 10, 64)
		if err == nil {
			before = time.UnixMilli(ts)
		}
	}

	notifs, err := s.repo.GetNotifications(ctx, userID, before, limit+1)
	if err != nil {
		return nil, nil, false, err
	}

	hasMore := len(notifs) > limit
	if hasMore {
		notifs = notifs[:limit]
	}

	if len(notifs) == 0 {
		return []*NotificationItem{}, nil, false, nil
	}

	senderIDs := make([]uint, len(notifs))
	var commentIDs []uint
	for i, n := range notifs {
		senderIDs[i] = n.SenderID
		if n.Type == "comment" {
			commentIDs = append(commentIDs, n.TargetID)
		}
	}

	accounts, err := s.repo.GetAccountsByIDs(ctx, senderIDs)
	if err != nil {
		return nil, nil, false, err
	}
	senders := make(map[uint]*models.Account, len(accounts))
	for _, account := range accounts {
		senders[account.ID] = account
	}

	var commentVideos map[uint]uint
	if len(commentIDs) > 0 {
		commentVideos, err = s.repo.GetVideosByCommentIDs(ctx, commentIDs)
		if err != nil {
			return nil, nil, false, err
		}
	}

	items := make([]*NotificationItem, len(notifs))
	for i, n := range notifs {
		sender := senders[n.SenderID]
		senderBrief := &NotificationUserBrief{ID: n.SenderID}
		if sender != nil {
			senderBrief.Username = sender.Username
			senderBrief.AvatarURL = sender.AvatarURL
		}

		var videoID uint
		switch n.Type {
		case "like":
			videoID = n.TargetID
		case "comment":
			videoID = commentVideos[n.TargetID]
		}
		items[i] = &NotificationItem{
			ID:        n.ID,
			Sender:    senderBrief,
			Type:      n.Type,
			TargetID:  n.TargetID,
			VideoID:   videoID,
			Content:   n.Content,
			IsRead:    n.IsRead,
			CreatedAt: n.CreatedAt,
		}
	}

	var nextCursor *string
	if hasMore && len(notifs) > 0 {
		nc := strconv.FormatInt(notifs[len(notifs)-1].CreatedAt.UnixMilli(), 10)
		nextCursor = &nc
	}

	return items, nextCursor, hasMore, nil
}

func (s *NotificationService) MarkRead(ctx context.Context, userID uint, ids []uint) error {
	return s.repo.MarkNotificationsRead(ctx, userID, ids)
}

func (s *NotificationService) CountUnread(ctx context.Context, userID uint) (int64, error) {
	return s.repo.CountUnreadNotifications(ctx, userID)
}

type NotificationItem struct {
	ID        uint                   `json:"id"`
	Sender    *NotificationUserBrief `json:"sender"`
	Type      string                 `json:"type"`
	TargetID  uint                   `json:"target_id"`
	VideoID   uint                   `json:"video_id,omitempty"`
	Content   string                 `json:"content"`
	IsRead    bool                   `json:"is_read"`
	CreatedAt time.Time              `json:"created_at"`
}

type NotificationUserBrief struct {
	ID        uint   `json:"id"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatar_url"`
}
