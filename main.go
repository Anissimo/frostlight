package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/ncruces/zenity"
)

// Задаются при сборке через -ldflags
var (
	version     = "1.1.0"
	manifestURL = ""
)

const title = "Frostlight"

type Settings struct {
	Launcher string `json:"launcher"`
	Folder   string `json:"folder"`
	Game     string `json:"game"` // куда поставили в последний раз
}

var (
	settings Settings
	busy     sync.Mutex
	status   *systray.MenuItem
)

func settingsPath() string { return appData("Frostlight", "settings.json") }

func loadSettings() {
	if data, err := os.ReadFile(settingsPath()); err == nil {
		_ = json.Unmarshal(data, &settings)
	}
}

func saveSettings() {
	data, _ := json.Marshal(settings)
	_ = os.MkdirAll(filepath.Dir(settingsPath()), 0o755)
	_ = os.WriteFile(settingsPath(), data, 0o644)
}

func source() string {
	if url := os.Getenv("FROSTLIGHT_MANIFEST"); url != "" {
		return url
	}
	return manifestURL
}

func openURL(url string) error {
	if runtime.GOOS == "windows" {
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
	return exec.Command("open", url).Start()
}

func info(text string) { _ = zenity.Info(text, zenity.Title(title)) }

func ask(text, yes string) bool {
	return zenity.Question(text, zenity.Title(title), zenity.OKLabel(yes), zenity.CancelLabel("Потом")) == nil
}

func chooseLauncher() bool {
	choice, err := zenity.List("Каким лаунчером ты играешь?", Launchers, zenity.Title(title), zenity.DisallowEmpty())
	if err != nil {
		return false
	}
	if choice == Custom {
		folder, err := zenity.SelectFile(zenity.Directory(), zenity.Title("Выбери папку Minecraft своего лаунчера (в ней лежит versions)"))
		if err != nil {
			return false
		}
		settings.Folder = folder
	}
	settings.Launcher = choice
	settings.Game = ""
	saveSettings()
	return true
}

func install() error {
	if settings.Launcher == "" && !chooseLauncher() {
		return nil
	}
	manifest, err := LoadManifest(source())
	if err != nil {
		return err
	}
	if manifest.Installer != "" && manifest.Installer != version &&
		ask("Есть новая версия установщика "+manifest.Installer+". Открыть страницу загрузки?", "Открыть") {
		return openURL(manifest.InstallerPage)
	}
	if !ask("Поставить сборку "+manifest.Version+" для "+settings.Launcher+"?\n\nЗакрой игру перед продолжением. Миры и личные настройки не трогаются.", "Поставить") {
		return nil
	}
	busyDialog, err := zenity.Progress(zenity.Title(title), zenity.Pulsate(), zenity.NoCancel())
	if err != nil {
		return err
	}
	_ = busyDialog.Text("Готовлю отдельную версию игры. Первый раз это несколько минут.")
	game, err := GameDir(settings.Launcher, manifest, settings.Folder)
	_ = busyDialog.Close()
	if errors.Is(err, errImport) {
		if ask("Профиля ещё нет. Открою файл сборки для скачивания: в CurseForge нажми Create Custom Profile, затем Import и выбери его. После импорта нажми здесь «Установить или обновить» ещё раз.", "Скачать") {
			return openURL(manifest.CurseForgeZip)
		}
		return nil
	}
	if err != nil {
		return err
	}
	dialog, err := zenity.Progress(zenity.Title(title), zenity.NoCancel())
	if err != nil {
		return err
	}
	err = Apply(game, manifest, func(done, total int) {
		_ = dialog.Text(fmt.Sprintf("Файл %d из %d", done, total))
		_ = dialog.Value(done * 100 / max(total, 1))
	})
	_ = dialog.Close()
	if err != nil {
		return err
	}
	settings.Game = game
	saveSettings()
	info("Готово, сборка " + manifest.Version + ".\n\n" + playHint(game) + "\n\n" + trayHint())
	refresh()
	return nil
}

// trayHint объясняет, где искать меню: окна у программы нет
func trayHint() string {
	where := "Значок-снежинка живёт возле часов. Если его не видно, нажми стрелку ^ и перетащи снежинку на панель."
	if runtime.GOOS == "darwin" {
		where = "Значок-снежинка живёт в строке меню сверху, возле часов."
	}
	return where + "\nЧтобы зайти на сервер: нажми на снежинку и выбери «Подключиться к серверу»."
}

func playHint(game string) string {
	separate := filepath.Base(game) == Name && filepath.Base(filepath.Dir(game)) == "versions"
	switch {
	case settings.Launcher == Official:
		return "Перезапусти лаунчер и выбери профиль «" + Name + "»."
	case settings.Launcher == Custom && separate:
		return "Перезапусти лаунчер и выбери версию «" + Name + "». Если в нём есть настройка «отдельная папка для каждой версии», включи её."
	case settings.Launcher == Custom:
		return "Это обычная папка: версию NeoForge поставь в лаунчере сам и укажи ему эту папку игры."
	default:
		return "Перезапусти " + settings.Launcher + " и выбери профиль «" + Name + "»."
	}
}

func connect() error {
	manifest, err := LoadManifest(source())
	if err != nil {
		return err
	}
	path := tailscalePath()
	if path == "" {
		if !ask("Для входа на сервер нужен Tailscale, это бесплатная защищённая сеть. Поставить?", "Поставить") {
			return nil
		}
		if err := installTailscale(); err != nil {
			return err
		}
		info("Заверши установку Tailscale и снова нажми «Подключиться к серверу».")
		return nil
	}
	if !tailscaleRunning(path) {
		if !ask("Сейчас откроется сайт Tailscale: войди или зарегистрируйся (Google, Microsoft, Apple, GitHub).", "Открыть") {
			return nil
		}
		if err := tailscaleLogin(path); err != nil {
			return err
		}
	}
	if serverVisible(manifest.Server) {
		info("Сервер виден. Можно играть.")
		return nil
	}
	info("Tailscale работает, но сервер пока не виден. Напиши Грише свой email в Tailscale, он пришлёт приглашение. Открой его, прими и нажми эту кнопку ещё раз.")
	return nil
}

func openFolder() error {
	if settings.Game == "" || !exists(settings.Game) {
		return errors.New("сборка ещё не установлена")
	}
	if runtime.GOOS == "windows" {
		return exec.Command("explorer", settings.Game).Start()
	}
	return exec.Command("open", settings.Game).Start()
}

// refresh показывает в меню, есть ли новая версия сборки. Ничего не меняет на диске.
func refresh() {
	manifest, err := LoadManifest(source())
	if err != nil {
		status.SetTitle("Нет связи с обновлениями")
		return
	}
	installed := ""
	if settings.Game != "" {
		installed = ReadState(settings.Game).Version
	}
	switch installed {
	case manifest.Version:
		status.SetTitle("Сборка " + installed + ", обновлений нет")
	case "":
		status.SetTitle("Доступна сборка " + manifest.Version)
	default:
		status.SetTitle("Обновление: " + installed + " → " + manifest.Version)
	}
}

func run(action func() error) {
	if !busy.TryLock() {
		return
	}
	defer busy.Unlock()
	if err := action(); err != nil {
		_ = zenity.Error(err.Error(), zenity.Title(title))
	}
}

func ready() {
	setIcon()
	systray.SetTooltip(title)
	status = systray.AddMenuItem("Проверяю обновления", "")
	status.Disable()
	systray.AddSeparator()
	update := systray.AddMenuItem("Установить или обновить", "")
	server := systray.AddMenuItem("Подключиться к серверу", "")
	launcher := systray.AddMenuItem("Сменить лаунчер", "")
	folder := systray.AddMenuItem("Открыть папку сборки", "")
	check := systray.AddMenuItem("Проверить обновления", "")
	systray.AddSeparator()
	quit := systray.AddMenuItem("Выход ("+version+")", "")

	go func() {
		refresh()
		// Первый запуск проводит по шагам без поиска значка в трее
		if settings.Launcher == "" {
			run(func() error {
				info("Frostlight работает без окна.\n\n" + trayHint())
				if err := install(); err != nil {
					return err
				}
				return connect()
			})
		}
		for range time.Tick(6 * time.Hour) {
			refresh()
		}
	}()
	go func() {
		for {
			select {
			case <-update.ClickedCh:
				go run(install)
			case <-server.ClickedCh:
				go run(connect)
			case <-launcher.ClickedCh:
				go run(func() error {
					if chooseLauncher() {
						refresh()
					}
					return nil
				})
			case <-folder.ClickedCh:
				go run(openFolder)
			case <-check.ClickedCh:
				go refresh()
			case <-quit.ClickedCh:
				systray.Quit()
			}
		}
	}()
}

func main() {
	loadSettings()
	systray.Run(ready, nil)
}
