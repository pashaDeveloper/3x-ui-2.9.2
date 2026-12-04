package database

import (
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func TestAdminAccountingSurvivesResetDeletionAndRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "panel.db")
	if err := InitDB(file); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CloseDB() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var root model.User
	check(db.First(&root).Error)
	if !root.IsSuperuser {
		t.Fatal("existing first administrator must be superuser")
	}
	owner := model.User{Username: "reseller", Password: "hash"}
	other := model.User{Username: "other", Password: "hash"}
	check(db.Create(&owner).Error)
	check(db.Create(&other).Error)
	inbound := model.Inbound{UserId: owner.Id, Tag: "test"}
	check(db.Create(&inbound).Error)
	client := xray.ClientTraffic{InboundId: inbound.Id, Email: "test@example", Total: 10000}
	check(db.Create(&client).Error)
	check(db.Model(&client).Updates(map[string]any{"all_time": 300, "up": 100, "down": 200}).Error)
	assertCounters := func(count, bytes int64) {
		t.Helper()
		check(db.First(&owner, owner.Id).Error)
		if owner.PeriodClients != count || owner.PeriodBytes != bytes {
			t.Fatalf("got count=%d bytes=%d, want %d %d", owner.PeriodClients, owner.PeriodBytes, count, bytes)
		}
		check(db.First(&other, other.Id).Error)
		if other.PeriodClients != 0 || other.PeriodBytes != 0 {
			t.Fatal("usage leaked to another owner")
		}
	}
	assertCounters(1, 300)
	// Resetting a client's quota must not erase the administrator's bill.
	check(db.Model(&client).Updates(map[string]any{"up": 0, "down": 0}).Error)
	assertCounters(1, 300)
	check(db.Model(&owner).Updates(map[string]any{"period_clients": 0, "period_bytes": 0}).Error)
	assertCounters(0, 0)
	check(db.First(&client, client.Id).Error)
	if client.Total != 10000 || client.AllTime != 300 {
		t.Fatal("period reset changed client quota/history")
	}
	check(CloseDB())
	check(InitDB(file))
	assertCounters(0, 0)
	check(db.Model(&client).Update("all_time", 350).Error)
	assertCounters(0, 50)
	check(db.Delete(&client).Error)
	assertCounters(0, 50)
	client.Id = 0
	client.Email = "new@example"
	client.AllTime = 0
	check(db.Create(&client).Error)
	assertCounters(1, 50)
	// An aborted transaction must not leave a charge or a client count behind.
	tx := db.Begin()
	check(tx.Create(&xray.ClientTraffic{InboundId: inbound.Id, Email: "rollback@example"}).Error)
	check(tx.Model(&client).Update("all_time", 999).Error)
	check(tx.Rollback().Error)
	assertCounters(1, 50)
}

func TestAdminAccountingMigratesExistingPanelOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "legacy.db")
	if err := InitDB(file); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CloseDB() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Simulate an older panel, before owner accounting was installed.
	check(db.Exec("DROP TRIGGER admin_client_created").Error)
	check(db.Exec("DROP TRIGGER admin_client_usage").Error)
	check(db.Where("seeder_name = ?", "AdminAccountingV1").Delete(&model.HistoryOfSeeders{}).Error)
	var root model.User
	check(db.First(&root).Error)
	check(db.Model(&root).Update("is_superuser", false).Error)
	inbound := model.Inbound{UserId: 999, Tag: "legacy"}
	check(db.Create(&inbound).Error)
	check(db.Create(&xray.ClientTraffic{InboundId: inbound.Id, Email: "legacy", Up: 100, Down: 200}).Error)
	check(initAdminAccounting())
	check(db.First(&root, root.Id).Error)
	check(db.First(&inbound, inbound.Id).Error)
	if !root.IsSuperuser || inbound.UserId != root.Id || root.PeriodClients != 1 || root.PeriodBytes != 300 {
		t.Fatal("legacy ownership/accounting not migrated correctly")
	}
	// The existing startup repair must not charge legacy traffic twice.
	check(db.Exec("UPDATE client_traffics SET all_time = up + down WHERE COALESCE(all_time, 0) = 0").Error)
	check(initAdminAccounting())
	check(db.First(&root, root.Id).Error)
	if root.PeriodBytes != 300 || root.PeriodClients != 1 {
		t.Fatal("legacy accounting charged twice")
	}
}
