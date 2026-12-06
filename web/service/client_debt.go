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
		if err := tx.Where("inbound_id = ? AND email = ? AND COALESCE(shared_client_id, '') = ''", inboundID, email).First(&traffic).Error; err != nil {
			return err
		}
		if traffic.ValidityStart != expectedStart {
			return ErrClientDebtChanged
		}
		start := max(time.Now().UnixMilli(), traffic.ValidityStart+1)
		period := int64(30 * 86400000)
		if traffic.ValidityStart > 0 && traffic.ExpiryTime > traffic.ValidityStart {
			period = traffic.ExpiryTime - traffic.ValidityStart
		}
		if period > math.MaxInt64-start {
			return errors.New("invalid renewal period")
		}
		expiry := start + period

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
			result := tx.Model(&traffic).Where("validity_start = ?", expectedStart).Updates(map[string]any{
				"validity_start": start,
				"expiry_time":    expiry,
				"up":             0,
				"down":           0,
				"enable":         true,
				"debt_periods":   gorm.Expr("debt_periods + 1"),
			})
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
	result := database.GetDB().Model(&xray.ClientTraffic{}).
		Where("inbound_id = ? AND email = ? AND debt_periods = ? AND COALESCE(shared_client_id, '') = ''", inboundID, email, owed).
		Update("debt_periods", owed-paid)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrClientDebtChanged
	}
	return nil
}
