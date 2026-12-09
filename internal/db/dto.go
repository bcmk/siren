package db

import "github.com/bcmk/siren/v7/lib/cmdlib"

// Notification represents a notification.
type Notification struct {
	ID       int
	Endpoint string
	UserID   UserID

	// Nil if the streamer is unknown (e.g. denied subscription replies)
	StreamerID *int

	// Only populated when joined with streamers
	Nickname string

	Status   cmdlib.StatusKind
	TimeDiff *int
	ImageURL string
	// ProfileImageURL is the streamer's profile image, shown where ImageURL fails.
	ProfileImageURL string
	// MissingImage marks a notification that should show an image its site did not report.
	MissingImage bool
	Viewers      *int
	ShowKind     cmdlib.ShowKind
	Social       bool
	Sound        bool
	Priority     Priority
	Kind         PacketKind
	// Command is the command this notification answers, empty if none.
	// A deferred reply (an add result, an online-list image)
	// carries it across the queue,
	// so its send logs the command that asked for it.
	Command string
	// ReplySeq is the message's place in one answer, zero for the first.
	ReplySeq int
	// FieldsHint marks the last message of an answer that won the hint roll;
	// it carries the customization hint where the chat is one that can act on it.
	FieldsHint bool
	Subject    string

	// These travel one way: out of the database, never into it.
	// The fetch joins users, chats and streamers to fill them.
	SilentMessages  bool
	ChatID          int64
	ChatType        *string
	AffiliateParams map[string]string
	// Reports is the chat's count of queued alerts, this notification's own included.
	Reports int
	// HideImages marks a streamer whose images the owner turned off.
	HideImages bool
}

// UserID is a user's stable surrogate id (users.id), distinct from the mutable tg_chat_id.
// Typed so the compiler keeps the two from being swapped.
type UserID int64

// Priority represents a message priority
type Priority int

const (
	// PriorityHigh is for user-initiated replies and owner commands
	PriorityHigh Priority = 0

	// PriorityLow is for bulk notifications and background messages
	PriorityLow Priority = 1
)

// PacketKind represents a notification kind
type PacketKind int

const (
	// NotificationPacket represents a notification packet
	NotificationPacket PacketKind = 0

	// ReplyPacket represents a reply packet
	ReplyPacket PacketKind = 1

	// AdPacket represents an advertisement packet
	AdPacket PacketKind = 2

	// MessagePacket represents a message packet
	MessagePacket PacketKind = 3

	// MaintenancePacket represents a maintenance-window message.
	// Its send results skip all database bookkeeping,
	// so it can be sent while migrations run.
	MaintenancePacket PacketKind = 4
)

// ImageMode says how a message's image was sent, if it had one
type ImageMode int

const (
	// NoImage marks a message without an image, or one the bot never tried to send
	NoImage ImageMode = 0

	// ImageFileID marks a photo send by file id
	ImageFileID ImageMode = 1

	// ImageUpload marks a photo upload
	ImageUpload ImageMode = 2
)

// PerformanceLogKind represents a performance log entry kind
type PerformanceLogKind int

const (
	// PerformanceLogUpdateQuery represents a query for streamer status updates
	PerformanceLogUpdateQuery PerformanceLogKind = 0

	// PerformanceLogExistenceQuery represents an existence check query
	PerformanceLogExistenceQuery PerformanceLogKind = 3

	// PerformanceLogUpdateProcessing represents status update processing
	PerformanceLogUpdateProcessing PerformanceLogKind = 1

	// PerformanceLogImageDownload represents an image download
	PerformanceLogImageDownload PerformanceLogKind = 2

	// PerformanceLogCompaction represents a compactor run
	PerformanceLogCompaction PerformanceLogKind = 4
)

// User is a person, group or channel our bots serve
type User struct {
	ChatID    int64
	UserID    UserID
	Blacklist bool
	ChatType  *string

	// Timezone is the user's IANA zone name, nil for UTC.
	Timezone *string
}

// Chat is a user on one endpoint, with that bot's settings and block count
type Chat struct {
	UserID               UserID
	Endpoint             string
	MaxSubs              int
	ShowImages           bool
	OfflineNotifications bool
	ShowSubject          bool
	SilentMessages       bool
	AffiliateParams      map[string]string

	// MemberSubscriptions lets any group member add and remove streamers.
	MemberSubscriptions bool

	// Blocked is the consecutive blocked-send count.
	Blocked int

	// ReferralID is the id the chat's referral link carries.
	ReferralID *string
}

// Streamer represents a streamer
type Streamer struct {
	ID                       int
	Nickname                 string
	ConfirmedStatus          cmdlib.StatusKind
	UnconfirmedStatus        cmdlib.StatusKind
	UnconfirmedTimestamp     int
	PrevUnconfirmedStatus    cmdlib.StatusKind
	PrevUnconfirmedTimestamp int
}

// StatusChange represents a status change
type StatusChange struct {
	Nickname  string
	Status    cmdlib.StatusKind
	Timestamp int
}

// ConfirmedStatusChange represents a confirmed status change with previous status
type ConfirmedStatusChange struct {
	StreamerID int
	Nickname   string
	Status     cmdlib.StatusKind
	PrevStatus cmdlib.StatusKind
	Timestamp  int
}

// PendingSubscription represents an unconfirmed subscription
type PendingSubscription struct {
	UserID   UserID
	Nickname string
	Endpoint string
	// ChatID is joined from users, so the confirmation reply knows the chat kind it lands in.
	ChatID   int64
	Referral bool
	// Command is the command that asked for the subscription.
	// The confirmation reply lands much later,
	// so it is kept here to tag that reply with what it answers.
	Command string
	// ReplySeq is the confirmation's place in that command's answer.
	ReplySeq int
}
