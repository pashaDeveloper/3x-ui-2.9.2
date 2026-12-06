package service

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"gorm.io/gorm"
)

type SharedClientRequest struct {
	Name       string `json:"name"`
	VolumeGB   int64  `json:"volumeGB"`
	Days       int    `json:"days"`
	InboundIDs []int  `json:"inboundIds"`
}

var ErrClientDefaultsMissing = errors.New("Ask the super administrator to configure your fixed client volume and validity")

type SharedClientLink struct {
	InboundID int            `json:"inboundId"`
	Protocol  model.Protocol `json:"protocol"`
	SubID     string         `json:"subId"`
}

func sharedAccountForConnection(email string) (*model.SharedClient, error) {
	var account model.SharedClient
	err := database.GetDB().Model(&model.SharedClient{}).
		Joins("JOIN client_traffics ON client_traffics.shared_client_id = shared_clients.id").
		Where("client_traffics.email = ?", email).First(&account).Error
	if database.IsNotFound(err) {
		return nil, nil
	}
	return &account, err
}

func sharedAccountDepleted(account *model.SharedClient) bool {
	return account != nil && ((account.Total > 0 && account.Up+account.Down >= account.Total) ||
		(account.ExpiryTime > 0 && account.ExpiryTime <= time.Now().UnixMilli()))
}

func applySharedClientUsage(db *gorm.DB, inbounds []*model.Inbound) error {
	ids := make(map[string]bool)
	for _, inbound := range inbounds {
		for _, stat := range inbound.ClientStats {
			if stat.SharedClientID != "" {
				ids[stat.SharedClientID] = true
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var accountIDs []string
	for id := range ids {
		accountIDs = append(accountIDs, id)
	}
	var accounts []model.SharedClient
	if err := db.Find(&accounts, "id IN ?", accountIDs).Error; err != nil {
		return err
	}
	byID := make(map[string]model.SharedClient, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
	}
	for _, inbound := range inbounds {
		for i := range inbound.ClientStats {
			stat := &inbound.ClientStats[i]
			if account, ok := byID[stat.SharedClientID]; ok {
				stat.Up, stat.Down, stat.Total = account.Up, account.Down, account.Total
				stat.ExpiryTime, stat.ValidityStart = account.ExpiryTime, account.CreatedAt
			}
		}
	}
	return nil
}

func CreateSharedClient(userID int, request SharedClientRequest) ([]SharedClientLink, error) {
	return createSharedClient(userID, request, func() bool {
		if !(&XrayService{}).IsXrayRunning() {
			return false
		}
		var api xray.XrayAPI
		if err := api.Init(p.GetAPIPort()); err != nil {
			return false
		}
		defer api.Close()
		return api.HasWireGuardPeerAccounting()
	})
}

func createSharedClient(userID int, request SharedClientRequest, supportsWireGuard func() bool) ([]SharedClientLink, error) {
	request.Name = strings.TrimSpace(request.Name)
	if request.Name == "" || utf8.RuneCountInString(request.Name) > 80 ||
		strings.ContainsAny(request.Name, "\r\n\x00<>") || len(request.InboundIDs) == 0 || len(request.InboundIDs) > 100 {
		return nil, errors.New("Enter a client name and select valid inbounds")
	}
	account := model.SharedClient{ID: uuid.NewString(), OwnerID: userID, Name: request.Name}
	links := make([]SharedClientLink, 0, len(request.InboundIDs))
	err := database.GetDB().Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.First(&user, userID).Error; err != nil {
			return err
		}
		if user.HasFixedClientLimits() {
			if !user.ClientDefaultsConfigured() {
				return ErrClientDefaultsMissing
			}
			request.VolumeGB, request.Days = user.DefaultClientGB, user.DefaultClientDays
		}
		if request.VolumeGB < 0 || request.VolumeGB > 1048576 || request.Days < 0 || request.Days > 3650 {
			return errors.New("Invalid quota or validity")
		}
		now := time.Now()
		account.Total = request.VolumeGB << 30
		account.CreatedAt = now.UnixMilli()
		if request.Days > 0 {
			account.ExpiryTime = now.Add(time.Duration(request.Days) * 24 * time.Hour).UnixMilli()
		}
		if err := tx.Create(&account).Error; err != nil {
			return err
		}
		var inbounds []model.Inbound
		if err := tx.Where("id IN ?", request.InboundIDs).Find(&inbounds).Error; err != nil {
			return err
		}
		if len(inbounds) != len(request.InboundIDs) {
			return errors.New("One or more selected inbounds are unavailable")
		}
		for _, inbound := range inbounds {
			if !user.CanAccessInbound(inbound) || !inbound.Enable {
				return errors.New("One or more selected inbounds are unavailable")
			}
			var settings map[string]json.RawMessage
			if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil || settings == nil {
				return errors.New("Invalid inbound settings")
			}
			link := SharedClientLink{InboundID: inbound.Id, Protocol: inbound.Protocol, SubID: account.ID}
			email := fmt.Sprintf("%s-%s-%d", account.Name, account.ID[:8], inbound.Id)
			var err error
			if inbound.Protocol == model.WireGuard {
				if !supportsWireGuard() {
					return errors.New("The running Xray core does not report WireGuard peer traffic")
				}
				email, err = appendSharedWireGuardPeer(settings, inbound.Id, account)
			} else {
				err = appendSharedProxyClient(settings, inbound.Protocol, email, account)
			}
			if err != nil {
				return err
			}
			encoded, err := json.Marshal(settings)
			if err != nil {
				return err
			}
			update := tx.Model(&model.Inbound{}).Where("id = ? AND settings = ?", inbound.Id, inbound.Settings).
				Update("settings", string(encoded))
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return errors.New("Inbound settings changed. Refresh and try again.")
			}
			stat := xray.ClientTraffic{
				InboundId: inbound.Id, CreatorAdminID: user.Id, Email: email, Enable: true,
				SharedClientID: account.ID,
			}
			if err := tx.Create(&stat).Error; err != nil {
				return err
			}
			links = append(links, link)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	(&XrayService{}).SetToNeedRestart()
	return links, nil
}

func appendSharedProxyClient(settings map[string]json.RawMessage, protocol model.Protocol, email string, account model.SharedClient) error {
	client := model.Client{Email: email, SubID: account.ID, Enable: true, CreatedAt: account.CreatedAt}
	switch protocol {
	case model.VMESS:
		client.ID, client.Security = uuid.NewString(), "auto"
	case model.VLESS:
		client.ID = uuid.NewString()
	case model.Trojan:
		client.Password = uuid.NewString()
	case model.Shadowsocks:
		client.Password = (&Tgbot{}).randomShadowSocksPassword()
	case model.Hysteria:
		client.Auth = uuid.NewString()
	default:
		return errors.New("The selected protocol does not support shared clients")
	}
	var clients []json.RawMessage
	if err := json.Unmarshal(settings["clients"], &clients); err != nil {
		return errors.New("The selected inbound does not have a client list")
	}
	encoded, err := json.Marshal(client)
	if err != nil {
		return err
	}
	settings["clients"], err = json.Marshal(append(clients, encoded))
	return err
}

func appendSharedWireGuardPeer(settings map[string]json.RawMessage, inboundID int, account model.SharedClient) (string, error) {
	var peers []json.RawMessage
	var secret string
	if json.Unmarshal(settings["secretKey"], &secret) != nil || json.Unmarshal(settings["peers"], &peers) != nil {
		return "", errors.New("Invalid WireGuard settings")
	}
	var used []netip.Prefix
	for _, raw := range peers {
		var peer WireGuardPeer
		if err := json.Unmarshal(raw, &peer); err != nil {
			return "", err
		}
		for _, value := range peer.AllowedIPs {
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				return "", err
			}
			used = append(used, prefix)
		}
	}
	var enableIPv6 *bool
	if value, ok := settings["enableIPv6"]; ok {
		if err := json.Unmarshal(value, &enableIPv6); err != nil {
			return "", err
		}
	}
	var addresses []string
	for octet := 2; octet < 255; octet++ {
		ipv4 := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 0, 0, byte(octet)}), 32)
		ipv6 := netip.MustParsePrefix(fmt.Sprintf("fd42:782d:7569:%x:%x::%x/128", inboundID>>16&0xffff, inboundID&0xffff, octet))
		conflict := false
		for _, prefix := range used {
			if prefix.Overlaps(ipv4) || ((enableIPv6 == nil || *enableIPv6) && prefix.Overlaps(ipv6)) {
				conflict = true
				break
			}
		}
		if !conflict {
			addresses = []string{ipv4.String()}
			if enableIPv6 == nil || *enableIPv6 {
				addresses = append(addresses, ipv6.String())
			}
			break
		}
	}
	if len(addresses) == 0 {
		return "", errors.New("No WireGuard client address is available")
	}
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	token := make([]byte, 24)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	peer := WireGuardPeer{
		Name: account.Name, SubID: base64.RawURLEncoding.EncodeToString(token), SharedClientID: account.ID,
		PrivateKey: base64.StdEncoding.EncodeToString(private.Bytes()),
		PublicKey:  base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()),
		AllowedIPs: addresses, KeepAlive: 25,
	}
	email, err := wireGuardStatsEmail(secret, peer.PublicKey)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(peer)
	if err != nil {
		return "", err
	}
	settings["peers"], err = json.Marshal(append(peers, data))
	return email, err
}

func wireGuardStatsEmail(secret, public string) (string, error) {
	normalize := func(key string) ([]byte, error) {
		if raw, err := hex.DecodeString(key); err == nil && len(raw) == 32 {
			return raw, nil
		}
		key = strings.TrimRight(key, "=")
		for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			if raw, err := encoding.DecodeString(key); err == nil && len(raw) == 32 {
				return raw, nil
			}
		}
		return nil, errors.New("Invalid WireGuard key")
	}
	server, err := normalize(secret)
	if err != nil {
		return "", err
	}
	peer, err := normalize(public)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(hex.EncodeToString(server) + ":" + hex.EncodeToString(peer)))
	return "wg-" + hex.EncodeToString(hash[:]), nil
}
