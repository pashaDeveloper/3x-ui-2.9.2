package service

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"gorm.io/gorm"
)

// DeleteAdmin revokes an account and transfers its inbounds to the acting superuser.
func DeleteAdmin(id, successorID int, purge bool) error {
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		var admin model.User
		if err := tx.First(&admin, id).Error; err != nil {
			return err
		}
		if admin.IsSuperuser {
			return errors.New("The super administrator cannot be deleted")
		}
		if purge {
			if err := deleteAdminClients(tx, id); err != nil {
				return err
			}
		}
		if err := tx.Model(&model.Inbound{}).Where("user_id = ?", id).Update("user_id", successorID).Error; err != nil {
			return err
		}
		if purge {
			return tx.Unscoped().Delete(&admin).Error
		}
		// Preserve the historical counters and remove authentication material.
		if err := tx.Model(&admin).Updates(map[string]any{
			"password": "", "admin_bot_token": "", "admin_telegram_id": 0,
		}).Error; err != nil {
			return err
		}
		return tx.Delete(&admin).Error
	})
}

func deleteAdminClients(tx *gorm.DB, adminID int) error {
	var inbounds []model.Inbound
	createdInbounds := tx.Model(&xray.ClientTraffic{}).Select("inbound_id").Where("creator_admin_id = ?", adminID)
	if err := tx.Where("user_id = ? OR id IN (?)", adminID, createdInbounds).Find(&inbounds).Error; err != nil {
		return err
	}
	for _, inbound := range inbounds {
		if err := deleteAdminInboundClients(tx, inbound, adminID); err != nil {
			return err
		}
	}
	return nil
}

func deleteAdminInboundClients(tx *gorm.DB, inbound model.Inbound, adminID int) error {
	var traffic []xray.ClientTraffic
	if err := tx.Where("inbound_id = ?", inbound.Id).Find(&traffic).Error; err != nil {
		return err
	}
	deleteEmail := make(map[string]bool, len(traffic))
	for _, client := range traffic {
		deleteEmail[client.Email] = client.CreatorAdminID == adminID ||
			(client.CreatorAdminID == 0 && inbound.UserId == adminID)
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return fmt.Errorf("invalid settings for inbound %d: %w", inbound.Id, err)
	}
	fields := map[string]any{}
	if raw, ok := settings["clients"]; ok {
		var clients []json.RawMessage
		if err := json.Unmarshal(raw, &clients); err != nil {
			return err
		}
		remaining := make([]json.RawMessage, 0, len(clients))
		for _, rawClient := range clients {
			var client struct{ Email string }
			if err := json.Unmarshal(rawClient, &client); err != nil {
				return err
			}
			remove, known := deleteEmail[client.Email]
			if remove || (!known && inbound.UserId == adminID) {
				deleteEmail[client.Email] = true
				continue
			}
			remaining = append(remaining, rawClient)
		}
		settings["clients"], _ = json.Marshal(remaining)
		data, err := json.Marshal(settings)
		if err != nil {
			return err
		}
		fields["settings"] = string(data)
	} else if inbound.UserId == adminID {
		// Single-user inbounds may carry credentials directly in their settings.
		fields["enable"] = false
	}
	var emails []string
	for email, remove := range deleteEmail {
		if remove && email != "" {
			emails = append(emails, email)
		}
	}
	if len(emails) > 0 {
		if err := tx.Where("inbound_id = ? AND email IN ?", inbound.Id, emails).Delete(&xray.ClientTraffic{}).Error; err != nil {
			return err
		}
		if err := tx.Where("client_email IN ?", emails).Delete(&model.InboundClientIps{}).Error; err != nil {
			return err
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return tx.Model(&inbound).Updates(fields).Error
}
