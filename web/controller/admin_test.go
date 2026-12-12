package controller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/util/crypto"
	"github.com/mhsanaei/3x-ui/v2/web/global"
	"github.com/mhsanaei/3x-ui/v2/web/service"
	"github.com/mhsanaei/3x-ui/v2/web/session"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"github.com/op/go-logging"
	"github.com/robfig/cron/v3"
)

type adminTestServer struct{ scheduler *cron.Cron }

func (s adminTestServer) GetCron() *cron.Cron     { return s.scheduler }
func (s adminTestServer) GetCtx() context.Context { return context.Background() }
func (s adminTestServer) GetWSHub() any           { return nil }

func TestDelegatedAdminsAreIsolated(t *testing.T) {
	t.Setenv("XUI_LOG_FOLDER", t.TempDir())
	logger.InitLogger(logging.ERROR)
	t.Cleanup(logger.CloseLogger)
	global.SetWebServer(adminTestServer{scheduler: cron.New()})
	t.Cleanup(func() { global.SetWebServer(nil) })
	gin.SetMode(gin.TestMode)
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.CloseDB() })
	db := database.GetDB()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var root model.User
	check(db.First(&root).Error)
	hash, err := crypto.HashPasswordAsBcrypt("password123")
	check(err)
	one := model.User{Username: "one", Password: hash}
	two := model.User{Username: "two", Password: hash}
	check(db.Create(&one).Error)
	check(db.Create(&two).Error)
	in1 := model.Inbound{UserId: one.Id, Tag: "one", Settings: `{"clients":[{"id":"shared","email":"one@example"}]}`}
	in2 := model.Inbound{UserId: two.Id, Tag: "two", Settings: `{"clients":[{"id":"shared","email":"two@example"}]}`}
	check(db.Create(&in1).Error)
	check(db.Create(&in2).Error)
	check(db.Create(&xray.ClientTraffic{InboundId: in1.Id, Email: "one@example"}).Error)
	check(db.Create(&xray.ClientTraffic{InboundId: in2.Id, Email: "two@example"}).Error)
	r := gin.New()
	r.Use(sessions.Sessions("test", cookie.NewStore([]byte("test-secret-1234567890123456789012"))))
	r.GET("/test-login/:id", func(c *gin.Context) {
		var u model.User
		check(db.First(&u, c.Param("id")).Error)
		session.SetLoginUser(c, &u)
		check(sessions.Default(c).Save())
	})
	NewAPIController(r.Group(""), nil)
	NewXUIController(r.Group(""))
	r.GET("/ws", NewWebSocketController(nil).HandleWebSocket)
	login := func(id int) *http.Cookie {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/test-login/%d", id), nil))
		return w.Result().Cookies()[0]
	}
	rootCookie, oneCookie := login(root.Id), login(one.Id)
	request := func(method, path, body string, auth *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if strings.HasPrefix(body, "{") {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth != nil {
			req.AddCookie(auth)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/panel/api/admins", ""},
		{"POST", "/panel/api/admins", "username=evil&password=password123"},
		{"POST", fmt.Sprintf("/panel/api/admins/%d/edit", two.Id), "username=evil"},
		{"POST", fmt.Sprintf("/panel/api/admins/%d/delete", two.Id), "mode=account"},
		{"GET", "/panel/settings", ""},
		{"GET", "/panel/setting/clientPresets", ""},
		{"POST", "/panel/setting/clientPresets", `{"presets":[]}`},
		{"POST", fmt.Sprintf("/panel/api/admins/%d/reset", two.Id), ""},
		{"GET", fmt.Sprintf("/panel/api/inbounds/get/%d", in2.Id), ""},
		{"POST", fmt.Sprintf("/panel/api/inbounds/del/%d", in2.Id), ""},
		{"POST", fmt.Sprintf("/panel/api/inbounds/update/%d", in1.Id), fmt.Sprintf("id=%d", in2.Id)},
		{"POST", "/panel/api/inbounds/updateClient/shared", fmt.Sprintf("id=%d", in2.Id)},
		{"POST", fmt.Sprintf("/panel/api/inbounds/%d/resetClientTraffic/two@example", in1.Id), ""},
		{"POST", "/panel/api/inbounds/clearClientIps/two@example", ""},
		{"POST", "/panel/api/inbounds/resetAllClientTraffics/-1", ""},
		{"POST", "/panel/api/inbounds/delDepletedClients/-1", ""},
		{"POST", "/panel/api/inbounds/resetAllTraffics", ""},
		{"POST", "/panel/setting/all", ""},
		{"POST", "/panel/setting/update", ""},
		{"POST", "/panel/xray/", ""},
		{"GET", "/panel/api/server/status", ""},
		{"GET", "/ws", ""},
	} {
		w := request(tc.method, tc.path, tc.body, oneCookie)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s returned %d: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/panel/api/inbounds/list", "/panel/api/inbounds/getClientTrafficsById/shared"} {
		w := request("GET", path, "", oneCookie)
		if w.Code != 200 || strings.Contains(w.Body.String(), "two@example") || !strings.Contains(w.Body.String(), "one@example") {
			t.Errorf("unscoped response %s: %s", path, w.Body.String())
		}
	}
	wJSON := httptest.NewRecorder()
	jsonRequest := httptest.NewRequest("POST", fmt.Sprintf("/panel/api/inbounds/update/%d", in1.Id), strings.NewReader(fmt.Sprintf(`{"id":%d}`, in2.Id)))
	jsonRequest.Header.Set("Content-Type", "application/json")
	jsonRequest.AddCookie(oneCookie)
	r.ServeHTTP(wJSON, jsonRequest)
	if wJSON.Code != http.StatusForbidden {
		t.Fatal("JSON inbound ID bypassed ownership")
	}
	if w := request("GET", "/panel/api/admins", "", nil); w.Code != http.StatusNotFound {
		t.Fatal("unauthenticated admin access")
	}
	if w := request("GET", "/panel/api/server/getNewUUID", "", oneCookie); w.Code != http.StatusOK {
		t.Fatal("reseller cannot generate client IDs")
	}
	w := request("GET", "/panel/api/inbounds/list", "", rootCookie)
	if !strings.Contains(w.Body.String(), "two@example") || !strings.Contains(w.Body.String(), `"ownerName":"two"`) {
		t.Fatal("superuser cannot see owners: ", w.Body.String())
	}
	w = request("GET", "/panel/api/admins", "", rootCookie)
	if strings.Contains(w.Body.String(), "password") || strings.Contains(w.Body.String(), hash) {
		t.Fatal("admin response exposes password")
	}
	if !strings.Contains(w.Body.String(), `"currentClients":1`) {
		t.Fatal("missing current client count: ", w.Body.String())
	}
	w = request("POST", "/panel/api/admins", "username=newadmin&password=password123", rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	var created model.User
	check(db.Where("username = ?", "newadmin").First(&created).Error)
	if created.IsSuperuser || !crypto.CheckPasswordHash(created.Password, "password123") {
		t.Fatal("unsafe admin creation")
	}
	w = request("POST", "/panel/api/admins", "username=ONE&password=password123", rootCookie)
	if strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("duplicate username accepted")
	}
	check(db.Model(&one).Update("period_bytes", 900).Error)
	w = request("POST", fmt.Sprintf("/panel/api/admins/%d/reset", one.Id), "", rootCookie)
	check(db.First(&one, one.Id).Error)
	if one.PeriodBytes != 0 || one.PeriodClients != 0 {
		t.Fatal("period counters were not reset")
	}
	var count int64
	check(db.Model(&xray.ClientTraffic{}).Count(&count).Error)
	if count != 2 {
		t.Fatal("period reset removed existing clients")
	}
	w = request("POST", fmt.Sprintf("/panel/api/admins/%d/password", one.Id), url.Values{"password": {"newpassword123"}}.Encode(), rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	if w := request("GET", "/panel/api/me", "", oneCookie); w.Code != 404 {
		t.Fatal("old session survived password change")
	}
	u, err := (&service.UserService{}).CheckUser("one", "newpassword123", "")
	check(err)
	if u.Id != one.Id {
		t.Fatal("new credentials failed")
	}
	settings := &service.SettingService{}
	check(settings.SetTwoFactorToken("JBSWY3DPEHPK3PXP"))
	check(settings.SetTwoFactorEnable(true))
	if _, err := (&service.UserService{}).CheckUser("one", "newpassword123", ""); err != nil {
		t.Fatal("root 2FA blocked delegated admin: ", err)
	}
	if _, err := (&service.UserService{}).CheckUser(root.Username, "admin", ""); err == nil {
		t.Fatal("superuser bypassed 2FA")
	}
	check(settings.SetTwoFactorEnable(false))
	// Resetting one's own password should keep that active session valid.
	w = request("POST", fmt.Sprintf("/panel/api/admins/%d/password", root.Id), "password=rootpassword123", rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == "test" {
			rootCookie = cookie
		}
	}
	w = request("GET", "/panel/api/me", "", rootCookie)
	var result struct {
		Success bool       `json:"success"`
		Obj     model.User `json:"obj"`
	}
	check(json.Unmarshal(w.Body.Bytes(), &result))
	if !result.Success || result.Obj.Id != root.Id {
		t.Fatal("self password change invalidated active session: ", w.Body.String())
	}
	// A supplied database ID or owner must never let creation overwrite another
	// owner's inbound. A newly created client is billed to the logged-in admin.
	oneCookie = login(one.Id)
	body := url.Values{
		"id": {fmt.Sprint(in2.Id)}, "UserId": {fmt.Sprint(two.Id)},
		"port": {"12345"}, "protocol": {"vless"}, "enable": {"false"},
		"settings": {`{"clients":[{"id":"new-client","email":"new@example","enable":true}]}`},
	}.Encode()
	w = request("POST", "/panel/api/inbounds/add", body, oneCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("own inbound creation failed: ", w.Body.String())
	}
	var added model.Inbound
	check(db.Where("port = ?", 12345).First(&added).Error)
	if added.Id == in2.Id || added.UserId != one.Id {
		t.Fatal("creation changed foreign ownership")
	}
	check(db.First(&one, one.Id).Error)
	if one.PeriodClients != 1 || one.PeriodBytes != 0 {
		t.Fatal("new client not billed to creator")
	}

	wizardForm := url.Values{
		"username": {"wizard-admin"}, "password": {"wizard-password"},
		"botToken": {"123456:test_token_for_admin_bot_12345"}, "telegramId": {"54321"},
		"inboundIds": {fmt.Sprint(added.Id)}, "clientPolicy": {"defaults"},
	}.Encode()
	w = request("POST", "/panel/api/admins", wizardForm, rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	var wizardAdmin model.User
	check(db.Where("username = ?", "wizard-admin").First(&wizardAdmin).Error)
	if wizardAdmin.AdminTelegramID != 54321 || wizardAdmin.AdminBotToken == "" || !wizardAdmin.UsesClientPresets() {
		t.Fatal("wizard settings were not persisted")
	}
	wizardCookie := login(wizardAdmin.Id)
	check((&service.SettingService{}).SaveClientPresets([]service.ClientPreset{
		{VolumeGB: 7, Days: 14, Default: true},
		{VolumeGB: 30, Days: 30},
	}))
	w = request("GET", "/panel/api/clientPresets", "", wizardCookie)
	if !strings.Contains(w.Body.String(), `"volumeGB":30,"days":30`) {
		t.Fatal("package-only admin could not load configured packages: ", w.Body.String())
	}
	w = request("GET", "/panel/api/inbounds/list", "", wizardCookie)
	if !strings.Contains(w.Body.String(), fmt.Sprintf(`"id":%d`, added.Id)) ||
		strings.Contains(w.Body.String(), "new@example") || strings.Contains(w.Body.String(), "two@example") {
		t.Fatal("unexpected inbound access: ", w.Body.String())
	}
	for _, path := range []string{
		fmt.Sprintf("/panel/api/inbounds/del/%d", added.Id),
		"/panel/api/inbounds/add",
	} {
		if w := request("POST", path, "", wizardCookie); w.Code != http.StatusForbidden {
			t.Fatal("managed admin can modify inbound configuration: ", path)
		}
	}
	addClient := url.Values{
		"id": {fmt.Sprint(added.Id)}, "packageGB": {"30"}, "packageDays": {"30"},
		"settings": {`{"clients":[{"id":"wizard-client","email":"wizard@example","totalGB":1,"expiryTime":0,"reset":99,"enable":true}]}`},
	}.Encode()
	before := time.Now().Add(30 * 24 * time.Hour).UnixMilli()
	w = request("POST", "/panel/api/inbounds/addClient", strings.Replace(addClient, "packageDays=30", "packageDays=14", 1), wizardCookie)
	if !strings.Contains(w.Body.String(), service.ErrClientPresetRequired.Error()) {
		t.Fatal("package-only policy allowed an unconfigured quota/validity pair: ", w.Body.String())
	}
	w = request("POST", "/panel/api/inbounds/sharedClient", fmt.Sprintf(`{"name":"unconfigured","volumeGB":50,"days":90,"inboundIds":[%d]}`, added.Id), wizardCookie)
	if !strings.Contains(w.Body.String(), service.ErrClientPresetRequired.Error()) {
		t.Fatal("package-only policy allowed arbitrary shared client limits: ", w.Body.String())
	}
	w = request("POST", "/panel/api/inbounds/addClient", addClient, wizardCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	for _, path := range []string{
		"/panel/api/inbounds/list",
		fmt.Sprintf("/panel/api/inbounds/get/%d", added.Id),
	} {
		response := request("GET", path, "", wizardCookie)
		if !strings.Contains(response.Body.String(), "wizard@example") || strings.Contains(response.Body.String(), "new@example") {
			t.Fatalf("assigned inbound leaked clients for %s: %s", path, response.Body.String())
		}
	}
	for _, path := range []string{
		"/panel/api/inbounds/clientIps/new@example",
		fmt.Sprintf("/panel/api/inbounds/%d/delClientByEmail/new@example", added.Id),
		fmt.Sprintf("/panel/api/inbounds/%d/delClient/new-client", added.Id),
		fmt.Sprintf("/panel/api/inbounds/%d/resetClientTraffic/new@example", added.Id),
		fmt.Sprintf("/panel/api/inbounds/%d/renewClient/new@example", added.Id),
	} {
		if response := request("POST", path, "", wizardCookie); response.Code != http.StatusForbidden {
			t.Fatalf("assigned inbound allowed another admin's client operation for %s: %s", path, response.Body.String())
		}
	}
	if response := request("POST", "/panel/api/inbounds/updateClient/new-client", addClient, wizardCookie); response.Code != http.StatusForbidden {
		t.Fatal("assigned inbound allowed editing another admin's client: ", response.Body.String())
	}
	ownerView := request("GET", fmt.Sprintf("/panel/api/inbounds/get/%d", added.Id), "", oneCookie)
	if !strings.Contains(ownerView.Body.String(), "new@example") || strings.Contains(ownerView.Body.String(), "wizard@example") {
		t.Fatal("the inbound owner saw another admin's client: ", ownerView.Body.String())
	}
	_, client, err := (&service.InboundService{}).GetClientByEmail("wizard@example")
	check(err)
	if client == nil || client.TotalGB != 30<<30 || client.ExpiryTime < before || client.Reset != 0 {
		t.Fatalf("selected package was not enforced: %+v", client)
	}
	editClient, err := url.ParseQuery(addClient)
	check(err)
	editClient.Del("packageGB")
	editClient.Del("packageDays")
	const updateWizardClient = "/panel/api/inbounds/updateClient/wizard-client"
	w = request("POST", updateWizardClient, editClient.Encode(), wizardCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	_, updatedClient, err := (&service.InboundService{}).GetClientByEmail("wizard@example")
	check(err)
	if updatedClient == nil || updatedClient.TotalGB != client.TotalGB || updatedClient.ExpiryTime != client.ExpiryTime {
		t.Fatalf("editing a client changed the fixed limits: %+v", updatedClient)
	}
	t.Run("WireGuard peer creation on assigned inbound", func(t *testing.T) {
		inbound := model.Inbound{UserId: root.Id, Protocol: model.WireGuard, Tag: "assigned-wg", Settings: `{"peers":[]}`}
		check(db.Create(&inbound).Error)
		t.Cleanup(func() {
			check(db.Delete(&inbound).Error)
			check(db.Model(&wizardAdmin).Update("allowed_inbound_ids", fmt.Sprintf("[%d]", added.Id)).Error)
		})
		check(db.Model(&wizardAdmin).Update("allowed_inbound_ids", fmt.Sprintf("[%d,%d]", added.Id, inbound.Id)).Error)
		path := fmt.Sprintf("/panel/api/inbounds/%d/wireguardPeers", inbound.Id)
		peer := service.WireGuardPeer{
			PublicKey:  base64.StdEncoding.EncodeToString(make([]byte, 32)),
			AllowedIPs: []string{"10.0.0.2/32"},
			Package:    &service.ClientPreset{VolumeGB: 999, Days: 999},
		}
		body, err := json.Marshal(gin.H{"original": inbound.Settings, "peers": []service.WireGuardPeer{peer}})
		check(err)
		if response := request("POST", path, string(body), oneCookie); response.Code != http.StatusForbidden {
			t.Fatalf("unassigned administrator could edit WireGuard peers: %s", response.Body.String())
		}
		if response := request("POST", path, string(body), wizardCookie); !strings.Contains(response.Body.String(), service.ErrClientPresetRequired.Error()) {
			t.Fatal("unconfigured WireGuard package was accepted: ", response.Body.String())
		}
		peer.Package = &service.ClientPreset{VolumeGB: 7, Days: 14}
		body, err = json.Marshal(gin.H{"original": inbound.Settings, "peers": []service.WireGuardPeer{peer}})
		check(err)
		if response := request("POST", path, string(body), login(wizardAdmin.Id)); !strings.Contains(response.Body.String(), `"success":true`) {
			t.Fatal(response.Body.String())
		}
		check(db.First(&inbound, inbound.Id).Error)
		var saved struct {
			Peers []service.WireGuardPeer
		}
		check(json.Unmarshal([]byte(inbound.Settings), &saved))
		if len(saved.Peers) != 1 || saved.Peers[0].Package == nil ||
			saved.Peers[0].Package.VolumeGB != 7 || saved.Peers[0].Package.Days != 14 {
			t.Fatal("selected WireGuard package was not enforced")
		}
		peer = saved.Peers[0]
		peer.Package = &service.ClientPreset{VolumeGB: 30, Days: 30}
		body, err = json.Marshal(gin.H{"original": inbound.Settings, "peers": []service.WireGuardPeer{peer}})
		check(err)
		if response := request("POST", path, string(body), wizardCookie); !strings.Contains(response.Body.String(), `"success":true`) {
			t.Fatal("the admin could not change the WireGuard plan: ", response.Body.String())
		}
		check(db.First(&inbound, inbound.Id).Error)
		check(json.Unmarshal([]byte(inbound.Settings), &saved))
		if plan := saved.Peers[0].Package; plan == nil || plan.VolumeGB != 30 || plan.Days != 30 {
			t.Fatalf("the new WireGuard plan was not saved: %+v", plan)
		}
	})
	w = request("GET", "/panel/api/admins", "", rootCookie)
	if strings.Contains(w.Body.String(), wizardAdmin.AdminBotToken) {
		t.Fatal("admin response exposes bot token")
	}
	wizardPath := fmt.Sprintf("/panel/api/admins/%d", wizardAdmin.Id)
	inactive := xray.ClientTraffic{InboundId: added.Id, CreatorAdminID: wizardAdmin.Id, Email: "inactive@example", Total: 30 << 30}
	check(db.Create(&inactive).Error)
	online, err := adminOnlineCounts(db, []string{"wizard@example", "wizard@example", "inactive@example", "missing@example"})
	check(err)
	if len(online) != 1 || online[wizardAdmin.Id] != 1 {
		t.Fatal("online clients were counted for the wrong administrator: ", online)
	}
	check(db.Model(&inactive).Update("all_time", 100).Error)
	w = request("GET", wizardPath+"/info", "", rootCookie)
	if !strings.Contains(w.Body.String(), `"active":1`) || !strings.Contains(w.Body.String(), `"inactive":1`) ||
		!strings.Contains(w.Body.String(), `"bytes":32212254720,"days":30`) {
		t.Fatal("administrator quota or activity summary is incorrect: ", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"expired":0`) {
		t.Fatal("disabled client counted as expired", w.Body.String())
	}
	check(db.Model(&inactive).Update("expiry_time", time.Now().UnixMilli()-1000).Error)
	w = request("GET", wizardPath+"/info", "", rootCookie)
	if !strings.Contains(w.Body.String(), `"expired":1`) {
		t.Fatal("missing expired client", w.Body.String())
	}
	check(db.Model(&inactive).Update("expiry_time", 0).Error)
	start := time.Now().UnixMilli()
	shared := model.SharedClient{ID: "report-plan", OwnerID: wizardAdmin.Id, Name: "shared",
		Total: 7 << 30, CreatedAt: start, ExpiryTime: start + 14*86400000}
	check(db.Create(&shared).Error)
	sharedConnection := xray.ClientTraffic{InboundId: added.Id, CreatorAdminID: wizardAdmin.Id,
		SharedClientID: shared.ID, Email: "report-shared@example", Enable: true}
	check(db.Create(&sharedConnection).Error)
	w = request("GET", wizardPath+"/info", "", rootCookie)
	if !strings.Contains(w.Body.String(), `"bytes":7516192768,"days":14`) ||
		!strings.Contains(w.Body.String(), `"new":1,"renewed":0,"deleted":0`) ||
		strings.Contains(w.Body.String(), `"bytes":0`) {
		t.Fatal("administrator report did not use the shared account plan: ", w.Body.String())
	}
	check(db.Model(&xray.ClientTraffic{}).Where("email = ?", "wizard@example").Update("shared_client_id", shared.ID).Error)
	check(db.Model(&shared).Updates(map[string]any{"up": 100, "down": 200, "total": 300}).Error)
	check(db.Model(&sharedConnection).Updates(map[string]any{"up": 100, "enable": false}).Error)
	sharedReset := fmt.Sprintf("/panel/api/inbounds/%d/resetClientTraffic/wizard%%40example", added.Id)
	w = request("POST", sharedReset, "", oneCookie)
	if strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("another admin reset the account")
	}
	editClient.Set("packageGB", "30")
	editClient.Set("packageDays", "30")
	w = request("POST", updateWizardClient, editClient.Encode(), wizardCookie)
	check(db.First(&shared).Error)
	if !strings.Contains(w.Body.String(), `"success":true`) || shared.Total != 30<<30 ||
		shared.ExpiryTime-shared.ValidityStart != 30*86400000 || shared.Up+shared.Down != 300 {
		t.Fatalf("shared plan edit failed: %+v %s", shared, w.Body.String())
	}
	checkPlanRenewals := func(gb, days, want int64) {
		t.Helper()
		var count int64
		check(db.Raw(`SELECT COALESCE(SUM(r.renewed), 0) FROM admin_plan_report r
			JOIN users u ON u.id = r.admin_id AND u.period_started_at = r.period_started_at
			WHERE r.admin_id = ? AND r.bytes = ? AND r.days = ?`, wizardAdmin.Id, gb<<30, days).Scan(&count).Error)
		if count != want {
			t.Fatalf("%d GB / %d days: got %d renewals, want %d", gb, days, count, want)
		}
	}
	checkPlanRenewals(30, 30, 1)
	checkPlanRenewals(7, 14, 0)
	expiry := shared.ExpiryTime
	w = request("POST", sharedReset, "", wizardCookie)
	check(db.First(&shared).Error)
	check(db.First(&sharedConnection).Error)
	if !strings.Contains(w.Body.String(), `"success":true`) || shared.Up+shared.Down != 0 ||
		shared.ExpiryTime != expiry || sharedConnection.Up != 0 || !sharedConnection.Enable {
		t.Fatalf("shared reset failed: %+v %+v %s", shared, sharedConnection, w.Body.String())
	}
	check(db.Model(&xray.ClientTraffic{}).Where("email = ?", "wizard@example").Update("shared_client_id", "").Error)
	check(db.Delete(&sharedConnection).Error)
	check(db.Delete(&shared).Error)
	w = request("POST", wizardPath+"/reset", "", rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	check(db.Model(&inactive).Update("all_time", 140).Error)
	check(db.Delete(&inactive).Error)
	w = request("GET", wizardPath+"/info", "", rootCookie)
	if !strings.Contains(w.Body.String(), `"periodDeletedBytes":40`) || !strings.Contains(w.Body.String(), `"periodBytes":40`) ||
		!strings.Contains(w.Body.String(), `"deleted":1,"deletedUsage":140`) {
		t.Fatal("deleted usage includes traffic outside the period or is incorrectly attributed: ", w.Body.String())
	}
	w = request("POST", wizardPath+"/reset", "", rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	w = request("GET", wizardPath+"/info", "", rootCookie)
	if !strings.Contains(w.Body.String(), `"periodDeletedBytes":0`) ||
		strings.Contains(w.Body.String(), `"deleted":1`) {
		t.Fatal("deleted usage survived period reset: ", w.Body.String())
	}
	editClient.Set("packageGB", "7")
	editClient.Set("packageDays", "30")
	w = request("POST", updateWizardClient, editClient.Encode(), wizardCookie)
	if !strings.Contains(w.Body.String(), service.ErrClientPresetRequired.Error()) {
		t.Fatal("unconfigured client plan was accepted: ", w.Body.String())
	}
	editClient.Set("packageDays", "14")
	w = request("POST", updateWizardClient, editClient.Encode(), wizardCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("configured client plan could not be applied: ", w.Body.String())
	}
	checkPlanRenewals(7, 14, 1)
	checkPlanRenewals(30, 30, 0)
	w = request("POST", updateWizardClient, editClient.Encode(), wizardCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	checkPlanRenewals(7, 14, 1)
	inbounds := &service.InboundService{}
	traffic, updatedClient, err := inbounds.GetClientByEmail("wizard@example")
	check(err)
	const planDuration = 14 * 86400000
	if updatedClient.TotalGB != 7<<30 || traffic.Total != 7<<30 ||
		traffic.ExpiryTime-traffic.ValidityStart != planDuration || updatedClient.ExpiryTime != traffic.ExpiryTime {
		t.Fatalf("the new plan was not applied to the client and its traffic: %+v", traffic)
	}

	check(db.Model(traffic).Updates(map[string]any{"up": 100, "down": 200, "enable": false}).Error)
	resetPath := fmt.Sprintf("/panel/api/inbounds/%d/resetClientTraffic/wizard%%40example", added.Id)
	w = request("POST", resetPath, "", wizardCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("the admin could not reset traffic: ", w.Body.String())
	}
	var resetTraffic xray.ClientTraffic
	check(db.First(&resetTraffic, traffic.Id).Error)
	if resetTraffic.Up != 0 || resetTraffic.Down != 0 || !resetTraffic.Enable ||
		resetTraffic.ExpiryTime != traffic.ExpiryTime || resetTraffic.ValidityStart != traffic.ValidityStart ||
		resetTraffic.DebtPeriods != traffic.DebtPeriods {
		t.Fatalf("unexpected traffic after reset: %+v", resetTraffic)
	}

	renewPath := fmt.Sprintf("/panel/api/inbounds/%d/renewClient/wizard%%40example", added.Id)
	w = request("POST", renewPath, fmt.Sprintf("expectedStart=%d", traffic.ValidityStart), wizardCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("the admin could not renew the client: ", w.Body.String())
	}
	var renewed xray.ClientTraffic
	check(db.First(&renewed, traffic.Id).Error)
	if renewed.ValidityStart <= traffic.ValidityStart || renewed.ExpiryTime-renewed.ValidityStart != planDuration ||
		renewed.Total != traffic.Total || renewed.DebtPeriods != traffic.DebtPeriods+1 {
		t.Fatalf("unexpected traffic after renewal: %+v", renewed)
	}
	w = request("GET", wizardPath, "", rootCookie)
	if !strings.Contains(w.Body.String(), `"telegramId":"54321"`) || strings.Contains(w.Body.String(), wizardAdmin.AdminBotToken) {
		t.Fatal("edit data is incomplete or exposes the bot token")
	}
	editForm := url.Values{
		"username": {"renamed-admin"}, "telegramId": {"98765"},
		"inboundIds": {fmt.Sprint(in2.Id)}, "clientPolicy": {"custom"},
	}
	w = request("POST", wizardPath+"/edit", editForm.Encode(), rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	var edited model.User
	check(db.First(&edited, wizardAdmin.Id).Error)
	if edited.Username != "renamed-admin" || edited.AdminTelegramID != 98765 ||
		edited.AdminBotToken != wizardAdmin.AdminBotToken || edited.Password != wizardAdmin.Password ||
		edited.ClientPolicy != "custom" || len(edited.AllowedInboundIDs) != 1 || edited.AllowedInboundIDs[0] != in2.Id {
		t.Fatal("administrator settings were not updated correctly")
	}
	editForm.Set("removeBot", "true")
	w = request("POST", wizardPath+"/edit", editForm.Encode(), rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	check(db.First(&edited, wizardAdmin.Id).Error)
	if edited.AdminBotToken != "" || edited.AdminTelegramID != 0 {
		t.Fatal("administrator bot was not disconnected")
	}
	wizardAdmin.Username = edited.Username
	w = request("POST", fmt.Sprintf("/panel/api/admins/%d/delete", root.Id), "mode=purge", rootCookie)
	if strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("super administrator was deletable")
	}
	w = request("POST", fmt.Sprintf("/panel/api/admins/%d/delete", wizardAdmin.Id), "mode=account", rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	if w := request("GET", "/panel/api/me", "", wizardCookie); w.Code != http.StatusNotFound {
		t.Fatal("deleted administrator session remained active")
	}
	w = request("GET", "/panel/api/admins", "", rootCookie)
	if strings.Contains(w.Body.String(), wizardAdmin.Username) {
		t.Fatal("deleted administrator remains in the list")
	}
	check(db.Unscoped().First(&wizardAdmin, wizardAdmin.Id).Error)
	if !wizardAdmin.DeletedAt.Valid || wizardAdmin.AdminBotToken != "" {
		t.Fatal("account history or credential revocation was not preserved correctly")
	}
	w = request("POST", fmt.Sprintf("/panel/api/admins/%d/delete", one.Id), "mode=purge", rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	var purged int64
	check(db.Unscoped().Model(&model.User{}).Where("id = ?", one.Id).Count(&purged).Error)
	if purged != 0 {
		t.Fatal("permanently deleted account remains in the database")
	}
	for _, email := range []string{"one@example", "new@example"} {
		check(db.Model(&xray.ClientTraffic{}).Where("email = ?", email).Count(&purged).Error)
		if purged != 0 {
			t.Fatal("permanently deleted client traffic remains: ", email)
		}
	}
	_, keptClient, err := (&service.InboundService{}).GetClientByEmail("wizard@example")
	check(err)
	if keptClient == nil {
		t.Fatal("client of another administrator on a shared inbound was removed")
	}
	const presetsPath = "/panel/setting/clientPresets"
	w = request("POST", presetsPath, `{"presets":[{"volumeGB":10,"days":30},{"volumeGB":5,"days":30}]}`, rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal(w.Body.String())
	}
	w = request("POST", presetsPath, `{"presets":[{"volumeGB":0,"days":30}]}`, rootCookie)
	if strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("invalid preset was accepted")
	}
	w = request("POST", presetsPath, `{"presets":[{"volumeGB":40,"days":30},{"volumeGB":40,"days":30}]}`, rootCookie)
	if strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("duplicate preset was accepted")
	}
	w = request("GET", presetsPath, "", rootCookie)
	if !strings.Contains(w.Body.String(), `"obj":[{"volumeGB":5,"days":30},{"volumeGB":10,"days":30}]`) {
		t.Fatal("presets were not preserved: ", w.Body.String())
	}
	w = request("POST", presetsPath, `{"presets":[]}`, rootCookie)
	if !strings.Contains(w.Body.String(), `"success":true`) {
		t.Fatal("could not remove presets: ", w.Body.String())
	}
}
