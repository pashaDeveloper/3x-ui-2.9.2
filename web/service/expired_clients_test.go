package service

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func TestDeleteExpiredClientsWaitsTwentyDays(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(database.InitDB(filepath.Join(t.TempDir(), "panel.db")))
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()
	now := time.Now()
	old := now.Add(-20*24*time.Hour - time.Second).UnixMilli()
	recent := now.Add(-20*24*time.Hour + time.Hour).UnixMilli()
	inbound := model.Inbound{
		Protocol: model.VLESS, Tag: "cleanup",
		Settings: `{"clients":[{"email":"old"},{"email":"recent"},{"email":"quota"},{"email":"shared"}]}`,
	}
	check(db.Create(&inbound).Error)
	check(db.Create(&model.SharedClient{ID: "shared-account", ExpiryTime: old}).Error)
	check(db.Create(&[]xray.ClientTraffic{
		{InboundId: inbound.Id, Email: "old", ExpiryTime: old, Reset: 1},
		{InboundId: inbound.Id, Email: "recent", ExpiryTime: recent, Total: 1, Up: 1},
		{InboundId: inbound.Id, Email: "quota", Total: 1, Up: 1},
		{InboundId: inbound.Id, Email: "shared", SharedClientID: "shared-account"},
	}).Error)
	changed, err := (&InboundService{}).DelDepletedClients(inbound.Id)
	check(err)
	if !changed {
		t.Fatal("expected expired clients to be removed")
	}
	check(db.First(&inbound, inbound.Id).Error)
	var emails []string
	check(db.Model(&xray.ClientTraffic{}).Where("inbound_id = ?", inbound.Id).Order("email").Pluck("email", &emails).Error)
	if strings.Join(emails, ",") != "quota,recent" || strings.Contains(inbound.Settings, `"old"`) ||
		strings.Contains(inbound.Settings, `"shared"`) || !strings.Contains(inbound.Settings, `"recent"`) ||
		!strings.Contains(inbound.Settings, `"quota"`) {
		t.Fatalf("unexpected remaining clients: %v, %s", emails, inbound.Settings)
	}
}
