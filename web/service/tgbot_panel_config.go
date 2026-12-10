package service

import (
	"bytes"
	"context"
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

func (t *Tgbot) sendPanelClientConfigs(chatID int64, name string, inbound *model.Inbound, traffic xray.ClientTraffic) {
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
		t.SendMsgToTgbot(chatID, "لینک سابسکریپشن\n<code>"+html.EscapeString(subURL)+"</code>")
		t.sendPanelNamedQR(chatID, name, "سابسکریپشن", "subscription", subURL)
	} else {
		t.SendMsgToTgbot(chatID, "لینک سابسکریپشن در دسترس نیست. فعال‌بودن سابسکریپشن را در پنل بررسی کنید.")
	}

	if inbound.Protocol == model.WireGuard {
		configs, err := SharedWireGuardSubscriptions(traffic.SharedClientID, host)
		if err != nil || len(configs) != 1 {
			t.SendMsgToTgbot(chatID, "دریافت کانفیگ WireGuard ممکن نشد.")
			return
		}
		config := configs[0].Config
		if err := sendPanelConfigDocument(chatID, []byte(config), panelConfigFilename(name, "wireguard")+".conf", name+" · WireGuard"); err != nil {
			t.SendMsgToTgbot(chatID, "ارسال فایل کانفیگ WireGuard ممکن نشد.")
		}
		t.sendPanelNamedQR(chatID, name, "WireGuard", "wireguard", config)
		return
	}

	protocol := strings.ToUpper(string(inbound.Protocol))
	link := ""
	if panelConfigLinkGenerator != nil {
		if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
			host = "[" + host + "]"
		}
		link = panelConfigLinkGenerator(*inbound, traffic.Email, host)
	}
	if link == "" {
		t.SendMsgToTgbot(chatID, "ساخت لینک مستقیم "+html.EscapeString(protocol)+" ممکن نشد.")
		return
	}
	if len(link) <= 3500 {
		t.SendMsgToTgbot(chatID, "کانفیگ "+protocol+"\n<code>"+html.EscapeString(link)+"</code>")
	} else if err := sendPanelConfigDocument(chatID, []byte(link), panelConfigFilename(name, string(inbound.Protocol))+".txt", name+" · "+protocol); err != nil {
		t.SendMsgToTgbot(chatID, "ارسال فایل کانفیگ "+protocol+" ممکن نشد.")
	}
	t.sendPanelNamedQR(chatID, name, protocol, string(inbound.Protocol), link)
}

func (t *Tgbot) sendPanelNamedQR(chatID int64, name, label, slug, content string) {
	data, err := panelNamedQR(content, name, label)
	if err == nil {
		err = sendPanelConfigDocument(chatID, data, panelConfigFilename(name, slug)+"-qr.png", name+" · "+label)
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
	qr, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	code := qr.Image(512)
	ttf, err := panelQRFont()
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(ttf, &opentype.FaceOptions{Size: 24, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	lines := []string{name, label}
	width := code.Bounds().Dx()
	for i, line := range lines {
		var direction fribidi.ParType = fribidi.ON
		visual, _ := fribidi.LogicalToVisual(fribidi.DefaultFlags, []rune(line), &direction)
		lines[i] = string(visual.Str)
		width = max(width, font.MeasureString(face, lines[i]).Ceil()+32)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, code.Bounds().Dy()+88))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	codeLeft := (width - code.Bounds().Dx()) / 2
	draw.Draw(canvas, code.Bounds().Add(image.Pt(codeLeft, 80)), code, code.Bounds().Min, draw.Src)
	drawer := font.Drawer{Dst: canvas, Src: image.NewUniform(color.RGBA{R: 18, G: 26, B: 38, A: 255}), Face: face}
	for i, line := range lines {
		drawer.Dot = fixed.P((width-drawer.MeasureString(line).Ceil())/2, 33+i*31)
		drawer.DrawString(line)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, canvas); err != nil {
		return nil, fmt.Errorf("encode labeled QR: %w", err)
	}
	return data.Bytes(), nil
}
