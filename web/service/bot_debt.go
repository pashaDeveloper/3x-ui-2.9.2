package service

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
)

func botLastConnection(lastOnline int64) string {
	if lastOnline <= 0 {
		return "ثبت نشده"
	}
	return time.UnixMilli(lastOnline).Format("2006-01-02 15:04:05 MST")
}

func botDebtorPage(inbounds []*model.Inbound, page int) ([]xray.ClientTraffic, int) {
	const pageSize = 10
	var debtors []xray.ClientTraffic
	seen := make(map[string]bool)
	for _, inbound := range inbounds {
		for _, client := range inbound.ClientStats {
			if client.DebtPeriods > 0 {
				if client.SharedClientID != "" {
					if seen[client.SharedClientID] {
						continue
					}
					seen[client.SharedClientID] = true
				}
				debtors = append(debtors, client)
			}
		}
	}
	pages := (len(debtors) + pageSize - 1) / pageSize
	if page < 1 || page > pages {
		return nil, pages
	}
	return debtors[(page-1)*pageSize : min(page*pageSize, len(debtors))], pages
}

func (t *Tgbot) sendPanelClientList(chatID int64, page int, expired bool, messageID ...int) {
	title, action := adminBotDebtLabel, "panel_debt"
	if expired {
		title, action = "کاربران منقضی‌شده", "panel_expired"
	}
	admin, err := panelBotAdmin(chatID)
	if err != nil {
		t.SendMsgToTgbot(chatID, t.I18nBot("tgbot.wentWrong"))
		return
	}
	inbounds, err := t.inboundService.GetAllInboundsWithSharedUsage()
	if err != nil {
		t.SendMsgToTgbot(chatID, "دریافت فهرست ممکن نشد.")
		return
	}
	var clients []xray.ClientTraffic
	var pages int
	for _, inbound := range inbounds {
		inbound.ClientStats = slices.DeleteFunc(inbound.ClientStats, func(client xray.ClientTraffic) bool {
			return inbound.ClientOwnerID(client) != admin.Id
		})
	}
	if expired {
		const pageSize = 10
		now := time.Now().UnixMilli()
		var matches []xray.ClientTraffic
		for _, inbound := range inbounds {
			for _, client := range inbound.ClientStats {
				if client.ExpiryTime > 0 && client.ExpiryTime <= now {
					matches = append(matches, client)
				}
			}
		}
		pages = (len(matches) + pageSize - 1) / pageSize
		if page >= 1 && page <= pages {
			clients = matches[(page-1)*pageSize : min(page*pageSize, len(matches))]
		}
	} else {
		clients, pages = botDebtorPage(inbounds, page)
	}
	if len(clients) == 0 {
		t.SendMsgToTgbot(chatID, title+"\nدر این صفحه کاربری وجود ندارد.")
		return
	}
	rows := make([][]telego.InlineKeyboardButton, 0, len(clients)+1)
	for _, client := range clients {
		name := []rune(client.Email)
		label := fmt.Sprintf("%s · %d دوره", string(name[:min(45, len(name))]), client.DebtPeriods)
		if expired {
			label = fmt.Sprintf("%s · %s", string(name[:min(45, len(name))]), time.UnixMilli(client.ExpiryTime).Format("2006-01-02"))
		}
		rows = append(rows, tu.InlineKeyboardRow(tu.InlineKeyboardButton(label).
			WithCallbackData(t.encodeQuery("client_refresh "+client.Email))))
	}
	var navigation []telego.InlineKeyboardButton
	if page > 1 {
		navigation = append(navigation, tu.InlineKeyboardButton("قبلی").WithCallbackData(action+" "+strconv.Itoa(page-1)))
	}
	if page < pages {
		navigation = append(navigation, tu.InlineKeyboardButton("بعدی").WithCallbackData(action+" "+strconv.Itoa(page+1)))
	}
	if len(navigation) > 0 {
		rows = append(rows, navigation)
	}
	message := fmt.Sprintf("%s · %d/%d", title, page, pages)
	keyboard := tu.InlineKeyboard(rows...)
	if len(messageID) > 0 {
		t.editMessageTgBot(chatID, messageID[0], message, keyboard)
	} else {
		t.SendMsgToTgbot(chatID, message, keyboard)
	}
}
