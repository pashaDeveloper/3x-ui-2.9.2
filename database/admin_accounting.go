package database

import (
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"gorm.io/gorm"
)

// Counters live on the owner, independently of client deletion and quota resets.
// SQLite triggers keep accounting in the same transaction as each client write.
func initAdminAccounting() error {
	return db.Transaction(func(tx *gorm.DB) error {
		var done int64
		if err := tx.Model(&model.HistoryOfSeeders{}).Where("seeder_name = ?", "AdminAccountingV1").Count(&done).Error; err != nil {
			return err
		}
		if done == 0 {
			statements := []string{
				`UPDATE client_traffics SET all_time = COALESCE(up, 0) + COALESCE(down, 0) WHERE COALESCE(all_time, 0) = 0`,
				`UPDATE users SET is_superuser = 1 WHERE id = (SELECT MIN(id) FROM users)`,
				`UPDATE inbounds SET user_id = (SELECT MIN(id) FROM users) WHERE user_id NOT IN (SELECT id FROM users) OR user_id IS NULL`,
				`UPDATE users SET period_clients = (SELECT COUNT(*) FROM client_traffics c JOIN inbounds i ON i.id = c.inbound_id WHERE i.user_id = users.id), period_bytes = (SELECT COALESCE(SUM(MAX(COALESCE(c.all_time, 0), COALESCE(c.up, 0) + COALESCE(c.down, 0))), 0) FROM client_traffics c JOIN inbounds i ON i.id = c.inbound_id WHERE i.user_id = users.id)`,
			}
			for _, statement := range statements {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			if err := tx.Model(&model.User{}).Where("period_started_at = 0").Update("period_started_at", time.Now().UnixMilli()).Error; err != nil {
				return err
			}
			if err := tx.Create(&model.HistoryOfSeeders{SeederName: "AdminAccountingV1"}).Error; err != nil {
				return err
			}
		}
		for _, statement := range []string{
			`DROP TRIGGER IF EXISTS admin_client_created`,
			`DROP TRIGGER IF EXISTS admin_client_usage`,
			`CREATE TRIGGER admin_client_created AFTER INSERT ON client_traffics BEGIN
				UPDATE users SET period_clients = COALESCE(period_clients, 0) + 1
				WHERE id = COALESCE(NULLIF(NEW.creator_admin_id, 0), (SELECT user_id FROM inbounds WHERE id = NEW.inbound_id));
			END`,
			`CREATE TRIGGER admin_client_usage AFTER UPDATE OF all_time ON client_traffics
				WHEN NEW.all_time > COALESCE(OLD.all_time, 0) BEGIN
				UPDATE client_traffics SET admin_period_bytes = COALESCE(OLD.admin_period_bytes, 0) + NEW.all_time - COALESCE(OLD.all_time, 0) WHERE id = NEW.id;
				UPDATE users SET period_bytes = COALESCE(period_bytes, 0) + NEW.all_time - COALESCE(OLD.all_time, 0)
				WHERE id = COALESCE(NULLIF(NEW.creator_admin_id, 0), (SELECT user_id FROM inbounds WHERE id = NEW.inbound_id));
			END`,
			`CREATE TRIGGER IF NOT EXISTS admin_client_deleted AFTER DELETE ON client_traffics
				WHEN OLD.admin_period_bytes > 0 BEGIN
				UPDATE users SET period_deleted_bytes = COALESCE(period_deleted_bytes, 0) + OLD.admin_period_bytes
				WHERE id = COALESCE(NULLIF(OLD.creator_admin_id, 0), (SELECT user_id FROM inbounds WHERE id = OLD.inbound_id));
			END`,
		} {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return initAdminPlanReport(tx)
	})
}
