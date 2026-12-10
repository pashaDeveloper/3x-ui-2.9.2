package database

import (
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"gorm.io/gorm"
)

func initAdminPlanReport(tx *gorm.DB) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS admin_plan_report (
			admin_id INTEGER NOT NULL, period_started_at INTEGER NOT NULL,
			bytes INTEGER NOT NULL, days INTEGER NOT NULL,
			new_clients INTEGER NOT NULL DEFAULT 0, renewed INTEGER NOT NULL DEFAULT 0,
			deleted INTEGER NOT NULL DEFAULT 0, deleted_usage INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (admin_id, period_started_at, bytes, days)
		)`,
		`CREATE VIEW IF NOT EXISTS admin_client_plans AS
			SELECT c.id, COALESCE(NULLIF(c.creator_admin_id, 0), i.user_id) AS admin_id,
				COALESCE(sc.total, c.total, 0) AS bytes,
				CASE
					WHEN sc.created_at > 0 AND sc.expiry_time > MAX(sc.created_at, COALESCE(sc.validity_start, 0))
						THEN (sc.expiry_time - MAX(sc.created_at, COALESCE(sc.validity_start, 0)) + 86399999) / 86400000
					WHEN c.validity_start > 0 AND c.expiry_time > c.validity_start
						THEN MAX(1, (c.expiry_time - c.validity_start + 43200000) / 86400000)
					WHEN c.expiry_time < 0 THEN (-c.expiry_time + 86399999) / 86400000
					WHEN c.expiry_time > 0 AND json_valid(i.settings) THEN COALESCE((
						SELECT MAX(1, CAST(ROUND((c.expiry_time - json_extract(peer.value, '$.created_at')) / 86400000.0) AS INTEGER))
						FROM json_each(i.settings, '$.clients') peer
						WHERE peer.type = 'object' AND json_extract(peer.value, '$.email') = c.email
							AND json_extract(peer.value, '$.created_at') BETWEEN 1 AND c.expiry_time - 1
						LIMIT 1
					), 0)
					ELSE 0
				END AS days
			FROM client_traffics c JOIN inbounds i ON i.id = c.inbound_id
			LEFT JOIN shared_clients sc ON sc.id = c.shared_client_id`,
		`CREATE TRIGGER IF NOT EXISTS admin_plan_created AFTER INSERT ON client_traffics BEGIN
			INSERT INTO admin_plan_report (admin_id, period_started_at, bytes, days, new_clients)
			SELECT p.admin_id, u.period_started_at, p.bytes, p.days, 1
			FROM admin_client_plans p JOIN users u ON u.id = p.admin_id WHERE p.id = NEW.id
			ON CONFLICT (admin_id, period_started_at, bytes, days)
			DO UPDATE SET new_clients = new_clients + 1;
		END`,
		`CREATE TRIGGER IF NOT EXISTS admin_plan_renewed AFTER UPDATE OF debt_periods ON client_traffics
			WHEN NEW.debt_periods > OLD.debt_periods AND NEW.validity_start > OLD.validity_start BEGIN
			INSERT INTO admin_plan_report (admin_id, period_started_at, bytes, days, renewed)
			SELECT p.admin_id, u.period_started_at, p.bytes, p.days, 1
			FROM admin_client_plans p JOIN users u ON u.id = p.admin_id WHERE p.id = NEW.id
			ON CONFLICT (admin_id, period_started_at, bytes, days)
			DO UPDATE SET renewed = renewed + 1;
		END`,
		`CREATE TRIGGER IF NOT EXISTS admin_plan_deleted BEFORE DELETE ON client_traffics BEGIN
			INSERT INTO admin_plan_report (admin_id, period_started_at, bytes, days, deleted, deleted_usage)
			SELECT p.admin_id, u.period_started_at, p.bytes, p.days, 1,
				MAX(COALESCE(OLD.all_time, 0), COALESCE(OLD.up, 0) + COALESCE(OLD.down, 0))
			FROM admin_client_plans p JOIN users u ON u.id = p.admin_id WHERE p.id = OLD.id
			ON CONFLICT (admin_id, period_started_at, bytes, days)
			DO UPDATE SET deleted = deleted + 1, deleted_usage = deleted_usage + excluded.deleted_usage;
		END`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			return err
		}
	}
	const migration = "AdminPlanReportV1"
	var done int64
	if err := tx.Model(&model.HistoryOfSeeders{}).Where("seeder_name = ?", migration).Count(&done).Error; err != nil || done != 0 {
		return err
	}
	// Older rows retain creation timestamps, but deleted rows and individual renewals cannot be rebuilt.
	if err := tx.Exec(`
		INSERT INTO admin_plan_report (admin_id, period_started_at, bytes, days, new_clients)
		SELECT p.admin_id, u.period_started_at, p.bytes, p.days, COUNT(*)
		FROM admin_client_plans p
		JOIN users u ON u.id = p.admin_id
		JOIN client_traffics c ON c.id = p.id
		JOIN inbounds i ON i.id = c.inbound_id
		LEFT JOIN shared_clients sc ON sc.id = c.shared_client_id
		WHERE COALESCE(sc.created_at, (
			SELECT CAST(json_extract(peer.value, '$.created_at') AS INTEGER)
			FROM json_each(CASE WHEN json_valid(i.settings) THEN i.settings ELSE '{}' END, '$.clients') peer
			WHERE peer.type = 'object' AND json_extract(peer.value, '$.email') = c.email
			LIMIT 1
		), 0) >= MAX(1, u.period_started_at)
		GROUP BY p.admin_id, u.period_started_at, p.bytes, p.days
		ON CONFLICT (admin_id, period_started_at, bytes, days) DO NOTHING`).Error; err != nil {
		return err
	}
	return tx.Create(&model.HistoryOfSeeders{SeederName: migration}).Error
}
