package app

type FrontEnd interface {
	ShowQRCode(text string)
	HideQRCode()
}
