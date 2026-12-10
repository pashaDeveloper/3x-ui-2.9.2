package xray

// ClientTraffic represents traffic statistics and limits for a specific client.
// It tracks upload/download usage, expiry times, and online status for inbound clients.
type ClientTraffic struct {
	CreatorAdminID   int    `json:"-" gorm:"default:0;index"`
	SharedClientID   string `json:"sharedClientId,omitempty" gorm:"index"`
	Id               int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	InboundId        int    `json:"inboundId" form:"inboundId"`
	Enable           bool   `json:"enable" form:"enable"`
	Email            string `json:"email" form:"email" gorm:"unique"`
	UUID             string `json:"uuid" form:"uuid" gorm:"-"`
	SubId            string `json:"subId" form:"subId" gorm:"-"`
	Up               int64  `json:"up" form:"up"`
	Down             int64  `json:"down" form:"down"`
	AllTime          int64  `json:"allTime" form:"allTime"`
	AllTimeUp        int64  `json:"allTimeUp" gorm:"default:0"`
	AllTimeDown      int64  `json:"allTimeDown" gorm:"default:0"`
	AdminPeriodBytes int64  `json:"-" gorm:"->;default:0"`
	ExpiryTime       int64  `json:"expiryTime" form:"expiryTime"`
	Total            int64  `json:"total" form:"total"`
	Reset            int    `json:"reset" form:"reset" gorm:"default:0"`
	LastOnline       int64  `json:"lastOnline" form:"lastOnline" gorm:"default:0"`
	ValidityStart    int64  `json:"validityStart,omitempty" gorm:"not null;default:0"`
	DebtPeriods      int    `json:"debtPeriods,omitempty" gorm:"not null;default:0"`
}
