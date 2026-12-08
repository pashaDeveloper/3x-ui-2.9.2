package service

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/util/common"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
	"github.com/skip2/go-qrcode"
	ptime "github.com/yaa110/go-persian-calendar"
)

type panelClientDraft struct {
	token   string
	expires time.Time
	name    string
	preset  ClientPreset
}

func (t *Tgbot) startPanelClientCreation(chatID int64) {
	t.panelCreates.Store(chatID, &panelClientDraft{token: uuid.NewString(), expires: time.Now().Add(15 * time.Minute)})
	t.SendMsgToTgbot(chatID, "نام کاربر را بفرستید. برای لغو /cancel را بزنید.")
}

func (t *Tgbot) handlePanelClientName(chatID int64, text string) bool {
	value, ok := t.panelCreates.Load(chatID)
	if !ok {
		return false
	}
	draft := value.(*panelClientDraft)
	if draft.expires.Before(time.Now()) {
		t.panelCreates.CompareAndDelete(chatID, draft)
		return false
	}
	if draft.name != "" || strings.TrimSpace(text) == "" {
		return false
	}
	name := strings.TrimSpace(text)
	if utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\x00<>") || strings.ContainsFunc(name, unicode.IsSpace) {
		t.SendMsgToTgbot(chatID, "یک نام بدون فاصله تا ۸۰ نویسه بفرستید.")
		return true
	}
	presets, err := t.settingService.GetClientPresets()
	if err != nil {
		t.SendMsgToTgbot(chatID, "خواندن پلن‌های پنل ممکن نشد. دوباره نام را بفرستید.")
		return true
	}
	if len(presets) == 0 {
		t.panelCreates.CompareAndDelete(chatID, draft)
		t.SendMsgToTgbot(chatID, "در پنل هنوز پلنی تعریف نشده است.")
		return true
	}
	next := *draft
	next.name = name
	if !t.panelCreates.CompareAndSwap(chatID, draft, &next) {
		return true
	}
	buttons := make([]telego.InlineKeyboardButton, 0, len(presets))
	for _, preset := range presets {
		label := fmt.Sprintf("%d GB · %d روز", preset.VolumeGB, preset.Days)
		if preset.Default {
			label += " ⭐"
		}
		action := fmt.Sprintf("pc:p:%s:%d:%d", draft.token, preset.VolumeGB, preset.Days)
		buttons = append(buttons, tu.InlineKeyboardButton(label).WithCallbackData(action))
	}
	t.SendMsgToTgbot(chatID, "پلن کاربر را انتخاب کنید.", tu.InlineKeyboardGrid(tu.InlineKeyboardCols(2, buttons...)))
	return true
}

func (t *Tgbot) handlePanelClientAction(chatID int64, action string) {
	parts := strings.Split(action, ":")
	if len(parts) == 3 && (parts[1] == "r" || parts[1] == "q") {
		id, err := strconv.Atoi(parts[2])
		if err == nil && id > 0 {
			t.sendPanelClientReceipt(chatID, id, parts[1] == "q")
		}
		return
	}
	value, ok := t.panelCreates.Load(chatID)
	if !ok || len(parts) < 4 {
		t.SendMsgToTgbot(chatID, "برای شروع دوباره، «ساخت کاربر» را بزنید.")
		return
	}
	draft := value.(*panelClientDraft)
	if draft.expires.Before(time.Now()) {
		t.panelCreates.CompareAndDelete(chatID, draft)
		t.SendMsgToTgbot(chatID, "مهلت این درخواست تمام شد. دوباره «ساخت کاربر» را بزنید.")
		return
	}
	if draft.token != parts[2] || draft.name == "" {
		return
	}
	switch {
	case parts[1] == "p" && len(parts) == 5 && draft.preset.Days == 0:
		volume, volumeErr := strconv.ParseInt(parts[3], 10, 64)
		days, daysErr := strconv.Atoi(parts[4])
		if volumeErr != nil || daysErr != nil {
			return
		}
		preset, err := t.settingService.ResolveClientPreset(volume, days)
		if err != nil {
			t.SendMsgToTgbot(chatID, "این پلن در پنل در دسترس نیست.")
			return
		}
		t.showPanelClientInbounds(chatID, draft, preset)
	case parts[1] == "i" && len(parts) == 4 && draft.preset.Days > 0:
		id, err := strconv.Atoi(parts[3])
		if err != nil || id <= 0 || !t.panelCreates.CompareAndDelete(chatID, draft) {
			return
		}
		t.finishPanelClientCreation(chatID, id, draft)
	}
}

func panelClientInboundAvailable(inbound *model.Inbound, now int64) bool {
	if !inbound.Enable || (inbound.ExpiryTime > 0 && inbound.ExpiryTime <= now) {
		return false
	}
	switch inbound.Protocol {
	case model.VMESS, model.VLESS, model.Trojan, model.Shadowsocks, model.Hysteria, model.WireGuard:
		return true
	default:
		return false
	}
}

func (t *Tgbot) showPanelClientInbounds(chatID int64, draft *panelClientDraft, preset ClientPreset) {
	inbounds, err := t.inboundService.GetAllInbounds()
	if err != nil {
		t.SendMsgToTgbot(chatID, "دریافت اینباندها ممکن نشد. دوباره پلن را انتخاب کنید.")
		return
	}
	now := time.Now().UnixMilli()
	var buttons []telego.InlineKeyboardButton
	for _, inbound := range inbounds {
		if panelClientInboundAvailable(inbound, now) {
			label := fmt.Sprintf("%s — %d", inbound.Remark, inbound.Port)
			action := fmt.Sprintf("pc:i:%s:%d", draft.token, inbound.Id)
			buttons = append(buttons, tu.InlineKeyboardButton(label).WithCallbackData(action))
		}
	}
	if len(buttons) == 0 {
		t.SendMsgToTgbot(chatID, "اینباند فعالی برای ساخت کاربر در دسترس نیست.")
		return
	}
	next := *draft
	next.preset = preset
	if t.panelCreates.CompareAndSwap(chatID, draft, &next) {
		t.SendMsgToTgbot(chatID, "اینباند کاربر را انتخاب کنید.", tu.InlineKeyboardGrid(tu.InlineKeyboardCols(2, buttons...)))
	}
}

func (t *Tgbot) finishPanelClientCreation(chatID int64, inboundID int, draft *panelClientDraft) {
	inbound, err := t.inboundService.GetInbound(inboundID)
	if err != nil || !panelClientInboundAvailable(inbound, time.Now().UnixMilli()) {
		t.SendMsgToTgbot(chatID, "اینباند انتخابی دیگر در دسترس نیست.")
		return
	}
	preset, err := t.settingService.ResolveClientPreset(draft.preset.VolumeGB, draft.preset.Days)
	if err != nil {
		t.SendMsgToTgbot(chatID, "این پلن دیگر در پنل در دسترس نیست.")
		return
	}
	var admin model.User
	db := database.GetDB()
	admins := db.Where("is_superuser = ?", true)
	err = admins.Where("admin_telegram_id = ?", chatID).First(&admin).Error
	if database.IsNotFound(err) {
		err = db.Where("is_superuser = ?", true).First(&admin).Error
	}
	if err != nil {
		t.SendMsgToTgbot(chatID, "حساب مدیر کل پنل پیدا نشد.")
		return
	}
	var traffic xray.ClientTraffic
	if inbound.Protocol == model.WireGuard {
		links, err := CreateSharedClient(admin.Id, SharedClientRequest{
			Name: draft.name, VolumeGB: preset.VolumeGB, Days: preset.Days, InboundIDs: []int{inboundID},
		})
		if err != nil {
			logger.Warning("Panel bot could not create WireGuard account:", err)
			t.SendMsgToTgbot(chatID, "ساخت حساب WireGuard ممکن نشد. وضعیت اینباند و پشتیبانی هستهٔ Xray از شمارش ترافیک WireGuard را بررسی کنید.")
			return
		}
		err = db.Where("shared_client_id = ? AND inbound_id = ?", links[0].SubID, inboundID).First(&traffic).Error
	} else {
		if err := createBotProxyClient(admin, &t.inboundService, inboundID, draft.name, preset); err != nil {
			t.SendMsgToTgbot(chatID, html.EscapeString(err.Error()))
			return
		}
		err = db.Where("email = ? AND inbound_id = ?", draft.name, inboundID).First(&traffic).Error
	}
	if err != nil {
		t.SendMsgToTgbot(chatID, "کاربر ساخته شد، اما دریافت اطلاعات حساب ممکن نشد.")
		return
	}
	t.sendPanelClientReceipt(chatID, traffic.Id, true)
}

func (t *Tgbot) sendPanelClientReceipt(chatID int64, id int, sendQR bool) {
	var traffic xray.ClientTraffic
	db := database.GetDB()
	if err := db.First(&traffic, id).Error; err != nil {
		t.SendMsgToTgbot(chatID, "اطلاعات این کاربر در دسترس نیست.")
		return
	}
	inbound, err := t.inboundService.GetInbound(traffic.InboundId)
	if err != nil {
		t.SendMsgToTgbot(chatID, "اینباند کاربر در دسترس نیست.")
		return
	}
	name := traffic.Email
	var created, renewed int64
	if traffic.SharedClientID != "" {
		var account model.SharedClient
		if err := db.First(&account, "id = ?", traffic.SharedClientID).Error; err != nil {
			t.SendMsgToTgbot(chatID, "اطلاعات حساب مشترک در دسترس نیست.")
			return
		}
		name, created = account.Name, account.CreatedAt
		traffic.Total, traffic.Up, traffic.Down, traffic.ExpiryTime = account.Total, account.Up, account.Down, account.ExpiryTime
		if inbound.Protocol == model.WireGuard {
			var settings struct{ Peers []WireGuardPeer }
			if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
				t.SendMsgToTgbot(chatID, "خواندن وضعیت اینباند WireGuard ممکن نشد.")
				return
			}
			peerEnabled := false
			for _, peer := range settings.Peers {
				if peer.SharedClientID == account.ID && !peer.Disabled {
					peerEnabled = true
					break
				}
			}
			traffic.Enable = traffic.Enable && peerEnabled
		}
	} else if _, client, err := t.inboundService.GetClientByEmail(traffic.Email); err == nil {
		created, renewed = client.CreatedAt, client.RenewedAt
	}
	keyboard := tu.InlineKeyboard(tu.InlineKeyboardRow(
		tu.InlineKeyboardButton("به‌روزرسانی اطلاعات").WithCallbackData(fmt.Sprintf("pc:r:%d", id)),
		tu.InlineKeyboardButton("دریافت QR").WithCallbackData(fmt.Sprintf("pc:q:%d", id)),
	))
	t.SendMsgToTgbot(chatID, panelClientReceipt(name, inbound, traffic, created, renewed, time.Now()), keyboard)
	if sendQR {
		t.sendPanelClientQR(chatID, inbound, traffic)
	}
}

func (t *Tgbot) sendPanelClientQR(chatID int64, inbound *model.Inbound, traffic xray.ClientTraffic) {
	var content string
	if inbound.Protocol == model.WireGuard {
		host, _ := t.settingService.GetSubDomain()
		if host == "" {
			rawURI, _ := t.settingService.GetSubURI()
			if uri, err := url.Parse(rawURI); err == nil {
				host = uri.Hostname()
			}
		}
		if host == "" {
			host, _ = t.settingService.GetWebDomain()
		}
		if host == "" {
			host = hostname
		}
		if host != "" {
			if configs, err := SharedWireGuardSubscriptions(traffic.SharedClientID, host); err == nil && len(configs) == 1 {
				content = configs[0].Config
			}
		}
	} else if enabled, _ := t.settingService.GetSubEnable(); enabled {
		content, _, _ = t.buildSubscriptionURLs(traffic.Email)
	}
	if content != "" {
		if png, err := qrcode.Encode(content, qrcode.Medium, 512); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if _, err := bot.SendDocument(ctx, tu.Document(tu.ID(chatID), tu.FileFromBytes(png, "config-qr.png"))); err == nil {
				return
			}
		}
	}
	t.SendMsgToTgbot(chatID, "ارسال QR ممکن نشد. تنظیمات آدرس سرور و سابسکریپشن پنل را بررسی کنید.")
}

func panelClientReceipt(name string, inbound *model.Inbound, traffic xray.ClientTraffic, created, renewedAt int64, now time.Time) string {
	const dayMillis = int64(24 * time.Hour / time.Millisecond)
	used := traffic.Up + traffic.Down
	active := traffic.Enable && inbound.Enable &&
		(inbound.ExpiryTime <= 0 || inbound.ExpiryTime > now.UnixMilli()) &&
		(traffic.ExpiryTime <= 0 || traffic.ExpiryTime > now.UnixMilli()) &&
		(traffic.Total <= 0 || used < traffic.Total)
	status := "غیرفعال"
	if active {
		status = "فعال"
	}
	var message strings.Builder
	fmt.Fprintf(&message, "نام: %s\nشناسه کانفیگ: %d\nاینباند: %s — پورت %d\nوضعیت: %s\n",
		html.EscapeString(name), traffic.Id, html.EscapeString(inbound.Remark), inbound.Port, status)
	fmt.Fprintf(&message, "ساخت: %s\n", panelPersianDate(created))
	start := max(created, traffic.ValidityStart)
	renewed := "ثبت نشده"
	if lastRenewal := max(renewedAt, traffic.ValidityStart); lastRenewal > created {
		renewed = panelPersianDate(lastRenewal)
	}
	fmt.Fprintf(&message, "آخرین تمدید: %s\n", renewed)
	switch {
	case traffic.ExpiryTime > 0:
		remaining := max(int64(0), traffic.ExpiryTime-now.UnixMilli())
		duration := max(int64(0), traffic.ExpiryTime-start)
		if start > 0 {
			fmt.Fprintf(&message, "مدت: %d روز\n%s\n", (duration+dayMillis-1)/dayMillis, panelRemainingBar(remaining, duration))
		}
		fmt.Fprintf(&message, "روز باقی‌مانده: %d\nانقضا: %s\n", (remaining+dayMillis-1)/dayMillis, panelPersianDate(traffic.ExpiryTime))
	case traffic.ExpiryTime < 0:
		fmt.Fprintf(&message, "مدت: %d روز\nانقضا: پس از شروع اعتبار مشخص می‌شود\n", (-traffic.ExpiryTime+dayMillis-1)/dayMillis)
	default:
		message.WriteString("مدت و انقضا: نامحدود\n")
	}
	if traffic.Total > 0 {
		remaining := max(int64(0), traffic.Total-used)
		fmt.Fprintf(&message, "حجم کل: %s\nمصرف: %s\n%s\nحجم باقی‌مانده: %s\n",
			panelClientTraffic(traffic.Total), panelClientTraffic(used), panelRemainingBar(remaining, traffic.Total), panelClientTraffic(remaining))
	} else {
		fmt.Fprintf(&message, "حجم کل: نامحدود\nمصرف: %s\n", panelClientTraffic(used))
	}
	fmt.Fprintf(&message, "آخرین اتصال: %s", panelPersianDate(traffic.LastOnline))
	return message.String()
}

func panelClientTraffic(value int64) string {
	if value == 0 {
		return "0 GB"
	}
	return common.FormatTraffic(value)
}

func panelRemainingBar(remaining, total int64) string {
	filled := 0
	if total > 0 && remaining > 0 {
		filled = int(min(remaining, total) * 10 / total)
		filled = max(1, filled)
	}
	return "\u200e" + strings.Repeat("▰", filled) + strings.Repeat("▱", 10-filled) + "\u200e"
}

func panelPersianDate(timestamp int64) string {
	if timestamp <= 0 {
		return "ثبت نشده"
	}
	local := time.UnixMilli(timestamp).In(ptime.Iran())
	date := ptime.New(local)
	formatted := fmt.Sprintf("%d/%d/%d (%d %s) %s", date.Year(), int(date.Month()), date.Day(), date.Day(), date.Month(), local.Format("15:04"))
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return '۰' + r - '0'
		}
		return r
	}, formatted)
}
