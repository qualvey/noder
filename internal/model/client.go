package model

import (
	"time"

	"github.com/uptrace/bun"
)

// ClientDevice tracks one physical client installation for the private
// Windows GUI (docs/client-api-v1.md). One device row owns at most one live
// refresh token (rotation on every refresh); kicking clears the token and
// flips Kicked so heartbeat/nodes return KICKED.
type ClientDevice struct {
	bun.BaseModel `bun:"table:client_devices"`

	ID               int64     `bun:"id,pk,autoincrement" json:"-"`
	DeviceUUID       string    `bun:"device_uuid,notnull,unique" json:"id"`
	UserID           int64     `bun:"user_id,notnull" json:"-"`
	User             *User     `bun:"rel:belongs-to,join:user_id=id" json:"-"`
	DeviceName       string    `bun:"device_name,notnull,default:''" json:"device_name"`
	Platform         string    `bun:"platform,notnull,default:'windows'" json:"platform"`
	IP               string    `bun:"ip,notnull,default:''" json:"ip"`
	AppVersion       string    `bun:"app_version,notnull,default:''" json:"-"`
	XrayVersion      string    `bun:"xray_version,notnull,default:''" json:"-"`
	RefreshHash      string    `bun:"refresh_hash,notnull,default:''" json:"-"`
	RefreshExpiresAt time.Time `bun:"refresh_expires_at,nullzero" json:"-"`
	Kicked           bool      `bun:"kicked,notnull,default:false" json:"-"`
	LastSeenAt       time.Time `bun:"last_seen_at,nullzero,notnull,default:current_timestamp" json:"-"`
	LastHeartbeatAt  time.Time `bun:"last_heartbeat_at,nullzero" json:"last_heartbeat_at,omitempty"`
	CreatedAt        time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"-"`
	UpdatedAt        time.Time `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"-"`
}
