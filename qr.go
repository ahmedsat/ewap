package main

import (
	"bytes"
	"image"

	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/skip2/go-qrcode"
)

func (c *Client) ShowQRCode() (err error) {

	c.w = new(app.Window)
	c.w.Option(
		app.Title("QR Code"),
	)
	go func() {

		var ops op.Ops

		img, err := qrImage(c.QrCode)
		if err != nil {
			return
		}

		qr := widget.Image{
			Src: paintImageOp(img),
			Fit: widget.Contain,
		}

		for {

			switch e := c.w.Event().(type) {
			case app.FrameEvent:
				gtx := app.NewContext(&ops, e)

				layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return qr.Layout(gtx)
				})

				e.Frame(gtx.Ops)

			case app.DestroyEvent:
				return
			}
		}
	}()

	return
}

func qrImage(text string) (image.Image, error) {
	png, err := qrcode.Encode(text, qrcode.Medium, 512)
	if err != nil {
		return nil, err
	}

	img, _, err := image.Decode(bytes.NewReader(png))
	return img, err
}

func paintImageOp(img image.Image) paint.ImageOp {
	return paint.NewImageOp(img)
}
