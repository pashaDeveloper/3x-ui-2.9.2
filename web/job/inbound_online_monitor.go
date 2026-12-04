package job

import (
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

type zeroOnlinePeriod struct {
	since   time.Time
	alerted bool
}

type inboundOnlineMonitor struct {
	periods map[int]zeroOnlinePeriod
}

func (m *inboundOnlineMonitor) reset() {
	clear(m.periods)
}

func (m *inboundOnlineMonitor) check(inboundService *service.InboundService) {
	bot := &service.Tgbot{}
	if !bot.IsRunning() {
		m.reset()
		return
	}
	inbounds, err := inboundService.GetAllInbounds()
	if err != nil {
		m.reset()
		logger.Warning("Unable to check inbound online counts:", err)
		return
	}
	online := make(map[string]bool)
	for _, email := range inboundService.GetOnlineClients() {
		online[email] = true
	}
	alerts := m.observe(time.Now(), inbounds, online, inboundService)
	if len(alerts) > 0 {
		go bot.SendMsgToTgbotAdmins(strings.Join(alerts, "\r\n\r\n"))
	}
}

func (m *inboundOnlineMonitor) observe(now time.Time, inbounds []*model.Inbound, online map[string]bool, inboundService *service.InboundService) []string {
	periods := make(map[int]zeroOnlinePeriod)
	var alerts []string
	for _, inbound := range inbounds {
		if !inbound.Enable {
			continue
		}
		clients, err := inboundService.GetClients(inbound)
		if err != nil || len(clients) <= 10 {
			continue
		}
		hasOnline := false
		for _, client := range clients {
			if online[client.Email] {
				hasOnline = true
				break
			}
		}
		if hasOnline {
			continue
		}
		period, exists := m.periods[inbound.Id]
		if !exists {
			period.since = now
		}
		if !period.alerted && now.Sub(period.since) > time.Minute {
			label := []rune(inbound.Remark)
			alerts = append(alerts, fmt.Sprintf("⚠️ اینباند %s (شناسهٔ %d) بیش از یک دقیقه کاربر آنلاین ندارد.\nتعداد مشتریان ثبت‌شده: %d",
				html.EscapeString(string(label[:min(150, len(label))])), inbound.Id, len(clients)))
			period.alerted = true
		}
		periods[inbound.Id] = period
	}
	m.periods = periods
	return alerts
}
