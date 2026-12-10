package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
	"gorm.io/gorm"
)

func panelClientCardKeyboard(id int) *telego.InlineKeyboardMarkup {
	button := func(label, action string) telego.InlineKeyboardButton {
		return tu.InlineKeyboardButton(label).WithCallbackData(fmt.Sprintf("pc:%s:%d", action, id))
	}
	return tu.InlineKeyboard(
		tu.InlineKeyboardRow(button("🔄 تمدید دوره (ریست حجم و زمان)", "renew")),
		tu.InlineKeyboardRow(button("فعال‌سازی", "on"), button("غیرفعال‌سازی", "off")),
		tu.InlineKeyboardRow(button("تسویه بدهی", "pay")),
		tu.InlineKeyboardRow(button("📋 کپی کانفیگ", "copy"), button("🔗 لینک اشتراک", "sub")),
		tu.InlineKeyboardRow(button("📷 نمایش QR / کپی تصویر", "r"), button("📥 دریافت QR", "q")),
		tu.InlineKeyboardRow(button("📥 دریافت کانفیگ", "file"), button("📋 اطلاعات", "info")),
		tu.InlineKeyboardRow(button("✏️ نام", "name"), button("📅 مدت", "days")),
		tu.InlineKeyboardRow(button("📦 حجم", "size"), button("🔌 پورت", "port")),
		tu.InlineKeyboardRow(button("➕ تمدید روز", "adddays"), button("➕ افزایش حجم", "addsize")),
		tu.InlineKeyboardRow(button("🗑️ حذف", "delete"), tu.InlineKeyboardButton("🏠 منوی اصلی").WithCallbackData("panel_home")),
		tu.InlineKeyboardRow(tu.InlineKeyboardButton("Backup / Restore").WithCallbackData("panel_backup")),
	)
}

type panelClientEdit struct {
	id      int
	action  string
	expires time.Time
}

var panelClientPrompts = map[string]string{
	"name":    "نام جدید را بفرستید.",
	"days":    "تعداد روز از امروز را بفرستید. صفر یعنی نامحدود.",
	"size":    "حجم جدید به گیگابایت را بفرستید. صفر یعنی نامحدود.",
	"port":    "پورت جدید را بفرستید. این تغییر روی همه کاربران همین اینباند اعمال می‌شود.",
	"adddays": "تعداد روز برای تمدید را بفرستید.",
	"addsize": "حجم اضافه به گیگابایت را بفرستید.",
}

func (t *Tgbot) handlePanelClientCardAction(chatID int64, id int, action string) {
	t.panelClientEdits.Delete(chatID)
	var traffic xray.ClientTraffic
	if err := panelBotClients(chatID).First(&traffic, "client_traffics.id = ?", id).Error; err != nil {
		t.SendMsgToTgbot(chatID, "اطلاعات این کاربر در دسترس نیست.")
		return
	}
	switch action {
	case "r", "info":
		t.sendPanelClientReceipt(chatID, id, action == "r")
	case "sub", "copy", "file", "q":
		inbound, err := t.inboundService.GetInbound(traffic.InboundId)
		if err != nil {
			t.SendMsgToTgbot(chatID, "اینباند کاربر در دسترس نیست.")
			return
		}
		name := traffic.Email
		if traffic.SharedClientID != "" {
			var account model.SharedClient
			if err := database.GetDB().First(&account, "id = ?", traffic.SharedClientID).Error; err == nil {
				name = account.Name
			}
		}
		subscription, config, suffix := t.panelClientConfig(inbound, traffic)
		switch {
		case action == "sub":
			if subscription != "" && utf8.RuneCountInString(subscription) <= 1024 {
				if qr, err := panelNamedQR(subscription, "", "Subscription"); err == nil {
					if err := sendPanelQRPhoto(chatID, qr, "<code>"+html.EscapeString(subscription)+"</code>", nil); err == nil {
						return
					}
				}
			}
			t.sendPanelConfigText(chatID, name, subscription, ".txt")
			if subscription != "" {
				t.sendPanelNamedQR(chatID, "", "Subscription", "subscription", subscription)
			}
		case config == "":
			t.SendMsgToTgbot(chatID, "کانفیگ کاربر در دسترس نیست.")
		case action == "copy":
			t.sendPanelConfigText(chatID, name, config, suffix)
		case action == "q":
			t.sendPanelNamedQR(chatID, name, strings.ToUpper(string(inbound.Protocol)), string(inbound.Protocol), config)
		default:
			if err := sendPanelConfigDocument(chatID, []byte(config), panelConfigFilename(name, "config")+suffix, name); err != nil {
				t.SendMsgToTgbot(chatID, "ارسال کانفیگ ممکن نشد.")
			}
		}
	case "delete", "renew":
		label, text := "حذف", "این کاربر حذف شود؟"
		confirmation := fmt.Sprintf("pc:deleteok:%d", id)
		if action == "renew" {
			label, text = "تمدید دوره", "دوره جدید شروع و مصرف فعلی صفر شود؟"
			confirmation = fmt.Sprintf("pc:renewok:%d:%d", id, traffic.ValidityStart)
		}
		t.sendMsgToTgbot(chatID, text, tu.InlineKeyboard(tu.InlineKeyboardRow(
			tu.InlineKeyboardButton(label).WithCallbackData(confirmation),
			tu.InlineKeyboardButton("لغو").WithCallbackData(fmt.Sprintf("pc:r:%d", id)),
		)), false)
	case "on", "off", "deleteok":
		t.applyPanelClientCardEdit(chatID, traffic, action, "")
	default:
		prompt := panelClientPrompts[action]
		if action == "pay" {
			if traffic.DebtPeriods <= 0 {
				t.SendMsgToTgbot(chatID, "این کاربر بدهی ثبت‌شده ندارد.")
				return
			}
			prompt = fmt.Sprintf("دوره‌های بدهکار: %d. تعداد دوره‌های تسویه‌شده را بفرستید.", traffic.DebtPeriods)
		}
		if prompt != "" {
			t.panelCreates.Delete(chatID)
			t.panelClientEdits.Store(chatID, &panelClientEdit{id: id, action: action, expires: time.Now().Add(10 * time.Minute)})
			t.SendMsgToTgbot(chatID, prompt+" برای لغو /cancel را بفرستید.")
		}
	}
}

func (t *Tgbot) confirmPanelClientRenewal(chatID int64, id int, expectedStart int64) {
	var traffic xray.ClientTraffic
	if err := panelBotClients(chatID).First(&traffic, "client_traffics.id = ?", id).Error; err != nil {
		t.SendMsgToTgbot(chatID, "اطلاعات این کاربر در دسترس نیست.")
		return
	}
	if traffic.ValidityStart != expectedStart {
		t.SendMsgToTgbot(chatID, "دوره کاربر تغییر کرده است. کارت کاربر را دوباره باز کنید.")
		return
	}
	t.applyPanelClientCardEdit(chatID, traffic, "renewok", "")
}

func (t *Tgbot) handlePanelClientEdit(chatID int64, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") {
		return false
	}
	value, ok := t.panelClientEdits.LoadAndDelete(chatID)
	if !ok {
		return false
	}
	edit := value.(*panelClientEdit)
	if time.Now().After(edit.expires) {
		t.SendMsgToTgbot(chatID, "مهلت این درخواست تمام شد.")
		return true
	}
	var traffic xray.ClientTraffic
	if err := panelBotClients(chatID).First(&traffic, "client_traffics.id = ?", edit.id).Error; err != nil {
		t.SendMsgToTgbot(chatID, "اطلاعات این کاربر در دسترس نیست.")
		return true
	}
	t.applyPanelClientCardEdit(chatID, traffic, edit.action, text)
	return true
}

func (t *Tgbot) applyPanelClientCardEdit(chatID int64, traffic xray.ClientTraffic, action, text string) {
	inbound, err := t.inboundService.GetInbound(traffic.InboundId)
	deleted := action == "deleteok"
	if err == nil {
		err = t.editPanelClientCard(inbound, traffic, action, text)
	}
	if err != nil {
		logger.Warning("Panel bot client action failed:", action, traffic.Id, err)
		t.SendMsgToTgbot(chatID, "تغییر انجام نشد. مقدار واردشده و وضعیت کاربر را بررسی کنید.")
		return
	}
	if deleted {
		t.SendMsgToTgbot(chatID, "کاربر حذف شد.")
		return
	}
	t.sendPanelClientReceipt(chatID, traffic.Id, true)
}

func (t *Tgbot) editPanelClientCard(inbound *model.Inbound, traffic xray.ClientTraffic, action, text string) error {
	const day = int64(24 * time.Hour / time.Millisecond)
	now := time.Now().UnixMilli()
	normalizeDigit := func(r rune) rune {
		switch {
		case r >= '۰' && r <= '۹':
			return '0' + r - '۰'
		case r >= '٠' && r <= '٩':
			return '0' + r - '٠'
		default:
			return r
		}
	}
	number, numberErr := strconv.ParseInt(strings.Map(normalizeDigit, text), 10, 64)
	switch action {
	case "name":
		if utf8.RuneCountInString(text) > 80 || strings.ContainsAny(text, "\x00<>") || strings.ContainsFunc(text, unicode.IsSpace) {
			return errors.New("invalid client name")
		}
	case "days", "adddays":
		if numberErr != nil || number < 0 || number > 3650 || (action == "adddays" && number == 0) {
			return errors.New("invalid number of days")
		}
	case "size", "addsize":
		if numberErr != nil || number < 0 || number > 1048576 || (action == "addsize" && number == 0) {
			return errors.New("invalid quota")
		}
	case "port":
		if numberErr != nil || number < 1 || number > 65535 {
			return errors.New("invalid port")
		}
		inbound.Port = int(number)
		_, restart, err := t.inboundService.UpdateInbound(inbound)
		if err == nil && restart {
			t.xrayService.SetToNeedRestart()
		}
		return err
	case "pay":
		if numberErr != nil || number <= 0 || number > int64(traffic.DebtPeriods) {
			return errors.New("invalid number of paid periods")
		}
		if traffic.SharedClientID == "" {
			return t.inboundService.SettleClientDebt(inbound.Id, traffic.Email, traffic.DebtPeriods, int(number))
		}
		result := database.GetDB().Model(&traffic).Where("debt_periods = ?", traffic.DebtPeriods).
			Update("debt_periods", traffic.DebtPeriods-int(number))
		if result.Error == nil && result.RowsAffected != 1 {
			return ErrClientDebtChanged
		}
		return result.Error
	}

	if traffic.SharedClientID != "" && (inbound.Protocol == model.WireGuard ||
		(action != "on" && action != "off" && action != "deleteok")) {
		return t.editPanelSharedClient(inbound, traffic, action, text, number, now)
	}
	var restart bool
	var err error
	switch action {
	case "on", "off":
		_, restart, err = t.inboundService.SetClientEnableByEmail(traffic.Email, action == "on")
	case "deleteok":
		err = t.deletePanelProxyClient(inbound, traffic)
		restart = true
	case "renewok":
		err = t.inboundService.RenewClient(inbound.Id, traffic.Email, traffic.ValidityStart)
		restart = true
	default:
		_, client, lookupErr := t.inboundService.GetClientByEmail(traffic.Email)
		if lookupErr != nil {
			return lookupErr
		}
		oldID := inbound.ClientID(*client)
		switch action {
		case "name":
			client.Email = text
		case "days":
			client.ExpiryTime = 0
			if number > 0 {
				client.ExpiryTime = now + number*day
			}
		case "adddays":
			client.ExpiryTime = max(now, client.ExpiryTime) + number*day
		case "size":
			client.TotalGB = number << 30
		case "addsize":
			if client.TotalGB <= 0 || client.TotalGB > (1048576-number)<<30 {
				return errors.New("quota cannot be increased")
			}
			client.TotalGB += number << 30
		}
		settings, err := json.Marshal(map[string][]model.Client{"clients": {*client}})
		if err != nil {
			return err
		}
		restart, err = t.inboundService.UpdateInboundClient(&model.Inbound{Id: inbound.Id, Settings: string(settings)}, oldID)
		if err != nil {
			return err
		}
	}
	if err == nil && restart {
		t.xrayService.SetToNeedRestart()
	}
	return err
}

func (t *Tgbot) deletePanelProxyClient(inbound *model.Inbound, traffic xray.ClientTraffic) error {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return err
	}
	var clients []json.RawMessage
	if err := json.Unmarshal(settings["clients"], &clients); err != nil {
		return err
	}
	remaining := make([]json.RawMessage, 0, len(clients))
	for _, entry := range clients {
		var client struct{ Email string }
		if err := json.Unmarshal(entry, &client); err != nil {
			return err
		}
		if client.Email != traffic.Email {
			remaining = append(remaining, entry)
		}
	}
	if len(remaining) == len(clients) {
		return gorm.ErrRecordNotFound
	}
	settings["clients"], _ = json.Marshal(remaining)
	encoded, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		result := tx.Model(inbound).Where("settings = ?", inbound.Settings).Update("settings", string(encoded))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("inbound settings changed")
		}
		if err := t.inboundService.DelClientIPs(tx, traffic.Email); err != nil {
			return err
		}
		return tx.Delete(&traffic).Error
	})
}

func (t *Tgbot) editPanelSharedClient(inbound *model.Inbound, traffic xray.ClientTraffic, action, text string, number, now int64) error {
	const day = int64(24 * time.Hour / time.Millisecond)
	err := database.GetDB().Transaction(func(tx *gorm.DB) error {
		var account model.SharedClient
		if err := tx.First(&account, "id = ?", traffic.SharedClientID).Error; err != nil {
			return err
		}
		switch action {
		case "on", "off", "deleteok":
			var settings map[string]json.RawMessage
			if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
				return err
			}
			var peers []WireGuardPeer
			if err := json.Unmarshal(settings["peers"], &peers); err != nil {
				return err
			}
			found := false
			updated := make([]WireGuardPeer, 0, len(peers))
			for _, peer := range peers {
				if peer.SharedClientID == account.ID {
					found = true
					if action == "deleteok" {
						continue
					}
					peer.Disabled = action == "off"
				}
				updated = append(updated, peer)
			}
			if !found {
				return gorm.ErrRecordNotFound
			}
			settings["peers"], _ = json.Marshal(updated)
			encoded, err := json.Marshal(settings)
			if err != nil {
				return err
			}
			result := tx.Model(inbound).Where("settings = ?", inbound.Settings).Update("settings", string(encoded))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("inbound settings changed")
			}
			if action == "deleteok" {
				return tx.Delete(&traffic).Error
			}
			return tx.Model(&traffic).Update("enable", action == "on").Error
		case "name":
			return tx.Model(&account).Update("name", text).Error
		case "days", "adddays":
			expiry := int64(0)
			if action == "adddays" {
				expiry = max(now, account.ExpiryTime) + number*day
			} else if number > 0 {
				expiry = now + number*day
			}
			return tx.Model(&account).Update("expiry_time", expiry).Error
		case "size", "addsize":
			size := number << 30
			if action == "addsize" {
				if account.Total <= 0 || account.Total > (1048576-number)<<30 {
					return errors.New("quota cannot be increased")
				}
				size += account.Total
			}
			return tx.Model(&account).Update("total", size).Error
		case "renewok":
			start := max(now, traffic.ValidityStart+1)
			update := tx.Model(&traffic).Where("validity_start = ?", traffic.ValidityStart).
				Update("enable", true)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return ErrClientDebtChanged
			}
			period := int64(0)
			if account.ExpiryTime > 0 {
				period = max(day, account.ExpiryTime-max(account.CreatedAt, account.ValidityStart))
			}
			expiry := int64(0)
			if period > 0 {
				expiry = start + period
			}
			if err := tx.Model(&account).Updates(map[string]any{
				"up": 0, "down": 0, "expiry_time": expiry, "validity_start": start,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&xray.ClientTraffic{}).Where("shared_client_id = ?", account.ID).
				Updates(map[string]any{"up": 0, "down": 0}).Error; err != nil {
				return err
			}
			return tx.Model(&traffic).Updates(map[string]any{
				"validity_start": start, "debt_periods": gorm.Expr("debt_periods + 1"),
			}).Error
		}
		return errors.New("unknown client action")
	})
	if err == nil {
		t.xrayService.SetToNeedRestart()
	}
	return err
}
