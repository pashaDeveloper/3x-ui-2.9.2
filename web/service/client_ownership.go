package service

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func (s *InboundService) GetInboundForAdmin(id int, admin model.User) (*model.Inbound, error) {
	var inbound model.Inbound
	if err := database.GetDB().Preload("ClientStats").First(&inbound, id).Error; err != nil {
		return nil, err
	}
	if !admin.CanAccessInbound(inbound) {
		return nil, errors.New("inbound unavailable")
	}
	if admin.IsSuperuser {
		return &inbound, nil
	}
	if err := applySharedClientUsage(database.GetDB(), []*model.Inbound{&inbound}); err != nil {
		return nil, err
	}
	_, err := FilterInboundClients(&inbound, admin)
	return &inbound, err
}

// FilterInboundClients scopes an inbound snapshot and reports whether it contained
// any other admin's clients. Use a snapshot from the database, never request data.
func FilterInboundClients(inbound *model.Inbound, admin model.User) (bool, error) {
	if admin.IsSuperuser {
		return false, nil
	}
	allowed := make(map[string]bool, len(inbound.ClientStats))
	stats := make([]xray.ClientTraffic, 0, len(inbound.ClientStats))
	hidden := false
	for _, stat := range inbound.ClientStats {
		owns := admin.CanManageClient(*inbound, stat)
		allowed[strings.ToLower(stat.Email)] = owns
		if owns {
			stats = append(stats, stat)
		} else {
			hidden = true
		}
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return false, err
	}
	if raw, ok := settings["clients"]; ok {
		var clients []json.RawMessage
		if err := json.Unmarshal(raw, &clients); err != nil {
			return false, err
		}
		visible := make([]json.RawMessage, 0, len(clients))
		for _, rawClient := range clients {
			var client struct{ Email string }
			if err := json.Unmarshal(rawClient, &client); err != nil {
				return false, err
			}
			owns, exists := allowed[strings.ToLower(client.Email)]
			if owns || (!exists && inbound.UserId == admin.Id) {
				visible = append(visible, rawClient)
			} else {
				hidden = true
			}
		}
		settings["clients"], _ = json.Marshal(visible)
	}
	if raw, ok := settings["peers"]; ok && inbound.Protocol == model.WireGuard {
		var peers []WireGuardPeer
		if err := json.Unmarshal(raw, &peers); err != nil {
			return false, err
		}
		visible, err := visibleWireGuardPeers(*inbound, admin, peers)
		if err != nil {
			return false, err
		}
		hidden = hidden || len(visible) != len(peers)
		settings["peers"], _ = json.Marshal(visible)
	}
	// Preserve the exact settings string on unscoped owned inbounds. WireGuard
	// edits use that string for their optimistic concurrency check.
	if hidden {
		encoded, err := json.Marshal(settings)
		if err != nil {
			return false, err
		}
		inbound.Settings = string(encoded)
	}
	if hidden || inbound.UserId != admin.Id {
		inbound.Up, inbound.Down, inbound.AllTime = 0, 0, 0
		for _, stat := range stats {
			inbound.Up += stat.Up
			inbound.Down += stat.Down
			inbound.AllTime += stat.AllTime
		}
		inbound.Total = 0
	}
	inbound.ClientStats = stats
	return hidden, nil
}

// SetClientVisibility keeps the complete settings available for port edits.
func SetClientVisibility(inbound *model.Inbound, admin model.User) error {
	visible := map[string]bool{"default": inbound.UserId == admin.Id}
	for _, stat := range inbound.ClientStats {
		visible["email:"+strings.ToLower(stat.Email)] = inbound.ClientOwnerID(stat) == admin.Id
	}
	if inbound.Protocol == model.WireGuard {
		var settings struct{ Peers []WireGuardPeer }
		if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
			return err
		}
		peers, err := visibleWireGuardPeers(*inbound, admin, settings.Peers)
		if err != nil {
			return err
		}
		for _, peer := range peers {
			visible["peer:"+peer.PublicKey] = true
		}
	}
	inbound.ClientVisibility = visible
	return nil
}

func visibleWireGuardPeers(inbound model.Inbound, admin model.User, peers []WireGuardPeer) ([]WireGuardPeer, error) {
	ids := make([]string, 0, len(peers))
	for _, peer := range peers {
		if peer.SharedClientID != "" {
			ids = append(ids, peer.SharedClientID)
		}
	}
	var owned []string
	if len(ids) != 0 {
		if err := database.GetDB().Model(&model.SharedClient{}).Where("owner_id = ? AND id IN ?", admin.Id, ids).Pluck("id", &owned).Error; err != nil {
			return nil, err
		}
	}
	ownedIDs := make(map[string]bool, len(owned))
	for _, id := range owned {
		ownedIDs[id] = true
	}
	visible := make([]WireGuardPeer, 0, len(peers))
	for _, peer := range peers {
		ownerID := peer.CreatorAdminID
		if ownerID == 0 {
			ownerID = inbound.UserId
		}
		if ownedIDs[peer.SharedClientID] || (peer.SharedClientID == "" && ownerID == admin.Id) {
			visible = append(visible, peer)
		}
	}
	return visible, nil
}
