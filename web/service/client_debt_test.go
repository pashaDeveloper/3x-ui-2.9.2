package service

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"gorm.io/gorm"
)

func TestRenewalAndDebtSettlement(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()
	service := &InboundService{}
	inbound := &model.Inbound{
		Protocol: model.VLESS, Port: 18443, Tag: "inbound-18443",
		Settings: `{"clients":[{"id":"f55a5059-9023-4f66-8871-ff074e7fb539","email":"client","enable":true,"totalGB":4096}]}`,
	}
	if _, _, err := service.AddInbound(inbound); err != nil {
		t.Fatal(err)
	}
	var stats xray.ClientTraffic
	if err := db.Where("inbound_id = ? AND email = ?", inbound.Id, "client").First(&stats).Error; err != nil {
		t.Fatal(err)
	}
	if stats.DebtPeriods != 1 {
		t.Fatalf("new client debt = %d, want 1", stats.DebtPeriods)
	}
	if err := db.Model(&stats).Updates(map[string]any{"up": 64, "down": 128, "all_time": 400}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return service.addClientTraffic(tx, []*xray.ClientTraffic{{Email: "client", Up: 3, Down: 4}})
	}); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UnixMilli()
	if err := service.RenewClient(inbound.Id, "client", 0); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&stats).Error; err != nil {
		t.Fatal(err)
	}
	if stats.DebtPeriods != 2 || stats.Up != 0 || stats.Down != 0 || stats.AllTime != 407 ||
		stats.AllTimeUp != 67 || stats.AllTimeDown != 132 || stats.LastOnline == 0 ||
		stats.ValidityStart < before || stats.ExpiryTime-stats.ValidityStart != 30*86400000 {
		t.Fatalf("unexpected first renewal: %+v", stats)
	}
	if err := service.RenewClient(inbound.Id, "client", 0); !errors.Is(err, ErrClientDebtChanged) {
		t.Fatalf("a repeated renewal should be rejected, got %v", err)
	}
	const priorPeriod = 45 * 86400000
	if err := db.Model(&stats).Update("expiry_time", stats.ValidityStart+priorPeriod).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.RenewClient(inbound.Id, "client", stats.ValidityStart); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&stats).Error; err != nil {
		t.Fatal(err)
	}
	if stats.DebtPeriods != 3 || stats.ExpiryTime-stats.ValidityStart != priorPeriod {
		t.Fatalf("unexpected renewal using the previous period: %+v", stats)
	}
	updated, err := service.GetInbound(inbound.Id)
	if err != nil {
		t.Fatal(err)
	}
	clients, err := service.GetClients(updated)
	if err != nil || len(clients) != 1 || clients[0].ExpiryTime != stats.ExpiryTime {
		t.Fatalf("client settings did not receive expiry %d: %+v, %v", stats.ExpiryTime, clients, err)
	}

	if err := db.Model(&stats).Update("debt_periods", 9).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.SettleClientDebt(inbound.Id, "client", 9, 5); err != nil {
		t.Fatal(err)
	}
	if err := service.SettleClientDebt(inbound.Id, "client", 9, 5); !errors.Is(err, ErrClientDebtChanged) {
		t.Fatalf("a repeated payment should be rejected, got %v", err)
	}
	if err := db.First(&stats).Error; err != nil || stats.DebtPeriods != 4 {
		t.Fatalf("debt after paying 5 out of 9 = %d, err = %v", stats.DebtPeriods, err)
	}
	if err := service.SettleClientDebt(inbound.Id, "client", 4, 4); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&stats).Error; err != nil || stats.DebtPeriods != 0 {
		t.Fatalf("debt after settling = %d, err = %v", stats.DebtPeriods, err)
	}
}
