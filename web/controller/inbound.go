package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
	"github.com/mhsanaei/3x-ui/v2/web/session"
	"github.com/mhsanaei/3x-ui/v2/web/websocket"

	"github.com/gin-gonic/gin"
)

// InboundController handles HTTP requests related to Xray inbounds management.
type InboundController struct {
	inboundService service.InboundService
	xrayService    service.XrayService
}

// NewInboundController creates a new InboundController and sets up its routes.
func NewInboundController(g *gin.RouterGroup) *InboundController {
	a := &InboundController{}
	a.initRouter(g)
	return a
}

// initRouter initializes the routes for inbound-related operations.
func (a *InboundController) initRouter(g *gin.RouterGroup) {

	g.GET("/list", a.getInbounds)
	g.GET("/get/:id", a.getInbound)
	g.GET("/getClientTraffics/:email", a.getClientTraffics)
	g.GET("/getClientTrafficsById/:id", a.getClientTrafficsById)

	g.POST("/add", a.addInbound)
	g.POST("/del/:id", a.delInbound)
	g.POST("/update/:id", a.updateInbound)
	g.POST("/clientIps/:email", a.getClientIps)
	g.POST("/clearClientIps/:email", a.clearClientIps)
	g.POST("/addClient", a.addInboundClient)
	g.POST("/sharedClient", a.addSharedClient)
	g.POST("/:id/wireguardPeers", a.saveWireGuardPeers)
	g.POST("/:id/delClient/:clientId", a.delInboundClient)
	g.POST("/updateClient/:clientId", a.updateInboundClient)
	g.POST("/:id/resetClientTraffic/:email", a.resetClientTraffic)
	g.POST("/:id/renewClient/:email", a.renewClient)
	g.POST("/:id/settleClientDebt/:email", a.settleClientDebt)
	g.POST("/resetAllTraffics", a.resetAllTraffics)
	g.POST("/resetAllClientTraffics/:id", a.resetAllClientTraffics)
	g.POST("/delDepletedClients/:id", a.delDepletedClients)
	g.POST("/import", a.importInbound)
	g.POST("/onlines", a.onlines)
	g.POST("/lastOnline", a.lastOnline)
	g.POST("/updateClientTraffic/:email", a.updateClientTraffic)
	g.POST("/:id/delClientByEmail/:email", a.delInboundClientByEmail)
}

func (a *InboundController) addSharedClient(c *gin.Context) {
	var request service.SharedClientRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		jsonObj(c, nil, err)
		return
	}
	links, err := service.CreateSharedClient(session.GetLoginUser(c).Id, request)
	jsonObj(c, links, err)
}

func (a *InboundController) saveWireGuardPeers(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		jsonObj(c, nil, fmt.Errorf("invalid inbound ID"))
		return
	}
	var form struct {
		Original string                  `json:"original"`
		Peers    []service.WireGuardPeer `json:"peers"`
	}
	if err := c.ShouldBindJSON(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if session.GetLoginUser(c).UsesClientPresets() {
		var existing struct {
			Peers []service.WireGuardPeer `json:"peers"`
		}
		if err := json.Unmarshal([]byte(form.Original), &existing); err != nil {
			jsonObj(c, nil, err)
			return
		}
		plans := make(map[string]*service.ClientPreset, len(existing.Peers))
		for _, peer := range existing.Peers {
			plans[peer.PublicKey] = peer.Package
		}
		for i := range form.Peers {
			plan, exists := plans[form.Peers[i].PublicKey]
			requested := form.Peers[i].Package
			switch {
			case requested == nil && !exists:
				jsonObj(c, nil, service.ErrClientPresetRequired)
				return
			case requested != nil && (plan == nil || requested.VolumeGB != plan.VolumeGB || requested.Days != plan.Days):
				selected, err := (&service.SettingService{}).ResolveClientPreset(requested.VolumeGB, requested.Days)
				if err != nil {
					jsonObj(c, nil, err)
					return
				}
				plan = &selected
			}
			form.Peers[i].Package = plan
		}
	}
	jsonObj(c, nil, service.UpdateAdminWireGuardPeers(id, form.Original, form.Peers, *session.GetLoginUser(c)))
}

// getInbounds retrieves the list of inbounds for the logged-in user.
func (a *InboundController) getInbounds(c *gin.Context) {
	user := session.GetLoginUser(c)
	inbounds, err := a.inboundService.GetInbounds(user.Id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.obtain"), err)
		return
	}
	if user.IsSuperuser {
		for _, inbound := range inbounds {
			if err := service.SetClientVisibility(inbound, *user); err != nil {
				jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.obtain"), err)
				return
			}
		}
	}
	jsonObj(c, inbounds, nil)
}

// getInbound retrieves a specific inbound by its ID.
func (a *InboundController) getInbound(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return
	}
	inbound, err := a.inboundService.GetInboundForAdmin(id, *session.GetLoginUser(c))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.obtain"), err)
		return
	}
	jsonObj(c, inbound, nil)
}

// getClientTraffics retrieves client traffic information by email.
func (a *InboundController) getClientTraffics(c *gin.Context) {
	email := c.Param("email")
	clientTraffics, err := a.inboundService.GetClientTrafficByEmail(email)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.trafficGetError"), err)
		return
	}
	jsonObj(c, clientTraffics, nil)
}

// getClientTrafficsById retrieves client traffic information by inbound ID.
func (a *InboundController) getClientTrafficsById(c *gin.Context) {
	id := c.Param("id")
	clientTraffics, err := a.inboundService.GetClientTrafficByID(id)
	if user := session.GetLoginUser(c); !user.IsSuperuser && err == nil {
		allowed, e := ownedEmails(c)
		if e != nil {
			jsonObj(c, nil, e)
			return
		}
		filtered := clientTraffics[:0]
		for _, traffic := range clientTraffics {
			if allowed[traffic.Email] {
				filtered = append(filtered, traffic)
			}
		}
		clientTraffics = filtered
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.trafficGetError"), err)
		return
	}
	jsonObj(c, clientTraffics, nil)
}

// addInbound creates a new inbound configuration.
func (a *InboundController) addInbound(c *gin.Context) {
	inbound := &model.Inbound{}
	err := c.ShouldBind(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundCreateSuccess"), err)
		return
	}
	user := session.GetLoginUser(c)
	inbound.Id = 0
	inbound.ClientStats = nil
	inbound.UserId = user.Id
	if inbound.Listen == "" || inbound.Listen == "0.0.0.0" || inbound.Listen == "::" || inbound.Listen == "::0" {
		inbound.Tag = fmt.Sprintf("inbound-%v", inbound.Port)
	} else {
		inbound.Tag = fmt.Sprintf("inbound-%v:%v", inbound.Listen, inbound.Port)
	}

	inbound, needRestart, err := a.inboundService.AddInbound(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundCreateSuccess"), inbound, nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	// Broadcast inbounds update via WebSocket
	inbounds, _ := a.inboundService.GetInbounds(user.Id)
	websocket.BroadcastInbounds(inbounds)
}

// delInbound deletes an inbound configuration by its ID.
func (a *InboundController) delInbound(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundDeleteSuccess"), err)
		return
	}
	needRestart, err := a.inboundService.DelInbound(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundDeleteSuccess"), id, nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	// Broadcast inbounds update via WebSocket
	user := session.GetLoginUser(c)
	inbounds, _ := a.inboundService.GetInbounds(user.Id)
	websocket.BroadcastInbounds(inbounds)
}

// updateInbound updates an existing inbound configuration.
func (a *InboundController) updateInbound(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}
	inbound := &model.Inbound{
		Id: id,
	}
	err = c.ShouldBind(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}
	inbound, needRestart, err := a.inboundService.UpdateInbound(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), inbound, nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	// Broadcast inbounds update via WebSocket
	user := session.GetLoginUser(c)
	inbounds, _ := a.inboundService.GetInbounds(user.Id)
	websocket.BroadcastInbounds(inbounds)
}

// getClientIps retrieves the IP addresses associated with a client by email.
func (a *InboundController) getClientIps(c *gin.Context) {
	email := c.Param("email")

	ips, err := a.inboundService.GetInboundClientIps(email)
	if err != nil || ips == "" {
		jsonObj(c, "No IP Record", nil)
		return
	}

	// Prefer returning a normalized string list for consistent UI rendering
	type ipWithTimestamp struct {
		IP        string `json:"ip"`
		Timestamp int64  `json:"timestamp"`
	}

	var ipsWithTime []ipWithTimestamp
	if err := json.Unmarshal([]byte(ips), &ipsWithTime); err == nil && len(ipsWithTime) > 0 {
		formatted := make([]string, 0, len(ipsWithTime))
		for _, item := range ipsWithTime {
			if item.IP == "" {
				continue
			}
			if item.Timestamp > 0 {
				ts := time.Unix(item.Timestamp, 0).Local().Format("2006-01-02 15:04:05")
				formatted = append(formatted, fmt.Sprintf("%s (%s)", item.IP, ts))
				continue
			}
			formatted = append(formatted, item.IP)
		}
		jsonObj(c, formatted, nil)
		return
	}

	var oldIps []string
	if err := json.Unmarshal([]byte(ips), &oldIps); err == nil && len(oldIps) > 0 {
		jsonObj(c, oldIps, nil)
		return
	}

	// If parsing fails, return as string
	jsonObj(c, ips, nil)
}

// clearClientIps clears the IP addresses for a client by email.
func (a *InboundController) clearClientIps(c *gin.Context) {
	email := c.Param("email")

	err := a.inboundService.ClearClientIps(email)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.updateSuccess"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.logCleanSuccess"), nil)
}

// addInboundClient adds a new client to an existing inbound.
func (a *InboundController) addInboundClient(c *gin.Context) {
	var form struct {
		model.Inbound
		PackageGB   int64 `json:"packageGB" form:"packageGB"`
		PackageDays int   `json:"packageDays" form:"packageDays"`
	}
	err := c.ShouldBind(&form)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}

	data := &form.Inbound
	if session.GetLoginUser(c).UsesClientPresets() {
		preset, err := (&service.SettingService{}).ResolveClientPreset(form.PackageGB, form.PackageDays)
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
		expiry := time.Now().Add(time.Duration(preset.Days) * 24 * time.Hour).UnixMilli()
		if err := applyClientDefaults(data, preset.VolumeGB<<30, expiry, 0); err != nil {
			jsonObj(c, nil, err)
			return
		}
	}
	needRestart, err := a.inboundService.AddInboundClient(data, session.GetLoginUser(c).Id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientAddSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// delInboundClient deletes a client from an inbound by inbound ID and client ID.
func (a *InboundController) delInboundClient(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}
	clientId := c.Param("clientId")

	needRestart, err := a.inboundService.DelInboundClient(id, clientId)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientDeleteSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// updateInboundClient updates a client's configuration in an inbound.
func (a *InboundController) updateInboundClient(c *gin.Context) {
	clientId := c.Param("clientId")

	var form struct {
		model.Inbound
		PackageGB   *int64 `json:"packageGB" form:"packageGB"`
		PackageDays *int   `json:"packageDays" form:"packageDays"`
	}
	err := c.ShouldBind(&form)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}

	inbound := &form.Inbound
	var plan *service.ClientPreset
	if session.GetLoginUser(c).UsesClientPresets() || form.PackageGB != nil || form.PackageDays != nil {
		switch {
		case form.PackageGB == nil && form.PackageDays == nil:
			err = a.preserveClientLimits(inbound, clientId)
		case form.PackageGB == nil || form.PackageDays == nil:
			err = service.ErrClientPresetRequired
		default:
			var selected service.ClientPreset
			selected, err = (&service.SettingService{}).ResolveClientPreset(*form.PackageGB, *form.PackageDays)
			plan = &selected
		}
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
	}
	var needRestart bool
	if plan != nil {
		start := time.Now()
		if err := applyClientDefaults(inbound, plan.VolumeGB<<30, start.Add(time.Duration(plan.Days)*24*time.Hour).UnixMilli(), 0); err != nil {
			jsonObj(c, nil, err)
			return
		}
		needRestart, err = a.inboundService.UpdateInboundClientPlan(inbound, clientId, start.UnixMilli())
	} else {
		needRestart, err = a.inboundService.UpdateInboundClient(inbound, clientId)
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientUpdateSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

func applyClientDefaults(inbound *model.Inbound, total, expiry int64, reset int) error {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return err
	}
	var clients []map[string]json.RawMessage
	if err := json.Unmarshal(settings["clients"], &clients); err != nil || len(clients) == 0 {
		return fmt.Errorf("invalid client settings")
	}
	for _, client := range clients {
		if client == nil {
			return fmt.Errorf("invalid client settings")
		}
		client["totalGB"] = json.RawMessage(strconv.FormatInt(total, 10))
		client["expiryTime"] = json.RawMessage(strconv.FormatInt(expiry, 10))
		client["reset"] = json.RawMessage(strconv.Itoa(reset))
	}
	settings["clients"], _ = json.Marshal(clients)
	data, err := json.Marshal(settings)
	inbound.Settings = string(data)
	return err
}

func (a *InboundController) preserveClientLimits(data *model.Inbound, clientID string) error {
	original, err := a.inboundService.GetInbound(data.Id)
	if err != nil {
		return err
	}
	clients, err := a.inboundService.GetClients(original)
	if err != nil {
		return err
	}
	for _, client := range clients {
		if original.ClientID(client) == clientID {
			return applyClientDefaults(data, client.TotalGB, client.ExpiryTime, client.Reset)
		}
	}
	return fmt.Errorf("client not found")
}

// resetClientTraffic resets the traffic counter for a specific client in an inbound.
func (a *InboundController) resetClientTraffic(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}
	email := c.Param("email")

	needRestart, err := a.inboundService.ResetClientTraffic(id, email)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.resetInboundClientTrafficSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

func (a *InboundController) renewClient(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		jsonObj(c, nil, fmt.Errorf("invalid inbound ID"))
		return
	}
	var form struct {
		ExpectedStart *int64 `json:"expectedStart" form:"expectedStart" binding:"required"`
	}
	if err := c.ShouldBind(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	err = a.inboundService.RenewClient(id, c.Param("email"), *form.ExpectedStart)
	if err == nil {
		a.xrayService.SetToNeedRestart()
	}
	writeClientDebtResult(c, "clientDebt.renewed", err)
}

func (a *InboundController) settleClientDebt(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		jsonObj(c, nil, fmt.Errorf("invalid inbound ID"))
		return
	}
	var form struct {
		Owed int `json:"owed" form:"owed" binding:"required,min=1"`
		Paid int `json:"paid" form:"paid" binding:"required,min=1,ltefield=Owed"`
	}
	if err := c.ShouldBind(&form); err != nil {
		jsonObj(c, nil, err)
		return
	}
	err = a.inboundService.SettleClientDebt(id, c.Param("email"), form.Owed, form.Paid)
	writeClientDebtResult(c, "clientDebt.settled", err)
}

func writeClientDebtResult(c *gin.Context, message string, err error) {
	if errors.Is(err, service.ErrClientDebtChanged) {
		err = errors.New(I18nWeb(c, "clientDebt.changed"))
	}
	jsonMsg(c, I18nWeb(c, message), err)
}

// resetAllTraffics resets all traffic counters across all inbounds.
func (a *InboundController) resetAllTraffics(c *gin.Context) {
	err := a.inboundService.ResetAllTraffics()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	} else {
		a.xrayService.SetToNeedRestart()
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.resetAllTrafficSuccess"), nil)
}

// resetAllClientTraffics resets traffic counters for all clients in a specific inbound.
func (a *InboundController) resetAllClientTraffics(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}

	err = a.inboundService.ResetAllClientTraffics(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	} else {
		a.xrayService.SetToNeedRestart()
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.resetAllClientTrafficSuccess"), nil)
}

// importInbound imports an inbound configuration from provided data.
func (a *InboundController) importInbound(c *gin.Context) {
	inbound := &model.Inbound{}
	err := json.Unmarshal([]byte(c.PostForm("data")), inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	user := session.GetLoginUser(c)
	inbound.Id = 0
	inbound.UserId = user.Id
	if inbound.Listen == "" || inbound.Listen == "0.0.0.0" || inbound.Listen == "::" || inbound.Listen == "::0" {
		inbound.Tag = fmt.Sprintf("inbound-%v", inbound.Port)
	} else {
		inbound.Tag = fmt.Sprintf("inbound-%v:%v", inbound.Listen, inbound.Port)
	}

	needRestart := false
	inbound, needRestart, err = a.inboundService.ImportInbound(inbound)
	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundCreateSuccess"), inbound, err)
	if err == nil && needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// delDepletedClients deletes clients whose service expired at least 20 days ago.
func (a *InboundController) delDepletedClients(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}
	changed, err := a.inboundService.DelDepletedClients(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if changed {
		a.xrayService.SetToNeedRestart()
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.delDepletedClientsSuccess"), nil)
}

// onlines retrieves the list of currently online clients.
func (a *InboundController) onlines(c *gin.Context) {
	if c.Query("traffic") == "1" {
		sample := a.inboundService.GetOnlineTraffic()
		if !session.GetLoginUser(c).IsSuperuser {
			allowed, err := ownedEmails(c)
			if err != nil {
				jsonObj(c, nil, err)
				return
			}
			filtered := make(map[string]service.OnlineClientTraffic)
			for email, usage := range sample.Clients {
				if allowed[email] {
					filtered[email] = usage
				}
			}
			sample.Clients = filtered
		}
		jsonObj(c, sample, nil)
		return
	}
	clients := a.inboundService.GetOnlineClients()
	if !session.GetLoginUser(c).IsSuperuser {
		allowed, err := ownedEmails(c)
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
		filtered := make([]string, 0)
		for _, email := range clients {
			if allowed[email] {
				filtered = append(filtered, email)
			}
		}
		clients = filtered
	}
	jsonObj(c, clients, nil)
}

// lastOnline retrieves the last online timestamps for clients.
func (a *InboundController) lastOnline(c *gin.Context) {
	data, err := a.inboundService.GetClientsLastOnline()
	if !session.GetLoginUser(c).IsSuperuser && err == nil {
		allowed, e := ownedEmails(c)
		if e != nil {
			jsonObj(c, nil, e)
			return
		}
		for email := range data {
			if !allowed[email] {
				delete(data, email)
			}
		}
	}
	jsonObj(c, data, err)
}

// updateClientTraffic updates the traffic statistics for a client by email.
func (a *InboundController) updateClientTraffic(c *gin.Context) {
	email := c.Param("email")

	// Define the request structure for traffic update
	type TrafficUpdateRequest struct {
		Upload   int64 `json:"upload"`
		Download int64 `json:"download"`
	}

	var request TrafficUpdateRequest
	err := c.ShouldBindJSON(&request)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), err)
		return
	}

	err = a.inboundService.UpdateClientTrafficByEmail(email, request.Upload, request.Download)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientUpdateSuccess"), nil)
}

// delInboundClientByEmail deletes a client from an inbound by email address.
func (a *InboundController) delInboundClientByEmail(c *gin.Context) {
	inboundId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, "Invalid inbound ID", err)
		return
	}

	email := c.Param("email")
	needRestart, err := a.inboundService.DelInboundClientByEmail(inboundId, email)
	if err != nil {
		jsonMsg(c, "Failed to delete client by email", err)
		return
	}

	jsonMsg(c, "Client deleted successfully", nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}
