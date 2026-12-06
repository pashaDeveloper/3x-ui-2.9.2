package sub

import (
	"bytes"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

func TestSharedSubscriptionIncludesProxyAndWireGuard(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "sub.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	db := database.GetDB()
	account := model.SharedClient{ID: uuid.NewString(), Name: "Mixed", Total: 30 << 30, ExpiryTime: 4102444800000}
	if err := db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{0xfb}, 32))
	if err != nil {
		t.Fatal(err)
	}
	encodedKey := base64.StdEncoding.EncodeToString(key.Bytes())
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 24))
	wgSettings, err := json.Marshal(map[string]any{
		"secretKey": encodedKey,
		"peers": []service.WireGuardPeer{{
			Name: account.Name, SubID: token, SharedClientID: account.ID,
			PrivateKey: encodedKey, AllowedIPs: []string{"10.0.0.2/32"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	proxySettings, err := json.Marshal(map[string]any{
		"clients": []model.Client{{ID: uuid.NewString(), Email: "proxy", SubID: account.ID, Enable: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	inbounds := []model.Inbound{
		{Enable: true, Protocol: model.VLESS, Port: 443, Tag: "proxy", Settings: string(proxySettings), StreamSettings: `{"network":"tcp"}`},
		{Enable: true, Protocol: model.WireGuard, Port: 51820, Tag: "wg", Settings: string(wgSettings)},
	}
	if err := db.Create(&inbounds).Error; err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	router.SetFuncMap(map[string]any{"i18n": func(key string, _ ...string) string { return key }})
	if err := setEmbeddedTemplates(router); err != nil {
		t.Fatal(err)
	}
	controller := &SUBController{subPath: "/sub/", subService: NewSubService(false, "-ieo")}
	router.GET("/sub/:subid", controller.subs)
	request := httptest.NewRequest("GET", "http://example.test/sub/"+account.ID, nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	lines := strings.Split(strings.TrimSpace(response.Body.String()), "\n")
	if response.Code != 200 || len(lines) != 2 || !strings.HasPrefix(lines[0], "vless://") {
		t.Fatalf("expected VLESS and WireGuard in one response, got status %d and %d lines", response.Code, len(lines))
	}
	link, err := url.Parse(lines[1])
	publicKey := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	if err != nil || link.Scheme != "wireguard" || link.Host != "example.test:51820" ||
		link.User.Username() != encodedKey || link.Query().Get("publickey") != publicKey ||
		link.Query().Get("address") != "10.0.0.2/32" ||
		!strings.HasPrefix(lines[1], "wireguard://"+url.QueryEscape(encodedKey)+"@") {
		t.Fatal("invalid WireGuard entry in the shared subscription")
	}
	if !strings.Contains(response.Header().Get("Subscription-Userinfo"), "total=32212254720") {
		t.Fatal("shared subscription did not report the shared quota")
	}

	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest("GET", "http://example.test/sub/"+token, nil))
	if response.Code != 200 || !strings.HasPrefix(response.Body.String(), "[Interface]\n") {
		t.Fatal("existing WireGuard download token stopped returning a native configuration")
	}

	request = httptest.NewRequest("GET", "http://example.test/sub/"+account.ID, nil)
	request.Header.Set("Accept", "text/html")
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	html := response.Body.String()
	if response.Code != 200 || strings.Count(html, `class="subscription-config-qr"`) != 2 ||
		strings.Contains(html, `id="qrcode"`) {
		t.Fatal("mixed subscription must render one configuration QR per inbound")
	}
	if strings.Count(html, "shortDate(4102444800000)") != 2 {
		t.Fatal("both configuration cards must show the shared account expiry")
	}
	for _, value := range []string{"vless://", "[Interface]", "[Peer]", "Endpoint = example.test:51820", "./" + token + "?download=1"} {
		if !strings.Contains(html, value) {
			t.Errorf("missing %q in mixed subscription page", value)
		}
	}
}
