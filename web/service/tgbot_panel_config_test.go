package service

import (
	"bytes"
	"image/color"
	"image/png"
	"testing"

	"github.com/skip2/go-qrcode"
)

func TestPanelNamedQRKeepsCodeAndDrawsLabel(t *testing.T) {
	const payload = "vless://example"
	labeled, err := panelNamedQR(payload, "کاربر_۱", "VLESS")
	if err != nil {
		t.Fatal(err)
	}
	canvas, err := png.Decode(bytes.NewReader(labeled))
	if err != nil {
		t.Fatal(err)
	}
	code, err := qrcode.New(payload, qrcode.Highest)
	if err != nil {
		t.Fatal(err)
	}
	modules := code.Bitmap()
	module := 636 / len(modules)
	side := len(modules) * module
	left, top := 42+(660-side)/2, 138+(660-side)/2
	badgeModules := max(3, (len(modules)-8)/6)
	badgeStart := (len(modules) - badgeModules) / 2
	for y, row := range modules {
		for x, black := range row {
			if x >= badgeStart && x < badgeStart+badgeModules && y >= badgeStart && y < badgeStart+badgeModules {
				continue
			}
			at := color.GrayModel.Convert(canvas.At(left+x*module+module/2, top+y*module+module/2))
			if (at == (color.Gray{Y: 0})) != black {
				t.Fatalf("QR module changed at %d,%d", x, y)
			}
		}
	}
	left, top = left+badgeStart*module, top+badgeStart*module
	for y := top; y < top+badgeModules*module; y++ {
		for x := left; x < left+badgeModules*module; x++ {
			r, g, b, _ := canvas.At(x, y).RGBA()
			if r > g && r > b {
				return
			}
		}
	}
	t.Fatal("brand was not drawn in the center badge")
}
