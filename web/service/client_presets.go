package service

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"gorm.io/gorm"
)

const clientPresetsKey = "clientPresets"

// ClientPreset pairs a plan's traffic allowance with its validity period.
type ClientPreset struct {
	VolumeGB int64 `json:"volumeGB"`
	Days     int   `json:"days"`
	Default  bool  `json:"default,omitempty"`
}

var ErrClientPresetRequired = errors.New("Select a package configured by the super administrator")

func (s *SettingService) ResolveClientPreset(volumeGB int64, days int) (ClientPreset, error) {
	return resolveClientPreset(database.GetDB(), volumeGB, days)
}

func resolveClientPreset(db *gorm.DB, volumeGB int64, days int) (ClientPreset, error) {
	presets, err := getClientPresets(db)
	if err != nil {
		return ClientPreset{}, err
	}
	for _, preset := range presets {
		if preset.VolumeGB == volumeGB && preset.Days == days {
			return preset, nil
		}
	}
	return ClientPreset{}, ErrClientPresetRequired
}

func (s *SettingService) GetClientPresets() ([]ClientPreset, error) {
	return getClientPresets(database.GetDB())
}

func getClientPresets(db *gorm.DB) ([]ClientPreset, error) {
	var setting model.Setting
	err := db.Where("key = ?", clientPresetsKey).First(&setting).Error
	if database.IsNotFound(err) {
		return []ClientPreset{}, nil
	}
	if err != nil {
		return nil, err
	}
	presets := []ClientPreset{}
	err = json.Unmarshal([]byte(setting.Value), &presets)
	sortClientPresets(presets)
	return presets, err
}

func sortClientPresets(presets []ClientPreset) {
	slices.SortFunc(presets, func(a, b ClientPreset) int {
		if days := cmp.Compare(a.Days, b.Days); days != 0 {
			return days
		}
		return cmp.Compare(a.VolumeGB, b.VolumeGB)
	})
}

func (s *SettingService) SaveClientPresets(presets []ClientPreset) error {
	if presets == nil {
		return errors.New("A list of client presets is required")
	}
	seen := make(map[ClientPreset]bool, len(presets))
	hasDefault := false
	for i, preset := range presets {
		if preset.VolumeGB < 1 || preset.VolumeGB > 1048576 || preset.Days < 1 || preset.Days > 3650 {
			return fmt.Errorf("invalid volume or validity period in preset %d", i+1)
		}
		key := ClientPreset{VolumeGB: preset.VolumeGB, Days: preset.Days}
		if seen[key] {
			return fmt.Errorf("duplicate volume and validity period in preset %d", i+1)
		}
		seen[key] = true
		if preset.Default {
			if hasDefault {
				return errors.New("only one client preset can be the default")
			}
			hasDefault = true
		}
	}
	ordered := slices.Clone(presets)
	sortClientPresets(ordered)
	value, err := json.Marshal(ordered)
	if err != nil {
		return err
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		update := tx.Model(&model.Setting{}).Where("key = ?", clientPresetsKey).Update("value", string(value))
		if update.Error != nil || update.RowsAffected > 0 {
			return update.Error
		}
		return tx.Create(&model.Setting{Key: clientPresetsKey, Value: string(value)}).Error
	})
}
