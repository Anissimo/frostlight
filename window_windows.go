package main

import (
	"os/exec"
	"syscall"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows/registry"
)

// darkTaskbar: тема панели задач, а не окон
func darkTaskbar() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	light, _, err := key.GetIntegerValue("SystemUsesLightTheme")
	return err == nil && light == 0
}

// setIcon: на тёмной панели белая снежинка, на светлой чёрная, тема проверяется на ходу
func setIcon() {
	dark := darkTaskbar()
	systray.SetIcon(ico(snowflake(dark)))
	go func() {
		for range time.Tick(3 * time.Second) {
			if now := darkTaskbar(); now != dark {
				dark = now
				systray.SetIcon(ico(snowflake(dark)))
			}
		}
	}()
}

func hideWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
