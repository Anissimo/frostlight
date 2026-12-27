//go:build !windows

package main

import (
	"os/exec"

	"fyne.io/systray"
)

// setIcon: macOS сама перекрашивает шаблонный значок под тему
func setIcon() {
	picture := pngBytes(snowflake(false))
	systray.SetTemplateIcon(picture, picture)
}

func hideWindow(*exec.Cmd) {}
