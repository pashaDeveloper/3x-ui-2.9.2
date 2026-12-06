package service

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func TestAddInboundRestoresExportedClientTraffic(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	inbound := &model.Inbound{
		Protocol: model.VLESS,
		Port:     18443,
		Tag:      "inbound-18443",
		Settings: `{"clients":[
			{"id":"f55a5059-9023-4f66-8871-ff074e7fb539","email":"used","enable":true,"totalGB":1024},
			{"id":"4da0f1cc-ac31-4db4-b4b2-f146a693ebff","email":"new","enable":true,"totalGB":2048}
		]}`,
		ClientStats: []xray.ClientTraffic{
			{Id: 800, InboundId: 900, Email: "Used", Up: 256, Down: 768, AllTime: 4096,
				Total: 1024, ExpiryTime: 1900000000000, Reset: 30, LastOnline: 1700000000000, ValidityStart: 1898000000000, DebtPeriods: 3},
			{Id: 801, InboundId: 900, Email: "unmatched", Up: 500},
		},
	}
	service := &InboundService{}
	if _, _, err := service.ImportInbound(inbound); err != nil {
		t.Fatal(err)
	}

	var stats []xray.ClientTraffic
	if err := database.GetDB().Order("email").Find(&stats).Error; err != nil {
		t.Fatal(err)
	}
	if len(stats) != 2 {
		t.Fatalf("got %d traffic records, want 2", len(stats))
	}
	fresh, restored := stats[0], stats[1]
	if fresh.Email != "new" || fresh.InboundId != inbound.Id || fresh.Total != 2048 ||
		!fresh.Enable || fresh.Up != 0 || fresh.Down != 0 || fresh.DebtPeriods != 0 {
		t.Fatalf("unexpected default traffic: %+v", fresh)
	}
	if restored.Email != "used" || restored.Id == 800 || restored.InboundId != inbound.Id ||
		restored.Enable || restored.Up != 256 || restored.Down != 768 || restored.AllTime != 4096 ||
		restored.Total != 1024 || restored.ExpiryTime != 1900000000000 ||
		restored.Reset != 30 || restored.LastOnline != 1700000000000 || restored.ValidityStart != 1898000000000 || restored.DebtPeriods != 3 {
		t.Fatalf("unexpected restored traffic: %+v", restored)
	}
}

func TestClientValidityStartsAtRenewal(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()
	service := &InboundService{}
	oldExpiry := time.Now().Add(-time.Hour).UnixMilli()
	inbound := &model.Inbound{
		Protocol: model.VLESS, Port: 18443, Tag: "inbound-18443",
		Settings: `{"clients":[{"id":"f55a5059-9023-4f66-8871-ff074e7fb539","email":"auto","reset":30}]}`,
	}
	if err := db.Create(inbound).Error; err != nil {
		t.Fatal(err)
	}
	stats := []xray.ClientTraffic{
		{InboundId: inbound.Id, Email: "manual", Enable: true, ExpiryTime: oldExpiry},
		{InboundId: inbound.Id, Email: "auto", Enable: true, ExpiryTime: oldExpiry, Reset: 30},
	}
	if err := db.Create(&stats).Error; err != nil {
		t.Fatal(err)
	}

	before := time.Now().UnixMilli()
	manual := &model.Client{Email: "manual", Enable: true, ExpiryTime: oldExpiry + 30*86400000}
	if err := service.UpdateClientStat(db, manual.Email, manual); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&stats[0]).Error; err != nil {
		t.Fatal(err)
	}
	start := stats[0].ValidityStart
	if start < before || start > time.Now().UnixMilli() {
		t.Fatalf("manual renewal start = %d, want the time of the extension", start)
	}
	manual.TotalGB = 8192
	if err := service.UpdateClientStat(db, manual.Email, manual); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&stats[0]).Error; err != nil {
		t.Fatal(err)
	}
	if stats[0].ValidityStart != start {
		t.Fatalf("changing quota moved the period start from %d to %d", start, stats[0].ValidityStart)
	}

	if _, count, err := service.autoRenewClients(db); err != nil || count != 1 {
		t.Fatalf("automatic renewal count = %d, err = %v", count, err)
	}
	if err := db.First(&stats[1]).Error; err != nil {
		t.Fatal(err)
	}
	if stats[1].ValidityStart != oldExpiry || stats[1].ExpiryTime != oldExpiry+30*86400000 || stats[1].DebtPeriods != 1 {
		t.Fatalf("unexpected automatic period: %d to %d", stats[1].ValidityStart, stats[1].ExpiryTime)
	}
}
