package service

import (
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type WireGuardPeer struct {
	Package            *ClientPreset `json:"package,omitempty"`
	Name               string        `json:"name,omitempty"`
	SubID              string        `json:"subId,omitempty"`
	PrivateKey         string        `json:"privateKey,omitempty"`
	PublicKey          string        `json:"publicKey"`
	PSK                string        `json:"preSharedKey,omitempty"`
	AllowedIPs         []string      `json:"allowedIPs"`
	KeepAlive          int           `json:"keepAlive"`
	Disabled           bool          `json:"disabled,omitempty"`
	ClientDNS          []string      `json:"clientDNS,omitempty"`
	SplitDefaultRoutes bool          `json:"splitDefaultRoutes,omitempty"`
	ValidityStart      int64         `json:"validityStart,omitempty"`
	SharedClientID     string        `json:"sharedClientId,omitempty"`
	CreatorAdminID     int           `json:"creatorAdminId,omitempty"`
}

type wireGuardClientDefaults struct {
	ClientDNS  []string `json:"clientDNS"`
	EnableIPv6 *bool    `json:"enableIPv6"`
}

func validateWireGuardInbound(inbound *model.Inbound) error {
	if inbound.Protocol != model.WireGuard {
		return nil
	}
	var defaults wireGuardClientDefaults
	if err := json.Unmarshal([]byte(inbound.Settings), &defaults); err != nil {
		return errors.New("Invalid WireGuard settings")
	}
	return validateWireGuardDNS(defaults.ClientDNS)
}

func UpdateWireGuardPeers(id int, original string, peers []WireGuardPeer) error {
	return updateWireGuardPeers(id, original, peers, 0)
}

func updateWireGuardPeers(id int, original string, peers []WireGuardPeer, creatorID int) error {
	if peers == nil {
		return errors.New("Peer list is required")
	}
	var previous struct{ Peers []WireGuardPeer }
	if err := json.Unmarshal([]byte(original), &previous); err != nil {
		return errors.New("Invalid WireGuard settings")
	}
	previousPeers := make(map[string]WireGuardPeer, len(previous.Peers))
	for _, peer := range previous.Peers {
		previousPeers[peer.PublicKey] = peer
	}
	now := time.Now().UnixMilli()
	keys := map[string]bool{}
	tokens := map[string]bool{}
	var prefixes []netip.Prefix
	for i := range peers {
		peer := &peers[i]
		// Only account creation can associate a peer with a shared quota.
		previous, exists := previousPeers[peer.PublicKey]
		peer.SharedClientID = previous.SharedClientID
		peer.CreatorAdminID = creatorID
		if exists {
			peer.CreatorAdminID = previous.CreatorAdminID
		}
		peer.ValidityStart = 0
		if peer.Package != nil {
			peer.ValidityStart = now
			old := previousPeers[peer.PublicKey]
			if old.Package != nil && old.Package.Days == peer.Package.Days && old.ValidityStart > 0 {
				peer.ValidityStart = old.ValidityStart
			}
		}
		if err := validateWireGuardDNS(peer.ClientDNS); err != nil {
			return err
		}
		if plan := peer.Package; plan != nil &&
			(plan.VolumeGB < 1 || plan.VolumeGB > 1048576 || plan.Days < 1 || plan.Days > 3650) {
			return errors.New("Invalid WireGuard package")
		}
		if !wireGuardKey(peer.PublicKey) || keys[peer.PublicKey] || len(peer.AllowedIPs) == 0 ||
			(peer.PSK != "" && !wireGuardKey(peer.PSK)) || peer.KeepAlive < 0 || peer.KeepAlive > 65535 {
			return errors.New("Invalid or duplicate WireGuard peer")
		}
		keys[peer.PublicKey] = true
		if peer.PrivateKey != "" {
			key, err := base64.StdEncoding.DecodeString(peer.PrivateKey)
			if err != nil {
				return errors.New("Invalid WireGuard private key")
			}
			privateKey, err := ecdh.X25519().NewPrivateKey(key)
			if err != nil || base64.StdEncoding.EncodeToString(privateKey.PublicKey().Bytes()) != peer.PublicKey {
				return errors.New("WireGuard peer keys do not match")
			}
		}
		if peer.SubID != "" {
			token, err := base64.RawURLEncoding.DecodeString(peer.SubID)
			if err != nil || len(token) != 24 || tokens[peer.SubID] {
				return errors.New("Invalid or duplicate WireGuard subscription")
			}
			tokens[peer.SubID] = true
		}
		for _, raw := range peer.AllowedIPs {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil {
				return errors.New("Enter WireGuard addresses in CIDR format")
			}
			for _, existing := range prefixes {
				if existing.Overlaps(prefix) {
					return errors.New("WireGuard peer address ranges overlap")
				}
			}
			prefixes = append(prefixes, prefix)
		}
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(original), &settings); err != nil || settings == nil {
		return errors.New("Invalid WireGuard settings")
	}
	settings["peers"], _ = json.Marshal(peers)
	encoded, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	update := database.GetDB().Session(&gorm.Session{Logger: logger.Discard}).Model(&model.Inbound{}).
		Where("id = ? AND protocol = ? AND settings = ?", id, model.WireGuard, original).
		Update("settings", string(encoded))
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return errors.New("WireGuard settings changed. Reopen the peer list and try again.")
	}
	(&XrayService{}).SetToNeedRestart()
	return nil
}

// UpdateAdminWireGuardPeers applies edits to the admin's peers without replacing
// the hidden peers on the same inbound.
func UpdateAdminWireGuardPeers(id int, original string, peers []WireGuardPeer, admin model.User) error {
	if admin.IsSuperuser {
		return UpdateWireGuardPeers(id, original, peers)
	}
	if peers == nil {
		return errors.New("Peer list is required")
	}
	var inbound model.Inbound
	if err := database.GetDB().Preload("ClientStats").First(&inbound, id).Error; err != nil {
		return err
	}
	if inbound.Protocol != model.WireGuard || !admin.CanAccessInbound(inbound) {
		return errors.New("Inbound unavailable")
	}
	snapshot := inbound
	if _, err := FilterInboundClients(&snapshot, admin); err != nil {
		return err
	}
	if snapshot.Settings != original {
		return errors.New("WireGuard settings changed. Reopen the peer list and try again.")
	}
	var all, visible struct{ Peers []WireGuardPeer }
	if json.Unmarshal([]byte(inbound.Settings), &all) != nil || json.Unmarshal([]byte(original), &visible) != nil {
		return errors.New("Invalid WireGuard settings")
	}
	owned := make(map[string]bool, len(visible.Peers))
	for _, peer := range visible.Peers {
		owned[peer.PublicKey] = true
	}
	for _, peer := range all.Peers {
		if !owned[peer.PublicKey] {
			peers = append(peers, peer)
		}
	}
	return updateWireGuardPeers(id, inbound.Settings, peers, admin.Id)
}

func wireGuardKey(value string) bool {
	key, err := base64.StdEncoding.DecodeString(value)
	return err == nil && len(key) == 32
}

func validateWireGuardDNS(servers []string) error {
	for _, server := range servers {
		address, err := netip.ParseAddr(server)
		if err != nil || address.Zone() != "" {
			return errors.New("Enter WireGuard DNS servers as IPv4 or IPv6 addresses")
		}
	}
	return nil
}

type WireGuardSubscriptionInfo struct {
	Token         string
	InboundName   string
	Port          int
	Config        string
	Link          string
	Name          string
	AllowedIPs    []string
	Plan          *ClientPreset
	ValidityStart int64
	Account       *model.SharedClient
}

// SharedWireGuardSubscriptions finds peers by account ID, including peers created with
// their own download token before shared subscriptions were introduced.
func SharedWireGuardSubscriptions(accountID, host string) ([]*WireGuardSubscriptionInfo, error) {
	var tokens []string
	err := database.GetDB().Raw(`
		SELECT json_extract(peer.value, '$.subId')
		FROM inbounds, json_each(inbounds.settings, '$.peers') AS peer
		WHERE protocol = ? AND enable = ?
			AND (expiry_time <= 0 OR expiry_time > ?)
			AND json_extract(peer.value, '$.sharedClientId') = ?
			AND COALESCE(json_extract(peer.value, '$.disabled'), 0) = 0
			AND COALESCE(json_extract(peer.value, '$.privateKey'), '') <> ''
			AND COALESCE(json_extract(peer.value, '$.subId'), '') <> ''
		ORDER BY inbounds.id, peer.key
	`, model.WireGuard, true, time.Now().UnixMilli(), accountID).Scan(&tokens).Error
	if err != nil {
		return nil, err
	}
	var subscriptions []*WireGuardSubscriptionInfo
	for _, token := range tokens {
		info, found, err := WireGuardSubscription(token, host)
		if err != nil {
			return nil, err
		}
		if found && info.Account != nil && info.Account.ID == accountID {
			subscriptions = append(subscriptions, info)
		}
	}
	return subscriptions, nil
}

func WireGuardSubscription(token, host string) (*WireGuardSubscriptionInfo, bool, error) {
	value, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(value) != 24 {
		return nil, false, nil
	}
	var inbound model.Inbound
	db := database.GetDB().Where("protocol = ? AND enable = ?", model.WireGuard, true).
		Where("expiry_time <= 0 OR expiry_time > ?", time.Now().UnixMilli()).
		Where("EXISTS (SELECT 1 FROM json_each(inbounds.settings, '$.peers') WHERE json_extract(value, '$.subId') = ?)", token)
	if err := db.First(&inbound).Error; err != nil {
		if database.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return wireGuardPeerConfig(&inbound, host, token, false)
}

func wireGuardPeerConfig(inbound *model.Inbound, host, token string, allowDisabled bool) (*WireGuardSubscriptionInfo, bool, error) {
	var settings struct {
		wireGuardClientDefaults
		MTU       int
		SecretKey string
		Peers     []WireGuardPeer
	}
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return nil, true, err
	}
	key, err := base64.StdEncoding.DecodeString(settings.SecretKey)
	if err != nil {
		return nil, true, err
	}
	privateKey, err := ecdh.X25519().NewPrivateKey(key)
	if err != nil {
		return nil, true, err
	}
	for _, peer := range settings.Peers {
		if (!allowDisabled && peer.Disabled) || peer.SubID != token || !wireGuardKey(peer.PrivateKey) {
			continue
		}
		for _, address := range peer.AllowedIPs {
			if _, err := netip.ParsePrefix(address); err != nil {
				return nil, true, err
			}
		}
		dns := peer.ClientDNS
		if len(dns) == 0 {
			dns = settings.ClientDNS
		}
		if err := validateWireGuardDNS(dns); err != nil {
			return nil, true, err
		}
		ipv6 := settings.EnableIPv6 == nil || *settings.EnableIPv6
		routes := []string{"0.0.0.0/0"}
		if peer.SplitDefaultRoutes {
			routes = []string{"0.0.0.0/1", "128.0.0.0/1"}
		}
		if ipv6 {
			if peer.SplitDefaultRoutes {
				routes = append(routes, "::/1", "8000::/1")
			} else {
				routes = append(routes, "::/0")
			}
		}
		var reachableDNS []string
		for _, address := range dns {
			if ipv6 || !strings.Contains(address, ":") {
				reachableDNS = append(reachableDNS, address)
			}
		}
		if len(reachableDNS) == 0 {
			reachableDNS = []string{"1.1.1.1", "1.0.0.1"}
		}
		var config strings.Builder
		fmt.Fprintf(&config, "[Interface]\nPrivateKey = %s\nAddress = %s\nDNS = %s\n", peer.PrivateKey, strings.Join(peer.AllowedIPs, ", "), strings.Join(reachableDNS, ", "))
		if settings.MTU > 0 {
			fmt.Fprintf(&config, "MTU = %d\n", settings.MTU)
		}
		publicKey := base64.StdEncoding.EncodeToString(privateKey.PublicKey().Bytes())
		endpoint := net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(inbound.Port))
		fmt.Fprintf(&config, "\n[Peer]\nPublicKey = %s\nAllowedIPs = %s\nEndpoint = %s\n",
			publicKey, strings.Join(routes, ", "), endpoint)
		query := url.Values{
			"publickey": {publicKey},
			"address":   {strings.Join(peer.AllowedIPs, ",")},
			"dns":       {strings.Join(reachableDNS, ",")},
		}
		if settings.MTU > 0 {
			query.Set("mtu", strconv.Itoa(settings.MTU))
		}
		if wireGuardKey(peer.PSK) {
			fmt.Fprintf(&config, "PresharedKey = %s\n", peer.PSK)
			query.Set("presharedkey", peer.PSK)
		}
		if peer.KeepAlive > 0 {
			fmt.Fprintf(&config, "PersistentKeepalive = %d\n", peer.KeepAlive)
		}
		link := url.URL{
			Scheme:   "wireguard",
			Opaque:   "//" + url.QueryEscape(peer.PrivateKey) + "@" + endpoint,
			RawQuery: query.Encode(),
			Fragment: peer.Name,
		}
		info := &WireGuardSubscriptionInfo{
			Token: token, InboundName: inbound.Remark, Port: inbound.Port,
			Config: config.String(), Link: link.String(), Name: peer.Name, AllowedIPs: peer.AllowedIPs, Plan: peer.Package, ValidityStart: peer.ValidityStart,
		}
		if peer.SharedClientID != "" {
			var account model.SharedClient
			if err := database.GetDB().First(&account, "id = ?", peer.SharedClientID).Error; err != nil {
				return nil, true, err
			}
			info.Account = &account
		}
		return info, true, nil
	}
	return nil, true, errors.New("WireGuard config unavailable")
}
