package service

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestWireGuardPeerSubscriptions(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	makePeer := func(address string, tokenByte byte) WireGuardPeer {
		t.Helper()
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return WireGuardPeer{
			Name:       "peer-" + string(tokenByte),
			PrivateKey: base64.StdEncoding.EncodeToString(key.Bytes()),
			PublicKey:  base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()),
			AllowedIPs: []string{address},
			SubID:      base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(string(tokenByte), 24))),
		}
	}
	server := makePeer("", 's')
	first, second := makePeer("10.0.0.2/32", 'a'), makePeer("10.0.0.3/32", 'b')
	first.ClientDNS = []string{"9.9.9.9", "2620:fe::fe"}
	first.SplitDefaultRoutes = true
	inbound := model.Inbound{Protocol: model.WireGuard, Enable: true, Port: 51820, Tag: "wireguard",
		Settings: `{"secretKey":"` + server.PrivateKey + `","peers":[]}`}
	if err := database.GetDB().Create(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	if err := UpdateWireGuardPeers(inbound.Id, inbound.Settings, []WireGuardPeer{first, second}); err != nil {
		t.Fatal(err)
	}
	if err := UpdateWireGuardPeers(inbound.Id, inbound.Settings, nil); err == nil {
		t.Fatal("missing peer list accepted")
	}
	for _, peer := range []WireGuardPeer{first, second} {
		info, found, err := WireGuardSubscription(peer.SubID, "2001:db8::1")
		if err != nil || !found || info == nil || info.Name != peer.Name || len(info.AllowedIPs) != 1 || info.AllowedIPs[0] != peer.AllowedIPs[0] {
			t.Fatal("subscription did not return this peer's information")
		}
		config := info.Config
		if !strings.Contains(config, "PrivateKey = "+peer.PrivateKey) ||
			!strings.Contains(config, "PublicKey = "+server.PublicKey) || !strings.Contains(config, "Endpoint = [2001:db8::1]:51820") {
			t.Fatal("subscription did not return this peer's configuration")
		}
		if strings.Contains(config, server.PrivateKey) || strings.Count(config, "PrivateKey = ") != 1 {
			t.Fatal("subscription exposed an unrelated private key")
		}
		dns, routes := "1.1.1.1, 1.0.0.1", "0.0.0.0/0, ::/0"
		if peer.SplitDefaultRoutes {
			dns, routes = "9.9.9.9, 2620:fe::fe", "0.0.0.0/1, 128.0.0.0/1, ::/1, 8000::/1"
		}
		if !strings.Contains(config, "DNS = "+dns+"\n") || !strings.Contains(config, "AllowedIPs = "+routes+"\n") {
			t.Fatal("subscription did not apply the peer's routing and DNS options")
		}
	}
	if err := UpdateWireGuardPeers(inbound.Id, inbound.Settings, []WireGuardPeer{first}); err == nil {
		t.Fatal("stale update accepted")
	}
	if err := database.GetDB().Model(&inbound).Update("settings",
		database.GetDB().Raw("SELECT json_set(settings, '$.clientDNS', json(?), '$.enableIPv6', json('false')) FROM inbounds WHERE id = ?",
			`["8.8.8.8","2001:4860:4860::8888"]`, inbound.Id)).Error; err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		peer        WireGuardPeer
		dns, routes string
	}{
		{first, "9.9.9.9", "0.0.0.0/1, 128.0.0.0/1"},
		{second, "8.8.8.8", "0.0.0.0/0"},
	} {
		info, found, err := WireGuardSubscription(test.peer.SubID, "example.com")
		if err != nil || !found || info == nil {
			t.Fatalf("subscription unavailable: %v", err)
		}
		if !strings.Contains(info.Config, "DNS = "+test.dns+"\n") ||
			!strings.Contains(info.Config, "AllowedIPs = "+test.routes+"\n") {
			t.Fatal("subscription did not apply inbound DNS and IPv6 settings")
		}
	}
}
