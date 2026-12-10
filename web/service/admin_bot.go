package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/util/common"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"github.com/mymmrac/telego"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
)

const (
	adminBotAddLabel     = "ساخت کاربر"
	adminBotManageLabel  = "مدیریت کاربران"
	adminBotDebtLabel    = "لیست کاربران بدهکار"
	adminBotSupportLabel = "دریافت پشتیبانی"
	adminBotOnlineLabel  = "کاربران آنلاین"
	adminBotSystemLabel  = "وضعیت سیستم"
	adminBotStatsLabel   = "آمار"
	adminBotAdminsLabel  = "مدیران"
)

// RunAdminBots starts scoped Telegram receivers for the lifetime of the panel.
func RunAdminBots(ctx context.Context) {
	type receiver struct {
		token  string
		cancel context.CancelFunc
	}
	running := make(map[int]receiver)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		var admins []model.User
		settings := SettingService{}
		panelToken, err := settings.GetTgBotToken()
		if err == nil && database.GetDB().Where("admin_bot_token <> '' AND admin_telegram_id > 0 AND is_superuser = ?", false).Find(&admins).Error == nil {
			configured := make(map[int]string, len(admins))
			panelBotID, _, _ := strings.Cut(panelToken, ":")
			for _, admin := range admins {
				botID, _, _ := strings.Cut(admin.AdminBotToken, ":")
				if botID != panelBotID {
					configured[admin.Id] = admin.AdminBotToken
				}
			}
			for id, bot := range running {
				if configured[id] != bot.token {
					bot.cancel()
					delete(running, id)
				}
			}
			for id, token := range configured {
				if _, exists := running[id]; exists {
					continue
				}
				botCtx, cancel := context.WithCancel(ctx)
				running[id] = receiver{token: token, cancel: cancel}
				go receiveAdminBot(botCtx, id, token)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func receiveAdminBot(ctx context.Context, adminID int, token string) {
	settings := SettingService{}
	proxy, _ := settings.GetTgBotProxy()
	bot, err := (&Tgbot{}).NewBot(token, proxy, "")
	if err != nil {
		logger.Warningf("Could not initialize Telegram bot for administrator %d", adminID)
		return
	}
	updates, err := bot.UpdatesViaLongPolling(ctx, &telego.GetUpdatesParams{
		Timeout: 20, AllowedUpdates: []string{"message"},
	})
	if err != nil {
		logger.Warningf("Could not start Telegram polling for administrator %d", adminID)
		return
	}
	menu := &telego.ReplyKeyboardMarkup{
		Keyboard: [][]telego.KeyboardButton{
			{{Text: adminBotAddLabel}},
			{{Text: adminBotManageLabel}, {Text: adminBotDebtLabel}},
			{{Text: adminBotSupportLabel}},
			{{Text: adminBotOnlineLabel}, {Text: adminBotSystemLabel}},
			{{Text: adminBotStatsLabel}},
			{{Text: botMainMenuLabel}},
		},
		ResizeKeyboard: true,
		IsPersistent:   true,
	}
	addingClient := false
	for update := range updates {
		message := update.Message
		if message == nil || message.From == nil || message.Chat.Type != "private" {
			continue
		}
		var admin model.User
		if database.GetDB().First(&admin, adminID).Error != nil || admin.IsSuperuser ||
			admin.AdminBotToken != token || message.From.ID != admin.AdminTelegramID ||
			message.Chat.ID != admin.AdminTelegramID {
			continue
		}
		input := strings.TrimSpace(message.Text)
		switch input {
		case adminBotAddLabel:
			addingClient = true
		case botMainMenuLabel, adminBotSupportLabel, adminBotOnlineLabel, adminBotSystemLabel, adminBotStatsLabel, adminBotManageLabel, adminBotDebtLabel:
			addingClient = false
		default:
			if strings.HasPrefix(input, "/") {
				addingClient = false
			} else if addingClient && input != "" {
				input = "/add_client " + input
				addingClient = false
			}
		}
		reply := adminBotCommand(admin, input)
		if reply != "" {
			_, _ = bot.SendMessage(ctx, &telego.SendMessageParams{
				ChatID: telego.ChatID{ID: message.Chat.ID}, Text: reply, ReplyMarkup: menu,
			})
		}
	}
}

func adminBotCommand(admin model.User, text string) string {
	inbounds := InboundService{}
	switch text {
	case botMainMenuLabel:
		return adminBotCommand(admin, "/menu")
	case adminBotManageLabel:
		return "برای جست‌وجو، نام یا ایمیل کاربر را در همین چت بفرستید. بخشی از نام یا ایمیل هم کافی است.\n/clients <inbound_id> [page]\n/status <email>\n/enable <email>\n/disable <email>\n\n" + adminBotCommand(admin, "/inbounds")
	case adminBotDebtLabel:
		return adminBotCommand(admin, "/debtors")
	case adminBotAddLabel:
		list := adminBotCommand(admin, "/inbounds")
		if admin.UsesClientPresets() {
			return "شناسهٔ ورودی، نام مشتری، حجم و مدت یکی از بسته‌های /plans را بفرستید. نمونه: 12 ali 30 30\nبرای لغو /cancel را بفرستید.\n\n" + list
		}
		return "شناسهٔ ورودی و نام مشتری را بفرستید. برای تعیین حجم و مدت، هر دو را وارد کنید. نمونه: 12 ali 30 30\nبرای لغو /cancel را بفرستید.\n\n" + list
	case adminBotSupportLabel, "/support":
		url, err := (&SettingService{}).GetSubSupportUrl()
		if err != nil || strings.TrimSpace(url) == "" {
			return "لینک پشتیبانی در پنل تنظیم نشده است."
		}
		return "لینک پشتیبانی\n" + strings.TrimSpace(url)
	case adminBotOnlineLabel, "/online":
		return adminBotOnlineClients(admin.Id, &inbounds)
	case adminBotSystemLabel, "/system":
		return adminBotSystemStatus()
	case adminBotStatsLabel, "/stats":
		stats, err := collectBotStats()
		if err != nil {
			return "دریافت آمار ممکن نشد."
		}
		return stats.byOwner[admin.Id].format("آمار مشتریان شما")
	}
	args := strings.Fields(text)
	if len(args) == 0 {
		return ""
	}
	switch args[0] {
	case "/menu", "/start", "/help":
		return "یک گزینه از منو انتخاب کنید.\n\n/inbounds — list assigned inbounds\n/clients <inbound_id> [page]\n/status <email>\n/enable <email>\n/disable <email>"
	case "/cancel":
		return "عملیات لغو شد."
	case "/plans":
		presets, err := (&SettingService{}).GetClientPresets()
		if err != nil || len(presets) == 0 {
			return "بسته‌ای برای مشتریان تعریف نشده است."
		}
		var reply strings.Builder
		reply.WriteString("بسته‌های مشتریان\n/add_client 12 ali 30 30\n\n")
		for _, preset := range presets {
			fmt.Fprintf(&reply, "%d GB · %d روز\n", preset.VolumeGB, preset.Days)
			if reply.Len() >= 3500 {
				break
			}
		}
		return reply.String()
	case "/add_client":
		if admin.UsesClientPresets() && len(args) != 5 {
			return "برای نمایش بسته‌ها /plans را بفرستید. نمونهٔ ساخت مشتری با بستهٔ ۳۰ گیگ و ۳۰ روز: /add_client 12 ali 30 30"
		}
		if len(args) != 3 && len(args) != 5 {
			return "روش وارد کردن: /add_client 12 ali [حجم مدت]"
		}
		id, _ := strconv.Atoi(args[1])
		var preset ClientPreset
		if len(args) == 5 {
			volume, volumeErr := strconv.ParseInt(args[3], 10, 64)
			days, daysErr := strconv.Atoi(args[4])
			if volumeErr != nil || daysErr != nil || volume < 0 || volume > 1048576 || days < 0 || days > 3650 {
				return "حجم و مدت معتبر وارد کنید."
			}
			preset = ClientPreset{VolumeGB: volume, Days: days}
			if admin.UsesClientPresets() {
				var err error
				preset, err = (&SettingService{}).ResolveClientPreset(volume, days)
				if err != nil {
					return "حجم و مدت را از بسته‌های /plans وارد کنید."
				}
			}
		}
		return adminBotCreateClient(admin, &inbounds, id, args[2], preset)
	case "/inbounds":
		list, err := inbounds.GetInbounds(admin.Id)
		if err != nil || len(list) == 0 {
			return "No inbounds available."
		}
		var lines strings.Builder
		for _, inbound := range list {
			line := fmt.Sprintf("%d — %s\n", inbound.Id, inbound.Remark)
			if lines.Len()+len(line) > 3500 {
				break
			}
			lines.WriteString(line)
		}
		return lines.String()
	case "/debtors":
		list, err := inbounds.GetInbounds(admin.Id)
		if err != nil {
			return "دریافت لیست کاربران بدهکار ممکن نشد."
		}
		page := 1
		if len(args) == 2 {
			page, _ = strconv.Atoi(args[1])
		}
		clients, pages := botDebtorPage(list, page)
		if len(clients) == 0 {
			return "کاربر بدهکاری در این صفحه وجود ندارد."
		}
		var reply strings.Builder
		fmt.Fprintf(&reply, "%s · %d/%d\n", adminBotDebtLabel, page, pages)
		for _, client := range clients {
			name := []rune(client.Email)
			fmt.Fprintf(&reply, "%s · %d دوره\n", string(name[:min(150, len(name))]), client.DebtPeriods)
		}
		if page < pages {
			fmt.Fprintf(&reply, "\nصفحهٔ بعد /debtors %d", page+1)
		}
		return reply.String()
	case "/clients":
		if len(args) < 2 || len(args) > 3 {
			return "Usage: /clients <inbound_id> [page]"
		}
		id, _ := strconv.Atoi(args[1])
		if id <= 0 {
			return "Inbound unavailable."
		}
		inbound, err := inbounds.GetInboundForAdmin(id, admin)
		if err != nil {
			return "Inbound unavailable."
		}
		clients, err := inbounds.GetClients(inbound)
		if err != nil {
			return "Unable to list clients."
		}
		page := 1
		if len(args) == 3 {
			page, _ = strconv.Atoi(args[2])
		}
		const size = 10
		pages := (len(clients) + size - 1) / size
		if page < 1 || page > pages {
			return "No clients on this page."
		}
		var lines strings.Builder
		fmt.Fprintf(&lines, "Page %d/%d\n", page, pages)
		for _, client := range clients[(page-1)*size : min(page*size, len(clients))] {
			fmt.Fprintln(&lines, adminBotClientLabel(client.Email, client.Enable))
		}
		return lines.String()
	case "/status", "/enable", "/disable":
		if len(args) != 2 {
			return "Usage: " + args[0] + " <email>"
		}
		traffic, inbound, err := inbounds.GetClientInboundByEmail(args[1])
		if err != nil || traffic == nil || inbound == nil || !admin.CanManageClient(*inbound, *traffic) {
			return "Client unavailable."
		}
		if args[0] == "/status" {
			return adminBotClientLabel(traffic.Email, traffic.Enable) + "\nآخرین اتصال: " + botLastConnection(traffic.LastOnline)
		}
		enable := args[0] == "/enable"
		enabled, restart, err := inbounds.updateClientEnable(inbound, traffic.Email, &enable)
		if err != nil {
			return "Unable to update client."
		}
		if restart {
			(&XrayService{}).SetToNeedRestart()
		}
		return adminBotClientLabel(traffic.Email, enabled)
	default:
		if strings.HasPrefix(text, "/") {
			return ""
		}
		return adminBotSearchClients(admin.Id, text, &inbounds)
	}
}

func adminBotSearchClients(adminID int, query string, service *InboundService) string {
	inbounds, err := service.GetInbounds(adminID)
	if err != nil {
		return "جست‌وجوی مشتری ممکن نشد."
	}
	var result strings.Builder
	query = strings.ToLower(query)
	now := time.Now().UnixMilli()
	for _, inbound := range inbounds {
		for _, client := range inbound.ClientStats {
			if !strings.Contains(strings.ToLower(client.Email), query) {
				continue
			}
			state := "غیرفعال"
			switch {
			case client.ExpiryTime > 0 && client.ExpiryTime <= now:
				state = "منقضی"
			case client.Enable:
				state = "فعال"
			}
			name := []rune(client.Email)
			line := fmt.Sprintf("%s · ورودی %d · %s · مصرف %s\n",
				string(name[:min(150, len(name))]), inbound.Id, state, common.FormatTraffic(client.Up+client.Down))
			if result.Len()+len(line) > 3500 {
				return result.String() + "\nنتایج بیشتر وجود دارد. نام دقیق‌تری وارد کنید."
			}
			result.WriteString(line)
		}
	}
	if result.Len() == 0 {
		return "مشتری‌ای با این نام پیدا نشد."
	}
	return result.String()
}

type botClientStats struct {
	total, active, online, expired int
	used                           int64
}

func (s *botClientStats) add(client xray.ClientTraffic, expired, online bool) {
	s.total++
	s.used += client.Up + client.Down
	if expired {
		s.expired++
	}
	if client.Enable && !expired {
		s.active++
	}
	if online {
		s.online++
	}
}

func (s botClientStats) format(title string) string {
	return fmt.Sprintf("%s\nکل مشتریان: %d | فعال: %d | آنلاین: %d | منقضی: %d\nمصرف دورهٔ جاری: %s",
		title, s.total, s.active, s.online, s.expired, common.FormatTraffic(s.used))
}

type adminQuotaStats struct {
	current int
	active  int
}

func formatAdminClientReport(admin model.User, clients botClientStats, quotas map[int64]adminQuotaStats) string {
	var report strings.Builder
	name := []rune(admin.Username)
	fmt.Fprintf(&report, "%s\nکاربران آنلاین: %d | فعال: %d | غیرفعال: %d\nساخته‌شده در دوره: %d\nمصرف دوره: %s\nمصرف دورهٔ کاربران حذف‌شده: %s",
		html.EscapeString(string(name[:min(150, len(name))])), clients.online, clients.active,
		clients.total-clients.active, admin.PeriodClients, common.FormatTraffic(admin.PeriodBytes),
		common.FormatTraffic(admin.PeriodDeletedBytes))
	if len(quotas) == 0 {
		return report.String()
	}
	limits := make([]int64, 0, len(quotas))
	for limit := range quotas {
		limits = append(limits, limit)
	}
	slices.Sort(limits)
	report.WriteString("\n\nسهمیه | تعداد | فعال | غیرفعال")
	for _, limit := range limits {
		label := "نامحدود"
		if limit > 0 {
			label = common.FormatTraffic(limit)
		}
		count := quotas[limit]
		fmt.Fprintf(&report, "\n%s | %d | %d | %d", label, count.current, count.active, count.current-count.active)
	}
	return report.String()
}

type botStats struct {
	total   botClientStats
	byOwner map[int]botClientStats
}

func collectBotStats() (botStats, error) {
	service := InboundService{}
	inbounds, err := service.GetAllInbounds()
	if err != nil {
		return botStats{}, err
	}
	online := make(map[string]bool)
	for _, email := range service.GetOnlineClients() {
		online[email] = true
	}
	now := time.Now().UnixMilli()
	stats := botStats{byOwner: make(map[int]botClientStats)}
	for _, inbound := range inbounds {
		for _, client := range inbound.ClientStats {
			expired := client.ExpiryTime > 0 && client.ExpiryTime <= now
			owner := inbound.ClientOwnerID(client)
			entry := stats.byOwner[owner]
			entry.add(client, expired, online[client.Email])
			stats.byOwner[owner] = entry
			stats.total.add(client, expired, online[client.Email])
		}
	}
	return stats, nil
}

func (t *Tgbot) sendPanelAdminList(chatID int64) {
	var admins []model.User
	err := database.GetDB().Select("username", "allowed_inbound_ids", "is_superuser").
		Order("is_superuser DESC, username, id").Find(&admins).Error
	if err != nil {
		t.SendMsgToTgbot(chatID, "دریافت فهرست مدیران ممکن نشد.")
		return
	}
	if len(admins) == 0 {
		t.SendMsgToTgbot(chatID, "مدیری ثبت نشده است.")
		return
	}
	var report strings.Builder
	fmt.Fprintf(&report, "فهرست مدیران (%d)", len(admins))
	for _, admin := range admins {
		name := []rune(admin.Username)
		fmt.Fprintf(&report, "\r\n\r\n%s", html.EscapeString(string(name[:min(150, len(name))])))
		if admin.IsSuperuser {
			report.WriteString(" · مدیر کل")
		} else {
			fmt.Fprintf(&report, " · ورودی‌های واگذارشده %d", len(admin.AllowedInboundIDs))
		}
	}
	t.SendMsgToTgbot(chatID, report.String())
}

func (t *Tgbot) sendClientStats(chatID int64, byAdmin bool) {
	if byAdmin {
		t.sendAdminClientReports(chatID)
		return
	}
	stats, err := collectBotStats()
	if err != nil {
		t.SendMsgToTgbot(chatID, "دریافت آمار ممکن نشد.")
		return
	}
	t.SendMsgToTgbot(chatID, stats.total.format("آمار کل مشتریان"))
}

func (t *Tgbot) sendAdminClientReports(chatID int64) {
	var admins []model.User
	if err := database.GetDB().Select("id", "username", "period_clients", "period_bytes", "period_deleted_bytes").
		Where("is_superuser = ?", false).Order("username").Find(&admins).Error; err != nil {
		t.SendMsgToTgbot(chatID, "دریافت گزارش مدیران ممکن نشد.")
		return
	}
	if len(admins) == 0 {
		t.SendMsgToTgbot(chatID, "مدیر دیگری ثبت نشده است.")
		return
	}
	service := InboundService{}
	inbounds, err := service.GetAllInboundsWithSharedUsage()
	if err != nil {
		t.SendMsgToTgbot(chatID, "دریافت آمار ممکن نشد.")
		return
	}
	online := make(map[string]bool)
	for _, email := range service.GetOnlineClients() {
		online[email] = true
	}
	byOwner, quotasByOwner := groupAdminClientStats(inbounds, online, time.Now().UnixMilli())
	var report strings.Builder
	fmt.Fprintf(&report, "گزارش مدیران (%d)", len(admins))
	for _, admin := range admins {
		report.WriteString("\r\n\r\n")
		report.WriteString(formatAdminClientReport(admin, byOwner[admin.Id], quotasByOwner[admin.Id]))
	}
	t.SendMsgToTgbot(chatID, report.String())
}

func groupAdminClientStats(inbounds []*model.Inbound, online map[string]bool, now int64) (map[int]botClientStats, map[int]map[int64]adminQuotaStats) {
	byOwner := make(map[int]botClientStats)
	quotasByOwner := make(map[int]map[int64]adminQuotaStats)
	for _, inbound := range inbounds {
		for _, client := range inbound.ClientStats {
			owner := inbound.ClientOwnerID(client)
			expired := client.ExpiryTime > 0 && client.ExpiryTime <= now
			depleted := client.Total > 0 && client.Up+client.Down >= client.Total
			stats := byOwner[owner]
			stats.add(client, expired || depleted, online[client.Email])
			byOwner[owner] = stats
			quotas := quotasByOwner[owner]
			if quotas == nil {
				quotas = make(map[int64]adminQuotaStats)
				quotasByOwner[owner] = quotas
			}
			limit := max(int64(0), client.Total)
			count := quotas[limit]
			count.current++
			if client.Enable && !expired && !depleted {
				count.active++
			}
			quotas[limit] = count
		}
	}
	return byOwner, quotasByOwner
}

func (t *Tgbot) sendOwnerExpiryReports() {
	var admins []model.User
	if err := database.GetDB().Find(&admins).Error; err != nil {
		logger.Warning("Unable to load Telegram expiry report recipients", err)
		return
	}
	inbounds, err := t.inboundService.GetAllInbounds()
	if err != nil {
		logger.Warning("Unable to load clients for Telegram expiry reports", err)
		return
	}
	expireDays, _ := t.settingService.GetExpireDiff()
	trafficGB, _ := t.settingService.GetTrafficDiff()
	now := time.Now().UnixMilli()
	expiryThreshold := int64(expireDays) * 86400000
	trafficThreshold := int64(trafficGB) << 30
	reports := make(map[int][]string)
	for _, inbound := range inbounds {
		for _, client := range inbound.ClientStats {
			reason := ""
			switch {
			case client.ExpiryTime > 0 && client.ExpiryTime <= now:
				reason = "منقضی"
			case inbound.Enable && client.Enable && client.ExpiryTime > 0 && client.ExpiryTime-now < expiryThreshold:
				reason = "نزدیک انقضا"
			case inbound.Enable && client.Enable && client.Total > 0 && client.Total-client.Up-client.Down < trafficThreshold:
				reason = "نزدیک پایان حجم"
			default:
				continue
			}
			name := []rune(client.Email)
			owner := inbound.ClientOwnerID(client)
			reports[owner] = append(reports[owner], string(name[:min(150, len(name))])+" · "+reason)
		}
	}
	panelToken, err := t.settingService.GetTgBotToken()
	if err != nil {
		return
	}
	panelBotID, _, _ := strings.Cut(panelToken, ":")
	proxy, _ := t.settingService.GetTgBotProxy()
	superusers := 0
	for _, admin := range admins {
		if admin.IsSuperuser {
			superusers++
		}
	}
	for _, admin := range admins {
		lines := reports[admin.Id]
		if len(lines) == 0 {
			continue
		}
		if admin.IsSuperuser {
			chatID := admin.AdminTelegramID
			if chatID == 0 && superusers == 1 && len(adminIds) == 1 {
				chatID = adminIds[0]
			}
			if chatID > 0 && checkAdmin(chatID) {
				t.SendMsgToTgbot(chatID, "گزارش انقضا و حجم مشتریان شما\r\n\r\n"+html.EscapeString(strings.Join(lines, "\r\n\r\n")))
			}
			continue
		}
		botID, _, _ := strings.Cut(admin.AdminBotToken, ":")
		if botID == "" || botID == panelBotID || admin.AdminTelegramID <= 0 {
			continue
		}
		bot, err := t.NewBot(admin.AdminBotToken, proxy, "")
		if err != nil {
			logger.Warningf("Unable to initialize expiry report bot for administrator %d", admin.Id)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		const title = "گزارش انقضا و حجم مشتریان شما"
		message := title
		for _, line := range lines {
			if len(message)+len(line) > 3500 {
				sendAdminExpiryMessage(ctx, bot, admin, message)
				message = title
			}
			message += "\n" + line
		}
		sendAdminExpiryMessage(ctx, bot, admin, message)
		cancel()
	}
}

func sendAdminExpiryMessage(ctx context.Context, bot *telego.Bot, admin model.User, text string) {
	_, err := bot.SendMessage(ctx, &telego.SendMessageParams{
		ChatID: telego.ChatID{ID: admin.AdminTelegramID},
		Text:   text,
	})
	if err != nil {
		logger.Warningf("Unable to deliver the expiry report to administrator %d", admin.Id)
	}
}

func adminBotSystemStatus() string {
	cpuUsage, memoryUsage := "در دسترس نیست", "در دسترس نیست"
	if usage, err := cpu.Percent(200*time.Millisecond, false); err == nil && len(usage) > 0 {
		cpuUsage = fmt.Sprintf("%.1f%%", usage[0])
	}
	if usage, err := mem.VirtualMemory(); err == nil {
		memoryUsage = fmt.Sprintf("%.1f / %.1f MiB", float64(usage.Used)/(1<<20), float64(usage.Total)/(1<<20))
	}
	xrayStatus := "متوقف"
	if (&XrayService{}).IsXrayRunning() {
		xrayStatus = "در حال اجرا"
	}
	return fmt.Sprintf("وضعیت سیستم\nCPU: %s\nRAM: %s\nXray: %s", cpuUsage, memoryUsage, xrayStatus)
}

func adminBotOnlineClients(adminID int, service *InboundService) string {
	online := service.GetOnlineClients()
	if len(online) == 0 {
		return "هیچ کاربری آنلاین نیست."
	}
	inbounds, err := service.GetInbounds(adminID)
	if err != nil {
		return "دریافت فهرست کاربران آنلاین ممکن نشد."
	}
	allowed := make(map[string]bool)
	for _, inbound := range inbounds {
		for _, client := range inbound.ClientStats {
			allowed[client.Email] = true
		}
	}
	names := make([]string, 0)
	for _, email := range online {
		if allowed[email] {
			names = append(names, email)
			delete(allowed, email)
		}
	}
	if len(names) == 0 {
		return "هیچ کاربری در ورودی‌های شما آنلاین نیست."
	}
	slices.Sort(names)
	var reply strings.Builder
	fmt.Fprintf(&reply, "کاربران آنلاین در ورودی‌های شما: %d\n", len(names))
	for _, name := range names {
		runes := []rune(name)
		line := "\n" + string(runes[:min(150, len(runes))])
		if reply.Len()+len(line) > 3500 {
			reply.WriteString("\n…")
			break
		}
		reply.WriteString(line)
	}
	return reply.String()
}

func adminBotCreateClient(admin model.User, service *InboundService, id int, email string, preset ClientPreset) string {
	if err := createBotProxyClient(admin, service, id, email, preset); err != nil {
		return err.Error()
	}
	return fmt.Sprintf("مشتری %s به ورودی %d اضافه شد.", email, id)
}

func createBotProxyClient(admin model.User, service *InboundService, id int, email string, preset ClientPreset) error {
	if id <= 0 || utf8.RuneCountInString(email) > 150 {
		return errors.New("شناسهٔ ورودی یا نام مشتری معتبر نیست.")
	}
	inbound, err := service.GetInbound(id)
	if err != nil || inbound == nil || !admin.CanAccessInbound(*inbound) {
		return errors.New("این ورودی در دسترس شما نیست.")
	}
	credential := uuid.New().String()
	now := time.Now()
	client := model.Client{Email: email, Enable: true, SubID: uuid.New().String(), CreatedAt: now.UnixMilli()}
	switch inbound.Protocol {
	case model.VMESS:
		client.ID, client.Security = credential, "auto"
	case model.VLESS:
		client.ID = credential
	case model.Trojan:
		client.Password = credential
	case model.Shadowsocks:
		client.Password = (&Tgbot{}).randomShadowSocksPassword()
	case model.Hysteria:
		client.Auth = credential
	default:
		return errors.New("افزودن مشتری برای پروتکل این ورودی از طریق ربات ممکن نیست.")
	}
	client.TotalGB = preset.VolumeGB << 30
	if preset.Days != 0 {
		client.ExpiryTime = now.Add(time.Duration(preset.Days) * 24 * time.Hour).UnixMilli()
	}
	settings, err := json.Marshal(map[string][]model.Client{"clients": {client}})
	if err != nil {
		return errors.New("آماده‌سازی اطلاعات مشتری ممکن نشد.")
	}
	restart, err := service.AddInboundClient(&model.Inbound{Id: id, Settings: string(settings)}, admin.Id)
	if err != nil {
		return errors.New("افزودن مشتری ممکن نشد. نام مشتری و تنظیمات ورودی را بررسی کنید.")
	}
	if restart {
		(&XrayService{}).SetToNeedRestart()
	}
	return nil
}

func adminBotClientLabel(email string, enabled bool) string {
	state := "disabled"
	if enabled {
		state = "enabled"
	}
	runes := []rune(email)
	return string(runes[:min(150, len(runes))]) + " — " + state
}
