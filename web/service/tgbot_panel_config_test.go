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
	code, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	original := code.Image(512)
	left := (canvas.Bounds().Dx() - original.Bounds().Dx()) / 2
	for y := 0; y < original.Bounds().Dy(); y++ {
		for x := 0; x < original.Bounds().Dx(); x++ {
			if color.GrayModel.Convert(canvas.At(left+x, y+80)) != color.GrayModel.Convert(original.At(x, y)) {
				t.Fatalf("QR pixel changed at %d,%d", x, y)
			}
		}
	}
	for y := 0; y < 42; y++ {
		for x := 0; x < canvas.Bounds().Dx(); x++ {
			if color.GrayModel.Convert(canvas.At(x, y)) != (color.Gray{Y: 255}) {
				return
			}
		}
	}
	t.Fatal("account name was not drawn")
}
