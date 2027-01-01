package iridiumlaravel

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	lnotification "go.laravel.com/notification"
	"go.laravel.com/schema"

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
// Iridium code persists with Notification.Persist and the request's
// context, or in a job a context carrying the app (Plugin.App().Context).
func (p *Plugin) Notifications() *Plugin {
	p.inbox = true
	return p
}

var notificationsMigration = db.Migration{Name: "2026_12_10_000001_create_iridium_notifications_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, NotificationsTable, func(table *schema.Blueprint) {
		table.String("id").Length(36).Primary()
		table.String("user_id").Length(191)
		table.String("title")
		table.Text("description")
		table.String("type").Length(32)
		table.Text("actions")
		table.Timestamp("created_at")
		table.Timestamp("read_at").Nullable().Index()
		table.Index("user_id", "created_at")
	})
}}

// notificationsTitleMigration makes room for a title of any length, which
// Postgres and MySQL held to 255 characters.
var notificationsTitleMigration = db.Migration{Name: "2026_12_16_000000_widen_title_in_iridium_notifications_table", Run: func(ctx context.Context) error {
	return schema.Alter(ctx, NotificationsTable, func(table *schema.Blueprint) {
		table.Text("title").Change()
	})
}}

// inboxCentre is the centre Notifications installs: Iridium's, on the
// plugin's store.
func inboxCentre() notification.PersistedCentre {
	return notification.NewPersistedCentre[*notification.Record](inboxStore{}, func() *notification.Record { return &notification.Record{} })
}

// inboxStore keeps the inbox in NotificationsTable, through the database
// of the context Iridium passes: the request's, or the job's.
type inboxStore struct{}

var _ notification.PersistedStore[*notification.Record] = inboxStore{}

// run runs fn in ctx, turning Laravel's panics (a context with no
// database) into errors.
func run(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if ctx == nil {
		return errors.New("iridium: notification inbox: no context")
	}
	if err := ctx.Err(); err != nil {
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
	return fn(ctx)
}

func mine(userID string) *db.Query {
	return db.Table(NotificationsTable).WhereEq("user_id", userID)
}

func (s inboxStore) Create(ctx context.Context, record *notification.Record) error {
	return s.CreateMany(ctx, []*notification.Record{record})
}

func (inboxStore) CreateMany(ctx context.Context, records []*notification.Record) error {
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
			"id": r.ID, "user_id": r.UserID, "title": r.Title, "description": r.Description,
			"type": r.Type, "actions": string(actions), "created_at": r.CreatedAt.UTC(), "read_at": readAt,
		})
	}
	return run(ctx, func(ctx context.Context) error { return db.Table(NotificationsTable).Insert(ctx, rows...) })
}

// inboxRow is a row of NotificationsTable.
type inboxRow struct {
	ID          string     `json:"id"`
	UserID      string     `json:"user_id"`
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
		ID: r.ID, UserID: r.UserID, Title: r.Title, Description: r.Description, Type: r.Type,
		CreatedAt: r.CreatedAt, ReadAt: r.ReadAt, Actions: actions,
	}, nil
}

func (inboxStore) List(ctx context.Context, userID string, limit int) (records []*notification.Record, err error) {
	err = run(ctx, func(ctx context.Context) error {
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

func (inboxStore) Get(ctx context.Context, userID string, id string) (record *notification.Record, err error) {
	err = run(ctx, func(ctx context.Context) error {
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

func (inboxStore) Count(ctx context.Context, userID string) (n int64, err error) {
	err = run(ctx, func(ctx context.Context) error {
		count, err := mine(userID).Count(ctx)
		n = int64(count)
		return err
	})
	return n, err
}

func (inboxStore) UnreadCount(ctx context.Context, userID string) (n int64, err error) {
	err = run(ctx, func(ctx context.Context) error {
		count, err := mine(userID).WhereNull("read_at").Count(ctx)
		n = int64(count)
		return err
	})
	return n, err
}

func (inboxStore) MarkRead(ctx context.Context, userID string, id string, readAt time.Time) error {
	return run(ctx, func(ctx context.Context) error {
		n, err := mine(userID).WhereEq("id", id).Update(ctx, db.Values{"read_at": readAt.UTC()})
		return changed(n, err)
	})
}

func (inboxStore) MarkAllRead(ctx context.Context, userID string, readAt time.Time) error {
	return run(ctx, func(ctx context.Context) error {
		_, err := mine(userID).WhereNull("read_at").Update(ctx, db.Values{"read_at": readAt.UTC()})
		return err
	})
}

func (inboxStore) Delete(ctx context.Context, userID string, id string) error {
	return run(ctx, func(ctx context.Context) error {
		n, err := mine(userID).WhereEq("id", id).Delete(ctx)
		return changed(n, err)
	})
}

func (inboxStore) DeleteAll(ctx context.Context, userID string) error {
	return run(ctx, func(ctx context.Context) error {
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
//	func (n PostsPublished) Messages(ctx context.Context, u *models.User) (notification.Messages, error) {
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
// Notifications registers. It delivers a Message to the user of the panels
// whose ID is the notifiable's AuthIdentifier.
func NotificationChannel() lnotification.Channel {
	return lnotification.NewChannel("iridium", inboxRoute, deliver)
}

func inboxRoute(notifiable auth.Authenticatable) string {
	return notifiable.AuthIdentifier()
}

// deliver sends m to user userID's inbox, pages or both, through the
// process's app.
func deliver(ctx context.Context, userID string, m Message) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if userID == "" {
		return nil
	}
	ctx = appContext(ctx)
	n := notification.New(m.Title).Type(notification.NotificationType(cmp.Or(m.Type, string(notification.Info))))
	if m.Description != "" {
		n.Description(m.Description)
	}
	to := recipient(userID)
	if m.Inbox {
		if err := n.Persist(ctx, to); err != nil {
			return fmt.Errorf("iridium: a Message to user %s's inbox: %w", userID, err)
		}
	}
	if m.Toast {
		n.SendTo(ctx, to)
	}
	return relayNow(ctx)
}

// recipient is a user of the panels known only by ID, which is all the
// inbox and toasts read: a toast shows in the app's locale and position.
type recipient string

func (r recipient) GetID() string { return string(r) }
