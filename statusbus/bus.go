package statusbus

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"

	"video-streaming-server/database"
	"video-streaming-server/shared"
	"video-streaming-server/types"
)

const (
	StreamName  = "dekho:events:video-status:v1"
	StreamGroup = "dekho-api"
)

type Bus struct {
	db       *sql.DB
	redis    *redis.Client
	group    string
	consumer string
}

func stopTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

func InsertVideoStatusOutboxEvent(ctx context.Context, tx *sql.Tx, userID types.UserID, response types.VideoResponseType) (string, error) {
	eventID := uuid.NewString()
	payload, err := json.Marshal(response)
	if err != nil {
		return "", fmt.Errorf("marshal video status event: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO outbox_events(event_id,aggregate_id,user_id,event_type,payload) VALUES($1,$2,$3,$4,$5)`, eventID, response.ID, string(userID), "video_status", string(payload))
	if err != nil {
		return "", fmt.Errorf("insert video status outbox event: %w", err)
	}
	return eventID, nil
}

func New(db *sql.DB, client *redis.Client) (*Bus, error) {
	instanceID := os.Getenv("API_INSTANCE_ID")
	if instanceID == "" {
		var err error
		instanceID, err = os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("get API hostname for stream group: %w", err)
		}
	}
	instanceID = strings.NewReplacer(" ", "-", ":", "-", "/", "-").Replace(instanceID)
	group := StreamGroup + "-" + instanceID
	consumer := instanceID + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
	return &Bus{db: db, redis: client, group: group, consumer: consumer}, nil
}

func (b *Bus) Run(ctx context.Context) error {
	retryDelay := time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := b.runOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		slog.Error("status event bus stopped; retrying setup", "error", err, "retry_in", retryDelay)
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			stopTimer(timer)
			return nil
		case <-timer.C:
		}
		retryDelay = min(retryDelay*2, time.Minute)
	}
}

func (b *Bus) runOnce(ctx context.Context) error {
	if err := b.redis.XGroupCreateMkStream(ctx, StreamName, b.group, "$").Err(); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("create status stream consumer group: %w", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	wake := make(chan struct{}, 1)
	listener := pq.NewListener(database.ListenerConnectionString(), 2*time.Second, 30*time.Second, func(event pq.ListenerEventType, err error) {
		if event == pq.ListenerEventReconnected {
			slog.Info("reconnected to PostgreSQL outbox notifications")
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		if err != nil {
			slog.Error("PostgreSQL outbox listener error", "error", err)
		}
	})
	defer listener.Close()
	if err := listener.Listen("dekho_outbox_events"); err != nil {
		return fmt.Errorf("listen for outbox events: %w", err)
	}
	initialRelayFailed := false
	if err := b.publishPending(runCtx); err != nil {
		slog.Error("initial outbox publish attempt failed; will retry", "error", err)
		initialRelayFailed = true
	}

	go b.consume(runCtx)
	cleanupTicker := time.NewTicker(24 * time.Hour)
	defer cleanupTicker.Stop()
	if err := b.cleanupPublished(runCtx); err != nil {
		slog.Error("failed to clean published outbox events", "error", err)
	}
	retryTimer := time.NewTimer(time.Hour)
	if !retryTimer.Stop() {
		<-retryTimer.C
	}
	retryDelay := 5 * time.Second
	if initialRelayFailed {
		retryTimer.Reset(retryDelay)
	}
	for {
		select {
		case <-runCtx.Done():
			return nil
		case <-cleanupTicker.C:
			if err := b.cleanupPublished(runCtx); err != nil {
				slog.Error("failed to clean published outbox events", "error", err)
			}
		case notification, ok := <-listener.Notify:
			if !ok {
				return errors.New("PostgreSQL outbox notification listener stopped")
			}
			if notification == nil {
				if err := b.publishPending(runCtx); err != nil {
					slog.Error("failed to publish pending video status events", "error", err)
					retryTimer.Reset(retryDelay)
					retryDelay = min(retryDelay*2, time.Minute)
				} else {
					retryDelay = 5 * time.Second
					stopTimer(retryTimer)
				}
				continue
			}
			if err := b.publishPending(runCtx); err != nil {
				slog.Error("failed to publish pending video status events", "error", err)
				retryTimer.Reset(retryDelay)
				retryDelay = min(retryDelay*2, time.Minute)
			} else {
				retryDelay = 5 * time.Second
				stopTimer(retryTimer)
			}
		case <-wake:
			if err := b.publishPending(runCtx); err != nil {
				slog.Error("failed to publish outbox events after PostgreSQL reconnect", "error", err)
				retryTimer.Reset(retryDelay)
				retryDelay = min(retryDelay*2, time.Minute)
			} else {
				retryDelay = 5 * time.Second
				stopTimer(retryTimer)
			}
		case <-retryTimer.C:
			if err := b.publishPending(runCtx); err != nil {
				slog.Error("outbox relay retry failed", "error", err)
				retryTimer.Reset(retryDelay)
				retryDelay = min(retryDelay*2, time.Minute)
			} else {
				retryDelay = 5 * time.Second
				stopTimer(retryTimer)
			}
		}
	}
}

func (b *Bus) cleanupPublished(ctx context.Context) error {
	for {
		result, err := b.db.ExecContext(ctx, `DELETE FROM outbox_events WHERE event_id IN (SELECT event_id FROM outbox_events WHERE published_at < NOW() - INTERVAL '30 days' ORDER BY published_at LIMIT 1000)`)
		if err != nil {
			return fmt.Errorf("delete retained outbox events: %w", err)
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("read deleted outbox event count: %w", err)
		}
		if deleted < 1000 {
			return nil
		}
	}
}

func (b *Bus) publishPending(ctx context.Context) error {
	for {
		tx, err := b.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin outbox relay transaction: %w", err)
		}
		rows, err := tx.QueryContext(ctx, `SELECT event_id,aggregate_id,user_id,event_type,payload FROM outbox_events WHERE published_at IS NULL ORDER BY created_at,event_id LIMIT 50 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("read pending outbox events: %w", err)
		}
		type row struct {
			id, videoID, userID, eventType string
			payload                        []byte
		}
		batch := make([]row, 0, 50)
		for rows.Next() {
			var item row
			if err := rows.Scan(&item.id, &item.videoID, &item.userID, &item.eventType, &item.payload); err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				return fmt.Errorf("scan pending outbox event: %w", err)
			}
			batch = append(batch, item)
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("iterate pending outbox events: %w", rowsErr)
		}
		for _, item := range batch {
			_, err := b.redis.XAdd(ctx, &redis.XAddArgs{
				Stream: StreamName,
				Values: map[string]any{
					"event_id": item.id,
					"video_id": item.videoID,
					"user_id":  item.userID,
					"event":    item.eventType,
					"data":     string(item.payload),
				},
			}).Result()
			if err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("publish status event %s to Redis Stream: %w", item.id, err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE outbox_events SET published_at=NOW() WHERE event_id=$1`, item.id); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("mark outbox event %s published: %w", item.id, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit outbox relay transaction: %w", err)
		}
		if len(batch) < 50 {
			return nil
		}
	}
}

func (b *Bus) consume(ctx context.Context) {
	claimTicker := time.NewTicker(30 * time.Second)
	defer claimTicker.Stop()
	claimCursor := "0-0"
	for {
		select {
		case <-ctx.Done():
			return
		case <-claimTicker.C:
			messages, nextCursor, err := b.redis.XAutoClaim(ctx, &redis.XAutoClaimArgs{
				Stream: StreamName, Group: b.group, Consumer: b.consumer,
				MinIdle: time.Minute, Start: claimCursor, Count: 50,
			}).Result()
			if err != nil && !errors.Is(err, redis.Nil) {
				slog.Error("failed reclaiming pending status events", "error", err)
			} else {
				b.handleMessages(ctx, messages)
				if nextCursor == "" || nextCursor == "0-0" {
					claimCursor = "0-0"
				} else {
					claimCursor = nextCursor
				}
			}
		default:
			streams, err := b.redis.XReadGroup(ctx, &redis.XReadGroupArgs{
				Group: b.group, Consumer: b.consumer,
				Streams: []string{StreamName, ">"}, Count: 50, Block: 5 * time.Second,
			}).Result()
			if err != nil && !errors.Is(err, redis.Nil) && !errors.Is(err, context.Canceled) {
				slog.Error("failed reading status stream", "error", err)
				time.Sleep(time.Second)
				continue
			}
			for _, stream := range streams {
				b.handleMessages(ctx, stream.Messages)
			}
		}
	}
}

func (b *Bus) handleMessages(ctx context.Context, messages []redis.XMessage) {
	for _, message := range messages {
		eventType, _ := message.Values["event"].(string)
		userID, _ := message.Values["user_id"].(string)
		payload, _ := message.Values["data"].(string)
		accepted := true
		var delivered <-chan struct{}
		if eventType == "video_status" && userID != "" && json.Valid([]byte(payload)) {
			var data any
			if err := json.Unmarshal([]byte(payload), &data); err != nil {
				slog.Error("invalid video status event payload", "stream_id", message.ID, "error", err)
			} else {
				eventID, _ := message.Values["event_id"].(string)
				delivered, accepted = shared.QueueEventToUserByID(userID, eventType, eventID, data)
			}
		}
		if !accepted {
			continue
		}
		if delivered != nil {
			select {
			case <-delivered:
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
				continue
			}
		}
		if err := b.redis.XAck(ctx, StreamName, b.group, message.ID).Err(); err != nil {
			slog.Error("failed acknowledging status stream event", "stream_id", message.ID, "error", err)
		}
	}
	if err := b.trimAcknowledged(ctx); err != nil {
		slog.Error("failed trimming acknowledged status events", "error", err)
	}
}

func (b *Bus) trimAcknowledged(ctx context.Context) error {
	groups, err := b.redis.XInfoGroups(ctx, StreamName).Result()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read status stream consumer groups: %w", err)
	}
	if len(groups) == 0 {
		return nil
	}
	activeGroups := groups[:0]
	for _, group := range groups {
		consumers, err := b.redis.XInfoConsumers(ctx, StreamName, group.Name).Result()
		if err != nil {
			return fmt.Errorf("read consumers for status stream group %s: %w", group.Name, err)
		}
		active := false
		for _, consumer := range consumers {
			if consumer.Idle <= 5*time.Minute {
				active = true
				break
			}
		}
		if !active {
			if err := b.redis.XGroupDestroy(ctx, StreamName, group.Name).Err(); err != nil {
				return fmt.Errorf("remove inactive status stream group %s: %w", group.Name, err)
			}
			continue
		}
		activeGroups = append(activeGroups, group)
	}
	groups = activeGroups
	if len(groups) == 0 {
		return nil
	}
	minID := ""
	for _, group := range groups {
		if group.Pending > 0 {
			return nil
		}
		if group.LastDeliveredID == "0-0" {
			return nil
		}
		if minID == "" {
			minID = group.LastDeliveredID
			continue
		}
		less, err := streamIDLess(group.LastDeliveredID, minID)
		if err != nil {
			return err
		}
		if less {
			minID = group.LastDeliveredID
		}
	}
	if minID == "" {
		return nil
	}
	if _, err := b.redis.XTrimMinID(ctx, StreamName, minID).Result(); err != nil {
		return fmt.Errorf("trim acknowledged status stream entries before %s: %w", minID, err)
	}
	return nil
}

func streamIDLess(left, right string) (bool, error) {
	parse := func(id string) (uint64, uint64, error) {
		parts := strings.SplitN(id, "-", 2)
		if len(parts) != 2 {
			return 0, 0, fmt.Errorf("invalid Redis stream ID %q", id)
		}
		milliseconds, err := strconv.ParseUint(parts[0], 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("parse Redis stream ID %q: %w", id, err)
		}
		sequence, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("parse Redis stream ID %q: %w", id, err)
		}
		return milliseconds, sequence, nil
	}
	leftMS, leftSeq, err := parse(left)
	if err != nil {
		return false, err
	}
	rightMS, rightSeq, err := parse(right)
	if err != nil {
		return false, err
	}
	return leftMS < rightMS || (leftMS == rightMS && leftSeq < rightSeq), nil
}
