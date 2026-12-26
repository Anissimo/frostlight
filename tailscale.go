package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"time"
)

var loginURL = regexp.MustCompile(`https://login\.tailscale\.com/\S+`)

func tailscalePath() string {
	candidates := []string{"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale"}
	if runtime.GOOS == "windows" {
		candidates = []string{filepath.Join(os.Getenv("ProgramFiles"), "Tailscale", "tailscale.exe")}
	}
	for _, path := range candidates {
		if exists(path) {
			return path
		}
	}
	path, _ := exec.LookPath("tailscale")
	return path
}

func tailscaleRunning(path string) bool {
	command := exec.Command(path, "status", "--json")
	hideWindow(command)
	output, err := command.Output()
	if err != nil {
		return false
	}
	var status struct{ BackendState string }
	return json.Unmarshal(output, &status) == nil && status.BackendState == "Running"
}

// serverVisible только открывает соединение: спящий сервер от этого не просыпается
func serverVisible(address string) bool {
	conn, err := net.DialTimeout("tcp", address, 4*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// installTailscale ставит официальный клиент: пароль и аккаунт человек вводит только на сайте Tailscale
func installTailscale() error {
	if runtime.GOOS != "windows" {
		return openURL("https://tailscale.com/download/mac")
	}
	data, err := fetch("https://pkgs.tailscale.com/stable/tailscale-setup-latest.exe")
	if err != nil {
		return err
	}
	path := filepath.Join(os.TempDir(), "tailscale-setup-latest.exe")
	if err := os.WriteFile(path, data, 0o755); err != nil {
		return err
	}
	// Установщик подписан Tailscale, Windows сама спросит подтверждение
	return exec.Command("cmd", "/c", "start", "", path).Run()
}

// tailscaleLogin открывает в браузере вход или регистрацию и ждёт завершения
func tailscaleLogin(path string) error {
	command := exec.Command(path, "up")
	hideWindow(command)
	stderr, err := command.StderrPipe()
	if err != nil {
		return err
	}
	command.Stdout = nil
	if err := command.Start(); err != nil {
		return err
	}
	timer := time.AfterFunc(10*time.Minute, func() { _ = command.Process.Kill() })
	defer timer.Stop()
	scanner := bufio.NewScanner(stderr)
	for scanner.Scan() {
		if url := loginURL.FindString(scanner.Text()); url != "" {
			if err := openURL(url); err != nil {
				return err
			}
		}
	}
	if err := command.Wait(); err != nil && !tailscaleRunning(path) {
		return errors.New("вход не завершён: открой Tailscale и войди там, потом повтори")
	}
	return nil
}
