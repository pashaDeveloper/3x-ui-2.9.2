package controller

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
	"github.com/mhsanaei/3x-ui/v2/web/session"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func ownedEmails(c *gin.Context) (map[string]bool, error) {
	var emails []string
	user := session.GetLoginUser(c)
	err := database.GetDB().Model(&xray.ClientTraffic{}).Select("client_traffics.email").
		Joins("JOIN inbounds ON inbounds.id = client_traffics.inbound_id").
		Where("(inbounds.user_id = ? OR inbounds.id IN ?) AND (client_traffics.creator_admin_id = ? OR (COALESCE(client_traffics.creator_admin_id, 0) = 0 AND inbounds.user_id = ?))",
			user.Id, user.AllowedInboundIDs, user.Id, user.Id).Scan(&emails).Error
	result := make(map[string]bool, len(emails))
	for _, email := range emails {
		result[email] = true
	}
	return result, err
}

// Validate every resource identifier, including form/JSON IDs that can override
// a route ID during binding. Unknown operations fail closed for delegated admins.
func inboundOwnership(c *gin.Context) {
	u := session.GetLoginUser(c)
	if u == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	if u.IsSuperuser {
		c.Next()
		return
	}
	deny := func() { c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "msg": "Access denied"}) }
	path := c.FullPath()
	operation := path[strings.LastIndex(path, "/")+1:]
	if u.ClientPolicy != "" && (operation == "add" || operation == "import") {
		deny()
		return
	}
	if strings.Contains(path, "/updateClientTraffic/") || strings.HasSuffix(path, "/resetAllTraffics") {
		deny()
		return
	}
	if operation == "list" || operation == "onlines" || operation == "lastOnline" || operation == "add" || operation == "import" || operation == "sharedClient" {
		c.Next()
		return
	}
	if strings.Contains(path, "/getClientTrafficsById/") {
		c.Next()
		return
	} // Result is filtered in the handler.
	ids := []int{}
	if raw := c.Param("id"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			deny()
			return
		}
		ids = append(ids, id)
	}
	if strings.Contains(path, "/addClient") || strings.Contains(path, "/updateClient/") || strings.Contains(path, "/update/") {
		var body struct {
			Id int `json:"id"`
		}
		if strings.Contains(c.ContentType(), "json") {
			data, err := io.ReadAll(io.LimitReader(c.Request.Body, 8<<20))
			if err != nil {
				deny()
				return
			}
			c.Request.Body = io.NopCloser(bytes.NewReader(data))
			if json.Unmarshal(data, &body) != nil {
				deny()
				return
			}
		} else {
			body.Id, _ = strconv.Atoi(c.PostForm("id"))
		}
		if body.Id <= 0 {
			deny()
			return
		}
		if len(ids) != 0 && ids[0] != body.Id {
			deny()
			return
		}
		ids = append(ids, body.Id)
	}
	if email := c.Param("email"); email != "" {
		var traffic xray.ClientTraffic
		var inbound model.Inbound
		if database.GetDB().Where("email = ?", email).First(&traffic).Error != nil ||
			database.GetDB().First(&inbound, traffic.InboundId).Error != nil ||
			!u.CanManageClient(inbound, traffic) || (len(ids) != 0 && ids[0] != traffic.InboundId) {
			deny()
			return
		}
		ids = append(ids, traffic.InboundId)
	}
	if len(ids) == 0 {
		deny()
		return
	}
	clientOperation := strings.Contains(path, "/addClient") || strings.Contains(path, "/updateClient/") ||
		strings.Contains(path, "/delClient/") || strings.Contains(path, "/delClientByEmail/") ||
		strings.Contains(path, "/getClientTraffics/") || strings.Contains(path, "/clientIps/") ||
		strings.Contains(path, "/clearClientIps/") || strings.Contains(path, "/resetClientTraffic/") ||
		strings.Contains(path, "/renewClient/") || strings.Contains(path, "/settleClientDebt/") ||
		strings.Contains(path, "/get/") || operation == "wireguardPeers"
	if u.ClientPolicy != "" && !clientOperation {
		deny()
		return
	}
	for _, id := range ids {
		var inbound model.Inbound
		if database.GetDB().Preload("ClientStats").First(&inbound, id).Error != nil ||
			(inbound.UserId != u.Id && (!clientOperation || !u.CanAccessInbound(inbound))) {
			deny()
			return
		}
		if clientID := c.Param("clientId"); clientID != "" {
			if !canManageClientID(*u, &inbound, clientID) {
				deny()
				return
			}
		} else if !clientOperation {
			hidden, err := service.FilterInboundClients(&inbound, *u)
			if err != nil || hidden {
				deny()
				return
			}
		}
	}
	c.Next()
}

func canManageClientID(user model.User, inbound *model.Inbound, id string) bool {
	clients, err := (&service.InboundService{}).GetClients(inbound)
	if err != nil {
		return false
	}
	traffic := make(map[string]xray.ClientTraffic, len(inbound.ClientStats))
	for _, stat := range inbound.ClientStats {
		traffic[strings.ToLower(stat.Email)] = stat
	}
	found := false
	for _, client := range clients {
		if inbound.ClientID(client) != id {
			continue
		}
		if !user.CanManageClient(*inbound, traffic[strings.ToLower(client.Email)]) {
			return false
		}
		found = true
	}
	return found
}
