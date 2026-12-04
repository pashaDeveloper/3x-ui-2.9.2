package controller

import (
	"net/http"

	"github.com/mhsanaei/3x-ui/v2/web/service"
	"github.com/mhsanaei/3x-ui/v2/web/session"

	"github.com/gin-gonic/gin"
)

// APIController handles the main API routes for the 3x-ui panel, including inbounds and server management.
type APIController struct {
	BaseController
	inboundController *InboundController
	serverController  *ServerController
	Tgbot             service.Tgbot
}

// NewAPIController creates a new APIController instance and initializes its routes.
func NewAPIController(g *gin.RouterGroup, customGeo *service.CustomGeoService) *APIController {
	a := &APIController{}
	a.initRouter(g, customGeo)
	return a
}

// checkAPIAuth is a middleware that returns 404 for unauthenticated API requests
// to hide the existence of API endpoints from unauthorized users
func (a *APIController) checkAPIAuth(c *gin.Context) {
	if !session.IsLogin(c) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Next()
}

// initRouter sets up the API routes for inbounds, server, and other endpoints.
func (a *APIController) initRouter(g *gin.RouterGroup, customGeo *service.CustomGeoService) {
	// Main API group
	api := g.Group("/panel/api")
	api.Use(a.checkAPIAuth)
	registerAdminRoutes(api)
	api.GET("/clientPresets", func(c *gin.Context) {
		presets, err := (&service.SettingService{}).GetClientPresets()
		jsonObj(c, presets, err)
	})

	// Inbounds API
	inbounds := api.Group("/inbounds")
	inbounds.Use(inboundOwnership)
	a.inboundController = NewInboundController(inbounds)

	// Server API
	server := api.Group("/server")
	server.Use(func(c *gin.Context) {
		switch c.FullPath()[len(server.BasePath()):] {
		case "/getNewUUID", "/getNewX25519Cert", "/getNewmldsa65", "/getNewmlkem768", "/getNewVlessEnc", "/getNewEchCert", "/getXrayVersion":
			c.Next()
		default:
			requireSuperuser(c)
		}
	})
	a.serverController = NewServerController(server)

	NewCustomGeoController(api.Group("/custom-geo", requireSuperuser), customGeo)

	// Extra routes
	api.GET("/backuptotgbot", requireSuperuser, a.BackuptoTgbot)
}

// BackuptoTgbot sends a backup of the panel data to Telegram bot admins.
func (a *APIController) BackuptoTgbot(c *gin.Context) {
	a.Tgbot.SendBackupToAdmins()
}
