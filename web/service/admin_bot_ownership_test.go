package service

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func TestAdminBotAssignedInboundShowsOnlyOwnClients(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()
	var owner model.User
	if err := db.First(&owner).Error; err != nil {
		t.Fatal(err)
	}
	inbound := model.Inbound{
		UserId: owner.Id, Tag: "shared", Protocol: model.VLESS,
		Settings: `{"clients":[{"email":"owner@example"},{"email":"reseller@example"}]}`,
	}
	if err := db.Create(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	admin := model.User{Username: "reseller", AllowedInboundIDs: []int{inbound.Id}}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&[]xray.ClientTraffic{
		{InboundId: inbound.Id, Email: "owner@example", Enable: true},
		{InboundId: inbound.Id, Email: "reseller@example", CreatorAdminID: admin.Id, Enable: true},
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{fmt.Sprintf("/clients %d", inbound.Id), "example"} {
		reply := adminBotCommand(admin, command)
		if !strings.Contains(reply, "reseller@example") || strings.Contains(reply, "owner@example") {
			t.Fatalf("%q returned clients outside the admin scope: %q", command, reply)
		}
	}
	var mainBotEmails []string
	if err := panelBotClients(123).Where("client_traffics.inbound_id = ?", inbound.Id).
		Pluck("client_traffics.email", &mainBotEmails).Error; err != nil {
		t.Fatal(err)
	}
	if len(mainBotEmails) != 1 || mainBotEmails[0] != "owner@example" {
		t.Fatalf("main bot returned clients outside its ownership: %v", mainBotEmails)
	}
	for _, command := range []string{"/status owner@example", "/disable owner@example", "/enable owner@example"} {
		if reply := adminBotCommand(admin, command); reply != "Client unavailable." {
			t.Fatalf("%q unexpectedly returned %q", command, reply)
		}
	}
	if err := (&SettingService{}).SaveClientPresets([]ClientPreset{{VolumeGB: 30, Days: 30}}); err != nil {
		t.Fatal(err)
	}
	admin.ClientPolicy = "defaults"
	if reply := adminBotCommand(admin, "/plans"); !strings.Contains(reply, "30 GB · 30") {
		t.Fatal("package-only admin could not list the configured package")
	}
	if reply := adminBotCommand(admin, fmt.Sprintf("/add_client %d invalid 30 14", inbound.Id)); !strings.Contains(reply, "/plans") {
		t.Fatal("bot did not reject an unconfigured package")
	}
}

func TestAdminReportUsesSharedAccountQuota(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()
	var owner model.User
	if err := db.First(&owner).Error; err != nil {
		t.Fatal(err)
	}
	account := model.SharedClient{ID: "report-account", OwnerID: owner.Id, Total: 10 << 30}
	if err := db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	inbound := &model.Inbound{UserId: owner.Id}
	inbound.ClientStats = []xray.ClientTraffic{
		{Email: "shared@example", Enable: true, SharedClientID: account.ID},
		{Email: "standard@example", Enable: true, Total: 10 << 30},
		{Email: "unlimited@example", Enable: true, CreatorAdminID: owner.Id + 1},
	}
	inbounds := []*model.Inbound{inbound}
	if err := applySharedClientUsage(db, inbounds); err != nil {
		t.Fatal(err)
	}
	stats, quotas := groupAdminClientStats(inbounds, nil, 1)
	report := formatAdminClientReport(owner, stats[owner.Id], quotas[owner.Id])
	if !strings.Contains(report, "10.00GB | 2 | 2 | 0") || strings.Contains(report, "نامحدود") {
		t.Fatalf("unexpected owner report: %q", report)
	}
}
