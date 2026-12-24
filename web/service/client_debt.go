package service

import (
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"gorm.io/gorm"
)

var ErrClientDebtChanged = errors.New("client renewal or debt balance changed")

// RenewClient starts a fresh period, resets current usage and records a period owed.
func (s *InboundService) RenewClient(inboundID int, email string, expectedStart int64) error {
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		var traffic xray.ClientTraffic
		if err := tx.Where("inbound_id = ? AND email = ?", inboundID, email).First(&traffic).Error; err != nil {
			return err
		}
		var account model.SharedClient
		if traffic.SharedClientID != "" {
			if err := tx.First(&account, "id = ?", traffic.SharedClientID).Error; err != nil {
				return err
			}
			traffic.ValidityStart = max(account.CreatedAt, account.ValidityStart)
			traffic.ExpiryTime = account.ExpiryTime
		}
		if traffic.ValidityStart != expectedStart {
			return ErrClientDebtChanged
		}
		start := max(time.Now().UnixMilli(), traffic.ValidityStart+1)
		period := int64(30 * 86400000)
		if traffic.ValidityStart > 0 && traffic.ExpiryTime > traffic.ValidityStart {
			period = traffic.ExpiryTime - traffic.ValidityStart
		} else if traffic.ExpiryTime < 0 && traffic.ExpiryTime != math.MinInt64 {
			period = -traffic.ExpiryTime
		} else if traffic.SharedClientID != "" && traffic.ExpiryTime == 0 {
			period = 0
		}
		if period > math.MaxInt64-start {
			return errors.New("invalid renewal period")
		}
		expiry := start + period
		if period == 0 {
			expiry = 0
		}
		if traffic.SharedClientID != "" {
			result := tx.Model(&account).Where("validity_start = ?", account.ValidityStart).
				Updates(map[string]any{"validity_start": start, "expiry_time": expiry, "up": 0, "down": 0})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrClientDebtChanged
			}
			return renewSharedConnections(tx, traffic, start)
		}

		var inbound model.Inbound
		if err := tx.Select("id", "settings").First(&inbound, inboundID).Error; err != nil {
			return err
		}
		var settings map[string]json.RawMessage
		if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
			return err
		}
		var clients []map[string]json.RawMessage
		if err := json.Unmarshal(settings["clients"], &clients); err != nil {
			return err
		}
		for _, client := range clients {
			var clientEmail string
			if json.Unmarshal(client["email"], &clientEmail) != nil || clientEmail != email {
				continue
			}
			client["expiryTime"], _ = json.Marshal(expiry)
			client["updated_at"], _ = json.Marshal(start)
			settings["clients"], _ = json.Marshal(clients)
			updated, err := json.Marshal(settings)
			if err != nil {
				return err
			}
			updates := map[string]any{
				"validity_start": start,
				"expiry_time":    expiry,
				"up":             0,
				"down":           0,
				"enable":         true,
			}
			updates["debt_periods"] = gorm.Expr("debt_periods + 1")
			result := tx.Model(&traffic).Where("validity_start = ?", expectedStart).Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrClientDebtChanged
			}
			return tx.Model(&inbound).Update("settings", string(updated)).Error
		}
		return gorm.ErrRecordNotFound
	})
}

func (s *InboundService) SettleClientDebt(inboundID int, email string, owed, paid int) error {
	if paid <= 0 || paid > owed {
		return errors.New("invalid number of paid periods")
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		var traffic xray.ClientTraffic
		if err := tx.Where("inbound_id = ? AND email = ?", inboundID, email).First(&traffic).Error; err != nil {
			return err
		}
		if traffic.DebtPeriods != owed {
			return ErrClientDebtChanged
		}
		query := tx.Model(&xray.ClientTraffic{}).Where("debt_periods = ?", owed)
		if traffic.SharedClientID != "" {
			query = query.Where("shared_client_id = ?", traffic.SharedClientID)
		} else {
			query = query.Where("id = ?", traffic.Id)
		}
		result := query.Update("debt_periods", owed-paid)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrClientDebtChanged
		}
		return nil
	})
}

// Mirror the balance on linked rows, but trigger the renewal report only once.
func renewSharedConnections(tx *gorm.DB, traffic xray.ClientTraffic, start int64) error {
	if err := tx.Model(&xray.ClientTraffic{}).Where("shared_client_id = ? AND id <> ?", traffic.SharedClientID, traffic.Id).
		Updates(map[string]any{"up": 0, "down": 0, "enable": true, "debt_periods": gorm.Expr("debt_periods + 1")}).Error; err != nil {
		return err
	}
	return tx.Model(&traffic).Updates(map[string]any{
		"up": 0, "down": 0, "enable": true, "validity_start": start, "debt_periods": gorm.Expr("debt_periods + 1"),
	}).Error
}
