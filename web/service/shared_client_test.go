package service

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func TestSharedClientQuotaAcrossProtocols(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "shared.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()
	var owner model.User
	if err := db.First(&owner).Error; err != nil {
		t.Fatal(err)
	}
	server, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wireGuardSettings, err := json.Marshal(map[string]any{
		"secretKey": base64.StdEncoding.EncodeToString(server.Bytes()), "peers": []WireGuardPeer{},
	})
	if err != nil {
		t.Fatal(err)
	}
	inbounds := []model.Inbound{
		{UserId: owner.Id, Enable: true, Protocol: model.VLESS, Port: 443, Tag: "proxy", Settings: `{"clients":[]}`},
		{UserId: owner.Id, Enable: true, Protocol: model.WireGuard, Port: 51820, Tag: "wg", Settings: string(wireGuardSettings)},
	}
	if err := db.Create(&inbounds).Error; err != nil {
		t.Fatal(err)
	}
	request := SharedClientRequest{Name: "test", VolumeGB: 30, Days: 20, InboundIDs: []int{inbounds[0].Id, inbounds[1].Id}}
	if _, err := createSharedClient(owner.Id, request, func() bool { return false }); err == nil {
		t.Fatal("account creation succeeded without WireGuard accounting support")
	}
	var count int64
	if err := db.Model(&model.SharedClient{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("failed creation left an account: count=%d err=%v", count, err)
	}
	links, err := createSharedClient(owner.Id, request, func() bool { return true })
	if err != nil || len(links) != 2 {
		t.Fatalf("create shared account: %v", err)
	}
	if links[0].SubID == "" || links[0].SubID != links[1].SubID {
		t.Fatal("proxy and WireGuard connections did not return the same subscription ID")
	}
	var stats []xray.ClientTraffic
	if err := db.Order("inbound_id").Find(&stats).Error; err != nil || len(stats) != 2 {
		t.Fatalf("load connections: %v", err)
	}
	inboundsService := InboundService{}
	if err, _ := inboundsService.AddTraffic(nil, []*xray.ClientTraffic{
		{Email: stats[0].Email, Up: 5 << 30},
		{Email: stats[1].Email, Down: 7 << 30},
	}); err != nil {
		t.Fatal(err)
	}
	var wireGuard model.Inbound
	if err := db.First(&wireGuard, inbounds[1].Id).Error; err != nil {
		t.Fatal(err)
	}
	var settings struct{ Peers []WireGuardPeer }
	if err := json.Unmarshal([]byte(wireGuard.Settings), &settings); err != nil || len(settings.Peers) != 1 {
		t.Fatalf("load WireGuard peer: %v", err)
	}
	info, found, err := WireGuardSubscription(settings.Peers[0].SubID, "example.test")
	if err != nil || !found || info.Account == nil || info.Account.Total-(info.Account.Up+info.Account.Down) != 18<<30 {
		t.Fatalf("WireGuard subscription did not report the shared balance: %v", err)
	}
	if err, restart := inboundsService.AddTraffic(nil, []*xray.ClientTraffic{{Email: stats[0].Email, Down: 18 << 30}}); err != nil || !restart {
		t.Fatalf("quota depletion did not request a restart: %v", err)
	}
	if err := db.Model(&xray.ClientTraffic{}).Where("enable = ?", true).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("quota depletion did not disable both connections: count=%d err=%v", count, err)
	}
}
