package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/util/crypto"
	"github.com/mhsanaei/3x-ui/v2/web/service"
	"github.com/mhsanaei/3x-ui/v2/web/session"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var adminBotTokenPattern = regexp.MustCompile(`^[1-9][0-9]{0,15}:[A-Za-z0-9_-]{20,100}$`)

const adminClientOwner = "COALESCE(NULLIF(c.creator_admin_id, 0), i.user_id)"

func adminOnlineCounts(db *gorm.DB, emails []string) (map[int]int64, error) {
	counts := make(map[int]int64)
	if len(emails) == 0 {
		return counts, nil
	}
	encoded, err := json.Marshal(emails)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		AdminID int
		Count   int64
	}
	err = db.Table("client_traffics c").
		Joins("JOIN inbounds i ON i.id = c.inbound_id").
		Where("c.enable AND c.email IN (SELECT value FROM json_each(?))", string(encoded)).
		Select(adminClientOwner + " AS admin_id, COUNT(*) AS count").
		Group("admin_id").Scan(&rows).Error
	for _, row := range rows {
		counts[row.AdminID] = row.Count
	}
	return counts, err
}

func requireSuperuser(c *gin.Context) {
	u := session.GetLoginUser(c)
	if u == nil || !u.IsSuperuser {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "msg": "Super administrator access required"})
		return
	}
	c.Next()
}

func registerAdminRoutes(g *gin.RouterGroup) {
	g.GET("/me", func(c *gin.Context) { jsonObj(c, session.GetLoginUser(c), nil) })
	admins := g.Group("/admins", requireSuperuser)
	admins.GET("", func(c *gin.Context) {
		var rows []struct {
			model.User
			CurrentClients int64 `json:"currentClients"`
			OnlineClients  int64 `json:"onlineClients"`
		}
		err := database.GetDB().Model(&model.User{}).Select("users.*, (SELECT COUNT(*) FROM client_traffics c JOIN inbounds i ON i.id = c.inbound_id WHERE " + adminClientOwner + " = users.id) AS current_clients").Where("users.deleted_at IS NULL").Order("users.id").Scan(&rows).Error
		if err == nil {
			var online map[int]int64
			online, err = adminOnlineCounts(database.GetDB(), (&service.InboundService{}).GetOnlineClients())
			for i := range rows {
				rows[i].OnlineClients = online[rows[i].Id]
			}
		}
		jsonObj(c, rows, err)
	})
	admins.GET("/:id/info", func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			jsonObj(c, nil, errors.New("Invalid administrator ID"))
			return
		}
		type volumeGroup struct {
			Bytes    int64 `json:"bytes"`
			Days     int64 `json:"days"`
			Active   int64 `json:"active"`
			Inactive int64 `json:"inactive"`
			Count    int64 `json:"count"`
			Debtors  int64 `json:"debtors"`
		}
		var admin model.User
		var online int64
		emails := (&service.InboundService{}).GetOnlineClients()
		groups := make([]volumeGroup, 0)
		err = database.GetDB().Transaction(func(tx *gorm.DB) error {
			if err := tx.First(&admin, id).Error; err != nil {
				return err
			}
			counts, err := adminOnlineCounts(tx, emails)
			if err != nil {
				return err
			}
			online = counts[id]
			return tx.Table("client_traffics c").
				Joins("JOIN inbounds i ON i.id = c.inbound_id").
				Joins("LEFT JOIN shared_clients sc ON sc.id = c.shared_client_id").
				Where(adminClientOwner+" = ?", id).
				Select(`COALESCE(sc.total, c.total, 0) AS bytes,
					CASE
						WHEN sc.created_at > 0 AND sc.expiry_time > sc.created_at
							THEN (sc.expiry_time - sc.created_at + 86399999) / 86400000
						WHEN c.validity_start > 0 AND c.expiry_time > c.validity_start
							THEN (c.expiry_time - c.validity_start + 86399999) / 86400000
						WHEN c.expiry_time < 0 THEN (-c.expiry_time + 86399999) / 86400000
						WHEN c.expiry_time > 0 AND json_valid(i.settings) THEN COALESCE((
							SELECT MAX(1, CAST(ROUND((c.expiry_time - json_extract(peer.value, '$.created_at')) / 86400000.0) AS INTEGER))
							FROM json_each(i.settings, '$.clients') peer
							WHERE peer.type = 'object' AND json_extract(peer.value, '$.email') = c.email
								AND json_extract(peer.value, '$.created_at') BETWEEN 1 AND c.expiry_time - 1
							LIMIT 1
						), 0)
						ELSE 0
					END AS days, COUNT(*) AS count,
					SUM(CASE WHEN c.enable THEN 1 ELSE 0 END) AS active,
					SUM(CASE WHEN c.enable THEN 0 ELSE 1 END) AS inactive,
					SUM(CASE WHEN c.debt_periods > 0 THEN 1 ELSE 0 END) AS debtors`).
				Group("bytes, days").Order("bytes, days").Scan(&groups).Error
		})
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
		var active, inactive, debtors int64
		for _, group := range groups {
			active += group.Active
			inactive += group.Inactive
			debtors += group.Debtors
		}
		jsonObj(c, gin.H{"admin": admin, "active": active, "inactive": inactive, "online": online, "debtors": debtors, "volumeGroups": groups}, nil)
	})
	admins.GET("/:id", func(c *gin.Context) {
		var admin model.User
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			jsonObj(c, nil, errors.New("Invalid administrator ID"))
			return
		}
		if err := database.GetDB().First(&admin, id).Error; err != nil {
			jsonObj(c, nil, err)
			return
		}
		telegramID := ""
		if admin.AdminTelegramID > 0 {
			telegramID = strconv.FormatInt(admin.AdminTelegramID, 10)
		}
		jsonObj(c, gin.H{"admin": admin, "botConfigured": admin.AdminBotToken != "", "telegramId": telegramID}, nil)
	})
	saveAdmin := func(c *gin.Context) {
		var form struct {
			Username     string `json:"username" form:"username"`
			Password     string `json:"password" form:"password"`
			BotToken     string `json:"botToken" form:"botToken"`
			TelegramID   string `json:"telegramId" form:"telegramId"`
			InboundIDs   []int  `json:"inboundIds" form:"inboundIds"`
			ClientPolicy string `json:"clientPolicy" form:"clientPolicy"`
			RemoveBot    bool   `json:"removeBot" form:"removeBot"`
		}
		var id int
		if raw := c.Param("id"); raw != "" {
			var err error
			id, err = strconv.Atoi(raw)
			if err != nil || id <= 0 {
				jsonObj(c, nil, errors.New("Invalid administrator ID"))
				return
			}
		}
		if err := c.ShouldBind(&form); err != nil {
			jsonObj(c, nil, err)
			return
		}
		form.Username = strings.TrimSpace(form.Username)
		if form.Username == "" || len(form.Username) > 64 ||
			((id == 0 || form.Password != "") && (len(form.Password) < 8 || len(form.Password) > 72)) {
			jsonObj(c, nil, errors.New("Username is required; password must contain 8–72 bytes"))
			return
		}
		if form.ClientPolicy != "" && form.ClientPolicy != "custom" && form.ClientPolicy != "defaults" {
			jsonObj(c, nil, errors.New("Invalid client policy"))
			return
		}
		form.BotToken = strings.TrimSpace(form.BotToken)
		var hash string
		if form.Password != "" {
			var err error
			hash, err = crypto.HashPasswordAsBcrypt(form.Password)
			if err != nil {
				jsonObj(c, nil, err)
				return
			}
		}
		u := model.User{
			Username: form.Username, Password: hash, PeriodStartedAt: time.Now().UnixMilli(),
			AdminBotToken: form.BotToken, AllowedInboundIDs: form.InboundIDs,
			ClientPolicy: form.ClientPolicy,
		}
		currentUser := session.GetLoginUser(c)
		db := database.GetDB().Session(&gorm.Session{Logger: logger.Discard})
		err := db.Transaction(func(tx *gorm.DB) error {
			var old model.User
			if id != 0 {
				if err := tx.First(&old, id).Error; err != nil {
					return err
				}
				u.Id = id
				if hash == "" {
					u.Password = old.Password
				}
				if !form.RemoveBot && form.BotToken == "" {
					u.AdminBotToken = old.AdminBotToken
				}
				if old.ClientPolicy == "" && u.ClientPolicy == "custom" {
					u.ClientPolicy = ""
				}
			}
			var count int64
			if err := tx.Model(&model.User{}).Where("username = ? COLLATE NOCASE AND id <> ?", form.Username, id).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return errors.New("Username already exists")
			}
			if id != 0 && old.IsSuperuser {
				return tx.Model(&u).Select("username", "password").Updates(&u).Error
			}
			if form.RemoveBot {
				u.AdminBotToken = ""
			} else if u.AdminBotToken != "" || form.TelegramID != "" {
				telegramID, err := strconv.ParseInt(strings.TrimSpace(form.TelegramID), 10, 64)
				if err != nil || telegramID <= 0 || !adminBotTokenPattern.MatchString(u.AdminBotToken) {
					return errors.New("Enter a valid bot token and personal Telegram ID")
				}
				u.AdminTelegramID = telegramID
			}
			if len(form.InboundIDs) > 0 {
				if err := tx.Model(&model.Inbound{}).Where("id IN ?", form.InboundIDs).Count(&count).Error; err != nil {
					return err
				}
				if count != int64(len(form.InboundIDs)) {
					return errors.New("Select valid, distinct inbounds")
				}
			}
			if u.AdminBotToken != "" && u.AdminBotToken != old.AdminBotToken {
				botID, _, _ := strings.Cut(u.AdminBotToken, ":")
				panelToken, err := (&service.SettingService{}).GetTgBotToken()
				if err != nil {
					return errors.New("Unable to check the panel bot configuration")
				}
				if strings.HasPrefix(panelToken, botID+":") {
					return errors.New("Use a separate bot for this administrator")
				}
				if err := tx.Model(&model.User{}).Where("admin_bot_token LIKE ? AND id <> ?", botID+":%", id).Count(&count).Error; err != nil {
					return errors.New("Unable to check the administrator bot")
				}
				if count > 0 {
					return errors.New("This bot is already assigned")
				}
			}
			if id != 0 {
				return tx.Model(&u).Select("username", "password", "admin_bot_token", "admin_telegram_id",
					"allowed_inbound_ids", "client_policy").Updates(&u).Error
			}
			if err := tx.Create(&u).Error; err != nil {
				return errors.New("Unable to create the administrator")
			}
			return nil
		})
		if err == nil && id != 0 && currentUser != nil && currentUser.Id == id && hash != "" {
			session.SetLoginUser(c, &u)
			err = sessions.Default(c).Save()
		}
		jsonObj(c, nil, err)
	}
	admins.POST("", saveAdmin)
	admins.POST("/:id/edit", saveAdmin)
	admins.POST("/:id/password", func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
		var form struct {
			Password string `json:"password" form:"password"`
		}
		if err := c.ShouldBind(&form); err != nil {
			jsonObj(c, nil, err)
			return
		}
		if len(form.Password) < 8 || len(form.Password) > 72 {
			jsonObj(c, nil, errors.New("Password must contain 8–72 bytes"))
			return
		}
		u := model.User{}
		if err := database.GetDB().First(&u, id).Error; err != nil {
			jsonObj(c, nil, err)
			return
		}
		currentUser := session.GetLoginUser(c)
		hash, err := crypto.HashPasswordAsBcrypt(form.Password)
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
		err = database.GetDB().Model(&u).Update("password", hash).Error
		if err == nil && currentUser != nil && currentUser.Id == id {
			u.Password = hash
			session.SetLoginUser(c, &u)
			err = sessions.Default(c).Save()
		}
		jsonObj(c, nil, err)
	})
	admins.POST("/:id/delete", func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			jsonObj(c, nil, errors.New("Invalid administrator ID"))
			return
		}
		var form struct {
			Mode string `json:"mode" form:"mode"`
		}
		if err := c.ShouldBind(&form); err != nil || (form.Mode != "account" && form.Mode != "purge") {
			jsonObj(c, nil, errors.New("Choose how to delete the administrator"))
			return
		}
		purge := form.Mode == "purge"
		err = service.DeleteAdmin(id, session.GetLoginUser(c).Id, purge)
		if err == nil && purge {
			(&service.XrayService{}).SetToNeedRestart()
		}
		jsonObj(c, nil, err)
	})
	admins.POST("/:id/reset", func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
		err = database.GetDB().Transaction(func(tx *gorm.DB) error {
			update := tx.Model(&model.User{}).Where("id = ?", id).Updates(map[string]any{
				"period_clients": 0, "period_bytes": 0, "period_deleted_bytes": 0,
				"period_started_at": time.Now().UnixMilli(),
			})
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
			return tx.Exec(`UPDATE client_traffics SET admin_period_bytes = 0 WHERE id IN (
				SELECT c.id FROM client_traffics c JOIN inbounds i ON i.id = c.inbound_id WHERE `+adminClientOwner+` = ?
			)`, id).Error
		})
		jsonObj(c, nil, err)
	})
}
