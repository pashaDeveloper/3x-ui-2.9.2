package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/benoitkugler/textprocessing/fribidi"
	"github.com/go-fonts/dejavu/dejavusans"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
	"github.com/skip2/go-qrcode"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var panelConfigLinkGenerator func(model.Inbound, string, string) string

// SetPanelConfigLinkGenerator wires the panel bot to the subscription link generator before startup.
func SetPanelConfigLinkGenerator(generator func(model.Inbound, string, string) string) {
	panelConfigLinkGenerator = generator
}

func (t *Tgbot) panelClientConfig(inbound *model.Inbound, traffic xray.ClientTraffic) (subscription, config, suffix string) {
	subID := traffic.SharedClientID
	if subID == "" {
		if _, client, err := t.inboundService.GetClientByEmail(traffic.Email); err == nil {
			subID = client.SubID
		}
	}
	subURL, _ := t.buildSubscriptionURLsForID(subID)
	host := ""
	if parsed, err := url.Parse(subURL); err == nil {
		host = parsed.Hostname()
	}
	if host == "" {
		host, _ = t.settingService.GetWebDomain()
	}
	if host == "" {
		host = hostname
	}
	if enabled, _ := t.settingService.GetSubEnable(); enabled && subID != "" {
		subscription = subURL
	}

	if inbound.Protocol == model.WireGuard {
		var settings struct {
			SecretKey string
			Peers     []WireGuardPeer
		}
		if err := json.Unmarshal([]byte(inbound.Settings), &settings); err == nil {
			for _, peer := range settings.Peers {
				email, err := wireGuardStatsEmail(settings.SecretKey, peer.PublicKey)
				if err != nil || email != traffic.Email || peer.SharedClientID != traffic.SharedClientID || peer.SubID == "" {
					continue
				}
				if info, found, err := wireGuardPeerConfig(inbound, host, peer.SubID, true); err == nil && found {
					return subscription, info.Config, ".conf"
				}
				break
			}
		}
		return subscription, "", ".conf"
	}

	link := ""
	if panelConfigLinkGenerator != nil {
		if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
			host = "[" + host + "]"
		}
		link = panelConfigLinkGenerator(*inbound, traffic.Email, host)
	}
	return subscription, link, ".txt"
}

func sendPanelQRPhoto(chatID int64, data []byte, caption string, keyboard *telego.InlineKeyboardMarkup) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := bot.SendPhoto(ctx, &telego.SendPhotoParams{
		ChatID: tu.ID(chatID), Photo: tu.FileFromBytes(data, "config-qr.png"),
		Caption: caption, ParseMode: "HTML", ReplyMarkup: keyboard,
	})
	return err
}

func (t *Tgbot) sendPanelConfigText(chatID int64, name, value, suffix string) {
	if value == "" {
		t.SendMsgToTgbot(chatID, "این گزینه در دسترس نیست.")
		return
	}
	if len(value) <= 3500 {
		t.SendMsgToTgbot(chatID, "<code>"+html.EscapeString(value)+"</code>")
	} else if err := sendPanelConfigDocument(chatID, []byte(value), panelConfigFilename(name, "config")+suffix, name); err != nil {
		t.SendMsgToTgbot(chatID, "ارسال کانفیگ ممکن نشد.")
	}
}

func (t *Tgbot) sendPanelNamedQR(chatID int64, name, label, slug, content string) {
	data, err := panelNamedQR(content, name, label)
	if err == nil {
		filename, caption := slug+"-qr.png", label
		if name != "" {
			filename, caption = panelConfigFilename(name, slug)+"-qr.png", name+" · "+label
		}
		err = sendPanelConfigDocument(chatID, data, filename, caption)
	}
	if err != nil {
		t.SendMsgToTgbot(chatID, "ارسال QR "+html.EscapeString(label)+" ممکن نشد.")
	}
}

func panelConfigFilename(name, suffix string) string {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, name)
	runes := []rune(safe)
	return string(runes[:min(40, len(runes))]) + "-" + suffix
}

func sendPanelConfigDocument(chatID int64, data []byte, filename, caption string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	document := tu.Document(tu.ID(chatID), tu.FileFromBytes(data, filename))
	document.Caption = caption
	_, err := bot.SendDocument(ctx, document)
	return err
}

var panelQRFont = sync.OnceValues(func() (*opentype.Font, error) {
	return opentype.Parse(dejavusans.TTF)
})

func panelNamedQR(content, name, label string) ([]byte, error) {
	qr, err := qrcode.New(content, qrcode.Highest)
	badgeFraction := 6
	if err != nil {
		qr, err = qrcode.New(content, qrcode.Medium)
		badgeFraction = 9
	}
	if err != nil {
		return nil, err
	}
	ttf, err := panelQRFont()
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(ttf, &opentype.FaceOptions{Size: 31, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	const width = 744
	card := image.Rect(42, 138, 702, 798)
	pill := image.Rect(42, 42, 702, 108)
	canvas := image.NewRGBA(image.Rect(0, 0, width, 840))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	border, fill, ink := color.RGBA{225, 141, 148, 255}, color.RGBA{255, 239, 240, 255}, color.RGBA{169, 30, 42, 255}
	title := name
	if title == "" {
		title = label
	}
	drawQRRoundedRect(canvas, card, 48, color.RGBA{229, 229, 229, 255})
	drawQRRoundedRect(canvas, card.Inset(3), 45, color.RGBA{255, 255, 255, 255})
	drawQRRoundedRect(canvas, pill, 33, border)
	drawQRRoundedRect(canvas, pill.Inset(3), 30, fill)

	titleRunes := []rune(strings.TrimSpace(title))
	for len(titleRunes) > 0 && font.MeasureString(face, string(titleRunes)).Ceil() > pill.Dx()-48 {
		titleRunes = titleRunes[:len(titleRunes)-1]
	}
	var direction fribidi.ParType = fribidi.ON
	visual, _ := fribidi.LogicalToVisual(fribidi.DefaultFlags, titleRunes, &direction)
	drawer := font.Drawer{Dst: canvas, Src: image.NewUniform(ink), Face: face}
	title = string(visual.Str)
	drawer.Dot = fixed.P((width-drawer.MeasureString(title).Ceil())/2, 86)
	drawer.DrawString(title)

	bitmap := qr.Bitmap()
	module := (card.Dx() - 24) / len(bitmap)
	side := len(bitmap) * module
	origin := image.Pt(card.Min.X+(card.Dx()-side)/2, card.Min.Y+(card.Dy()-side)/2)
	for y, row := range bitmap {
		for x, black := range row {
			if black {
				at := origin.Add(image.Pt(x*module, y*module))
				draw.Draw(canvas, image.Rectangle{Min: at, Max: at.Add(image.Pt(module, module))}, image.Black, image.Point{}, draw.Src)
			}
		}
	}

	// Align the badge to the module grid to avoid partially covering adjacent modules.
	badgeModules := max(3, (len(bitmap)-8)/badgeFraction)
	badgeStart := (len(bitmap) - badgeModules) / 2
	badgeMin := origin.Add(image.Pt(badgeStart*module, badgeStart*module))
	badgeSide := badgeModules * module
	badge := image.Rectangle{Min: badgeMin, Max: badgeMin.Add(image.Pt(badgeSide, badgeSide))}
	draw.Draw(canvas, badge, image.White, image.Point{}, draw.Src)
	brandFace, err := opentype.NewFace(ttf, &opentype.FaceOptions{Size: float64(badgeSide) / 5.2, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer brandFace.Close()
	brand := font.Drawer{Dst: canvas, Src: image.NewUniform(ink), Face: brandFace}
	const mark = "V2-PASHA"
	metrics := brandFace.Metrics()
	brand.Dot = fixed.P(badge.Min.X+(badge.Dx()-brand.MeasureString(mark).Ceil())/2,
		badge.Min.Y+badge.Dy()/2+(metrics.Ascent-metrics.Descent).Round()/2)
	brand.DrawString(mark)

	var data bytes.Buffer
	if err := png.Encode(&data, canvas); err != nil {
		return nil, fmt.Errorf("encode labeled QR: %w", err)
	}
	return data.Bytes(), nil
}

func drawQRRoundedRect(dst *image.RGBA, rect image.Rectangle, radius int, fill color.RGBA) {
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			dx := x - min(max(x, rect.Min.X+radius), rect.Max.X-radius-1)
			dy := y - min(max(y, rect.Min.Y+radius), rect.Max.Y-radius-1)
			if dx*dx+dy*dy <= radius*radius {
				dst.SetRGBA(x, y, fill)
			}
		}
	}
}
