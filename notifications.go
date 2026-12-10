package iridiumlaravel

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	lnotification "go.laravel.com/notification"
	"go.laravel.com/schema"

	"github.com/goiridium/iridium/core/auth/user"
	"github.com/goiridium/iridium/core/notification"
)

// NotificationsTable is the table Notifications keeps the inbox in.
const NotificationsTable = "iridium_notifications"

// Notifications gives the panels Iridium's notification inbox, kept in the
// app's database (NotificationsTable, which the plugin migrates), and
// registers NotificationChannel, so Laravel code puts notifications in a
// user's inbox with notification.Send and a Message. Call it on the plugin
// that builds the process's Iridium app.
//
// Iridium code persists with Notification.PersistContext and the request's
// or job's context; Notification.Persist has no context to reach the
// database with, and fails.
func (p *Plugin) Notifications() *Plugin {
	p.inbox = true
	return p
}

var notificationsMigration = db.Migration{Name: "2026_12_10_000001_create_iridium_notifications_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, NotificationsTable, func(table *schema.Blueprint) {
		table.String("id").Length(36).Primary()
		table.BigInteger("user_id")
		table.String("title")
		table.Text("description")
		table.String("type").Length(32)
		table.Text("actions")
		table.Timestamp("created_at")
		table.Timestamp("read_at").Nullable().Index()
		table.Index("user_id", "created_at")
	})
}}

// inboxCentre is the centre Notifications installs: Iridium's, on the
// plugin's store.
func inboxCentre() notification.PersistedCentre {
	return notification.NewPersistedCentre[*notification.Record](inboxStore{}, func() *notification.Record { return &notification.Record{} })
}

var errInboxUnbound = errors.New("iridium: the notification inbox reaches the database through a context: use Notification.PersistContext, or send a Message through Laravel")

// inboxStore keeps the inbox in NotificationsTable, through the database
// of the context Iridium binds: the request's, or the job's.
type inboxStore struct{ ctx context.Context }

// WithContext implements notification.StoreBinder.
func (s inboxStore) WithContext(ctx context.Context) notification.PersistedStore[*notification.Record] {
	return inboxStore{ctx: ctx}
}

// run runs fn in the store's context, turning Laravel's panics (a context
// with no database) into errors.
func (s inboxStore) run(fn func(ctx context.Context) error) (err error) {
	if s.ctx == nil {
		return errInboxUnbound
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if bug, ok := r.(runtime.Error); ok {
			panic(bug)
		}
		err = fmt.Errorf("iridium: notification inbox: %v", r)
	}()
	return fn(s.ctx)
}

func mine(userID uint) *db.Query {
	return db.Table(NotificationsTable).WhereEq("user_id", int64(userID))
}

func (s inboxStore) Create(record *notification.Record) error {
	return s.CreateMany([]*notification.Record{record})
}

func (s inboxStore) CreateMany(records []*notification.Record) error {
	if len(records) == 0 {
		return nil
	}
	rows := make([]db.Values, 0, len(records))
	for _, r := range records {
		actions, err := json.Marshal(r.Actions)
		if err != nil {
			return fmt.Errorf("iridium: a notification's actions: %w", err)
		}
		var readAt any
		if r.ReadAt != nil {
			readAt = r.ReadAt.UTC()
		}
		rows = append(rows, db.Values{
			"id": r.ID, "user_id": int64(r.UserID), "title": r.Title, "description": r.Description,
			"type": r.Type, "actions": string(actions), "created_at": r.CreatedAt.UTC(), "read_at": readAt,
		})
	}
	return s.run(func(ctx context.Context) error { return db.Table(NotificationsTable).Insert(ctx, rows...) })
}

// inboxRow is a row of NotificationsTable.
type inboxRow struct {
	ID          string     `json:"id"`
	UserID      int64      `json:"user_id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Type        string     `json:"type"`
	Actions     string     `json:"actions"`
	CreatedAt   time.Time  `json:"created_at"`
	ReadAt      *time.Time `json:"read_at"`
}

func (r inboxRow) record() (*notification.Record, error) {
	var actions []notification.ActionInvocation
	if err := json.Unmarshal([]byte(cmp.Or(r.Actions, "null")), &actions); err != nil {
		return nil, fmt.Errorf("iridium: notification %s's actions: %w", r.ID, err)
	}
	return &notification.Record{
		ID: r.ID, UserID: uint(r.UserID), Title: r.Title, Description: r.Description, Type: r.Type,
		CreatedAt: r.CreatedAt, ReadAt: r.ReadAt, Actions: actions,
	}, nil
}

func (s inboxStore) List(userID uint, limit int) (records []*notification.Record, err error) {
	err = s.run(func(ctx context.Context) error {
		rows, err := mine(userID).OrderByDesc("created_at").Limit(limit).Get[inboxRow](ctx)
		if err != nil {
			return err
		}
		records = make([]*notification.Record, 0, len(rows))
		for _, row := range rows {
			r, err := row.record()
			if err != nil {
				return err
			}
			records = append(records, r)
		}
		return nil
	})
	return records, err
}

func (s inboxStore) Get(userID uint, id string) (record *notification.Record, err error) {
	err = s.run(func(ctx context.Context) error {
		row, err := mine(userID).WhereEq("id", id).First[inboxRow](ctx)
		if db.IsNotFound(err) {
			return notification.ErrPersistedNotificationNotFound
		}
		if err != nil {
			return err
		}
		record, err = row.record()
		return err
	})
	return record, err
}

func (s inboxStore) Count(userID uint) (n int64, err error) {
	err = s.run(func(ctx context.Context) error {
		count, err := mine(userID).Count(ctx)
		n = int64(count)
		return err
	})
	return n, err
}

func (s inboxStore) UnreadCount(userID uint) (n int64, err error) {
	err = s.run(func(ctx context.Context) error {
		count, err := mine(userID).WhereNull("read_at").Count(ctx)
		n = int64(count)
		return err
	})
	return n, err
}

func (s inboxStore) MarkRead(userID uint, id string, readAt time.Time) error {
	return s.run(func(ctx context.Context) error {
		n, err := mine(userID).WhereEq("id", id).Update(ctx, db.Values{"read_at": readAt.UTC()})
		return changed(n, err)
	})
}

func (s inboxStore) MarkAllRead(userID uint, readAt time.Time) error {
	return s.run(func(ctx context.Context) error {
		_, err := mine(userID).WhereNull("read_at").Update(ctx, db.Values{"read_at": readAt.UTC()})
		return err
	})
}

func (s inboxStore) Delete(userID uint, id string) error {
	return s.run(func(ctx context.Context) error {
		n, err := mine(userID).WhereEq("id", id).Delete(ctx)
		return changed(n, err)
	})
}

func (s inboxStore) DeleteAll(userID uint) error {
	return s.run(func(ctx context.Context) error {
		_, err := mine(userID).Delete(ctx)
		return err
	})
}

// changed is a one-row mutation's error: Iridium's not-found error when it
// changed no row.
func changed(n int64, err error) error {
	if err == nil && n == 0 {
		return notification.ErrPersistedNotificationNotFound
	}
	return err
}

// Message is what a Laravel notification sends to Iridium's panels, in its
// Messages.Channels: NotificationChannel keeps it in the recipient's inbox,
// shows it as a toast on the pages they have open, or both.
//
//	func (n PostsPublished) Messages(u *models.User) (notification.Messages, error) {
//		return notification.Messages{Channels: []any{iridiumlaravel.Message{
//			Title: "Your posts are live", Type: "success", Inbox: true, Toast: true,
//		}}}, nil
//	}
type Message struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// Type is info (the default), success, warning or danger.
	Type string `json:"type,omitempty"`
	// Inbox keeps the message in the recipient's inbox, which takes
	// Plugin.Notifications.
	Inbox bool `json:"inbox,omitempty"`
	// Toast shows the message on the pages the recipient has open: in
	// another process, such as a queue worker, through
	// Plugin.RelayDatabase.
	Toast bool `json:"toast,omitempty"`
}

// Validate is the check Laravel runs before it sends or queues a Message.
func (m Message) Validate() error {
	if m.Title == "" {
		return errors.New("iridium: a Message needs a Title")
	}
	if !m.Inbox && !m.Toast {
		return errors.New("iridium: a Message goes to the Inbox, as a Toast or both: set one")
	}
	switch notification.NotificationType(m.Type) {
	case "", notification.Info, notification.Success, notification.Warning, notification.Danger:
		return nil
	}
	return fmt.Errorf("iridium: a Message's Type is info, success, warning or danger, not %q", m.Type)
}

// NotificationChannel is the "iridium" notification channel, which
// Notifications registers. It delivers a Message to a notifiable whose
// AuthIdentifier is a user's ID in the panels, and skips any other.
func NotificationChannel() lnotification.Channel {
	return lnotification.NewChannel("iridium", inboxRoute, deliver)
}

func inboxRoute(notifiable auth.Authenticatable) uint {
	id, err := strconv.ParseUint(notifiable.AuthIdentifier(), 10, 0)
	if err != nil {
		return 0
	}
	return uint(id)
}

// deliver sends m to user userID's inbox, pages or both.
func deliver(ctx context.Context, userID uint, m Message) error {
	if err := m.Validate(); err != nil {
		return err
	}
	n := notification.New(m.Title).Type(notification.NotificationType(cmp.Or(m.Type, string(notification.Info))))
	if m.Description != "" {
		n.Description(m.Description)
	}
	to := recipient(userID)
	if m.Inbox {
		if err := n.PersistContext(ctx, to); err != nil {
			return fmt.Errorf("iridium: a Message to user %d's inbox: %w", userID, err)
		}
	}
	if m.Toast {
		n.SendTo(to)
	}
	return relayNow(ctx)
}

// recipient is a user of the panels known only by ID, which is all the
// inbox and toasts read: a toast shows in the app's locale and position.
type recipient uint

var errRecipientOnly = errors.New("iridium: a notification's recipient is no user to look up")

func (r recipient) GetID() uint                              { return uint(r) }
func (recipient) GetIdentifier() string                      { return "" }
func (recipient) GetPasswordHash() string                    { return "" }
func (recipient) GetByID(uint) (user.IUser, error)           { return nil, errRecipientOnly }
func (recipient) GetByIdentifier(string) (user.IUser, error) { return nil, errRecipientOnly }
