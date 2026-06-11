package main

import (
	"os"
	"os/exec"
)

func ShowQrCode(s string) (err error) {
	// qrencode -o - hi | feh -
	qrGen := exec.Command("qrencode",
		"-o", "-",
		s,
	)
	qrView := exec.Command("feh", "-")

	r, w, err := os.Pipe()
	if err != nil {
		return
	}

	qrView.Stdin = r
	qrGen.Stdout = w

	err = qrGen.Start()
	if err != nil {
		return
	}

	err = qrView.Start()
	if err != nil {
		return
	}

	return nil
}
